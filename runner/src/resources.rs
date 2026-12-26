//! How much of the sandbox's CPU and memory is in use, which a running turn
//! reports every so often. The sandbox's kernel tells both in /proc, for the
//! sandbox as a whole. The same samples count how long the turn goes without
//! progress.

use std::fs;
use std::sync::Arc;
use std::thread;
use std::time::{Duration, Instant};

use serde_json::{Value, json};

use crate::turn::Runner;

/// The event that reports how much of the sandbox's CPU and memory is in use.
pub const UPDATE: &str = "resources.update";

/// Samples turn `id` and the sandbox's resources every `every` for as long as
/// the turn runs.
pub async fn sample(runner: Arc<Runner>, id: String, every: Duration) {
    let mut before = busy();
    loop {
        tokio::time::sleep(every).await;
        let now = busy();
        if !runner.sample(&id, every, used(before, now)) {
            return;
        }
        before = now;
    }
}

/// Returns the CPU time that the sandbox has used so far, in clock ticks,
/// and when it had.
fn busy() -> Option<(u64, Instant)> {
    let stat = fs::read_to_string("/proc/stat").ok()?;
    Some((ticks(&stat)?, Instant::now()))
}

/// Returns the resources in use: the CPUs that were busy between the two
/// readings, of those that the sandbox has, and the memory in bytes, of what
/// it has.
fn used(before: Option<(u64, Instant)>, now: Option<(u64, Instant)>) -> Option<Value> {
    let ((before, since), (now, at)) = (before?, now?);
    let seconds = at.duration_since(since).as_secs_f64();
    if seconds <= 0.0 {
        return None;
    }
    // SAFETY: sysconf only reads a constant of the system.
    let second = unsafe { libc::sysconf(libc::_SC_CLK_TCK) };
    if second <= 0 {
        return None;
    }
    let cpus = now.saturating_sub(before) as f64 / second as f64 / seconds;
    let (memory, of) = memory(&fs::read_to_string("/proc/meminfo").ok()?)?;
    Some(json!({
        "cpu": {
            "used": (cpus * 100.0).round() / 100.0,
            "limit": thread::available_parallelism().map_or(1, usize::from),
        },
        "memory": {"used": memory, "limit": of},
    }))
}

/// Returns the CPU time that /proc/stat counts as used, in clock ticks: all
/// but the idle time and the time spent waiting for I/O.
fn ticks(stat: &str) -> Option<u64> {
    let mut fields = stat.lines().next()?.split_ascii_whitespace();
    if fields.next()? != "cpu" {
        return None;
    }
    let times = fields
        .map(str::parse)
        .collect::<Result<Vec<u64>, _>>()
        .ok()?;
    // user, nice, system, idle, iowait, irq, softirq and steal. The guest
    // times that follow are counted in user and nice.
    let used = [0, 1, 2, 5, 6, 7];
    (times.len() > 3).then(|| used.iter().filter_map(|&at| times.get(at)).sum())
}

/// Returns the memory in use and the memory that there is, in bytes, as
/// /proc/meminfo tells them. What is not available is in use.
fn memory(meminfo: &str) -> Option<(u64, u64)> {
    let bytes = |name: &str| {
        let size = meminfo.lines().find_map(|line| line.strip_prefix(name))?;
        let kilobytes: u64 = size.split_ascii_whitespace().next()?.parse().ok()?;
        Some(kilobytes * 1024)
    };
    let all = bytes("MemTotal:")?;
    let available = bytes("MemAvailable:").or_else(|| bytes("MemFree:"))?;
    Some((all.saturating_sub(available), all))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn the_cpu_time_in_use_is_all_but_the_idle_time() {
        let stat = "cpu  4391 7 348 7456311 90 3 2 1 0 0\ncpu0 2195 0 174 3728155 0 0 0 0 0 0\n";
        assert_eq!(ticks(stat), Some(4391 + 7 + 348 + 3 + 2 + 1));
        // A kernel that counts only the first four times.
        assert_eq!(ticks("cpu  10 0 5 100\n"), Some(15));
        assert_eq!(ticks("intr 1 2 3\n"), None);
        assert_eq!(ticks("cpu  10 many 5 100\n"), None);
        assert_eq!(ticks(""), None);
    }

    #[test]
    fn the_memory_in_use_is_what_is_not_available() {
        let meminfo = "MemTotal:        2097152 kB\nMemFree:         1109820 kB\nMemAvailable:    1079372 kB\nCached:           508860 kB\n";
        assert_eq!(
            memory(meminfo),
            Some(((2_097_152 - 1_079_372) * 1024, 2_097_152 * 1024))
        );
        // A kernel that does not tell what is available.
        let meminfo = "MemTotal:        2097152 kB\nMemFree:         1109820 kB\n";
        assert_eq!(
            memory(meminfo),
            Some(((2_097_152 - 1_109_820) * 1024, 2_097_152 * 1024))
        );
        assert_eq!(memory("MemFree:         1109820 kB\n"), None);
    }

    #[test]
    fn the_cpus_in_use_are_those_of_the_time_between_two_readings() {
        let at = Instant::now();
        // SAFETY: sysconf only reads a constant of the system.
        let second = unsafe { libc::sysconf(libc::_SC_CLK_TCK) } as u64;
        // Half of a CPU for two seconds.
        let resources = used(
            Some((1000, at)),
            Some((1000 + second, at + Duration::from_secs(2))),
        )
        .expect("the resources that /proc tells");
        assert_eq!(resources["cpu"]["used"], json!(0.5));
        assert!(
            resources["cpu"]["limit"]
                .as_u64()
                .is_some_and(|cpus| cpus > 0)
        );
        let (memory, of) = (
            resources["memory"]["used"].as_u64().unwrap(),
            resources["memory"]["limit"].as_u64().unwrap(),
        );
        assert!(memory > 0 && memory <= of);
        // Nothing without a reading to count from.
        assert_eq!(used(None, Some((1000, at))), None);
        assert_eq!(used(Some((1000, at)), Some((1000, at))), None);
    }
}
