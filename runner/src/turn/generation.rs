use std::time::Instant;

use serde::Deserialize;

use crate::control::{Generation, Rate};

#[derive(Clone, Copy, Deserialize)]
pub(crate) struct Limit {
    pub events: usize,
    pub bytes: u64,
}

pub(super) const FAILURE_BYTES: u64 = 256;

impl Limit {
    pub(crate) fn valid(&self) -> bool {
        self.events >= 2 && self.bytes >= FAILURE_BYTES
    }
}

impl Default for Limit {
    fn default() -> Self {
        Self {
            events: 32_768,
            bytes: 32 << 20,
        }
    }
}

/// Fixed seconds since activation. Idle seconds need no timer.
#[derive(Clone)]
pub(super) struct Meter {
    start: Instant,
    pub(super) bytes: u64,
    second: u64,
    current: Rate,
    previous: Rate,
    peak: Rate,
}

impl Meter {
    pub(super) fn new() -> Self {
        Self {
            start: Instant::now(),
            bytes: 0,
            second: 0,
            current: Rate::default(),
            previous: Rate::default(),
            peak: Rate::default(),
        }
    }

    pub(super) fn add(&mut self, bytes: usize) {
        self.record(self.start.elapsed().as_secs(), bytes as u64);
    }

    fn record(&mut self, second: u64, bytes: u64) {
        if second != self.second {
            self.previous = self.last_second(second);
            self.current = Rate::default();
            self.second = second;
        }
        self.bytes += bytes;
        self.current.events += 1;
        self.current.bytes += bytes;
        self.peak.events = self.peak.events.max(self.current.events);
        self.peak.bytes = self.peak.bytes.max(self.current.bytes);
    }

    fn last_second(&self, second: u64) -> Rate {
        match second.saturating_sub(self.second) {
            0 => self.previous,
            1 => self.current,
            _ => Rate::default(),
        }
    }

    pub(super) fn read(&self, finished: bool) -> Generation {
        Generation {
            bytes: self.bytes,
            last_second: if finished {
                self.previous
            } else {
                self.last_second(self.start.elapsed().as_secs())
            },
            peak: self.peak,
        }
    }
}

#[test]
fn idle_seconds_and_independent_peaks() {
    let mut meter = Meter::new();
    meter.record(0, 10);
    meter.record(0, 10);
    assert_eq!(meter.last_second(0).events, 0);
    assert_eq!(meter.last_second(1).events, 2);
    meter.record(1, 80);
    assert_eq!(meter.last_second(1).bytes, 20);
    assert_eq!(meter.last_second(2).bytes, 80);
    assert_eq!(meter.last_second(3).bytes, 0);
    meter.record(3600, 12);
    assert_eq!(meter.last_second(3600).events, 0);
    assert_eq!(meter.last_second(3601).events, 1);
    assert_eq!(meter.bytes, 112);
    assert_eq!(meter.peak.events, 2);
    assert_eq!(meter.peak.bytes, 80);
}
