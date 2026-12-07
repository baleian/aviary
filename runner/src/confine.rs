//! The confinement of the commands that a person runs in the sandbox. Each
//! runs under bubblewrap, which comes with the runner, in user, PID, IPC and
//! UTS namespaces of its own: it sees the sandbox's files read-only but for
//! the workspace and a /tmp of its own, does not see the runner and the
//! harness, and its processes end with it. Seccomp filters refuse the calls
//! that change mounts or namespaces, which the namespaces deny already.

use std::collections::BTreeMap;
use std::env;
use std::ffi::{OsStr, OsString};
use std::io;
use std::os::fd::{AsRawFd, FromRawFd, OwnedFd, RawFd};
use std::path::{Path, PathBuf};

use seccompiler::{
    BpfProgram, SeccompAction, SeccompCmpArgLen, SeccompCmpOp, SeccompCondition, SeccompFilter,
    SeccompRule,
};

/// The calls that change mounts or namespaces, which fail with EPERM.
const REFUSED: [libc::c_long; 12] = [
    libc::SYS_mount,
    libc::SYS_umount2,
    libc::SYS_pivot_root,
    libc::SYS_unshare,
    libc::SYS_setns,
    libc::SYS_open_tree,
    libc::SYS_move_mount,
    libc::SYS_fsopen,
    libc::SYS_fsconfig,
    libc::SYS_fsmount,
    libc::SYS_fspick,
    libc::SYS_mount_setattr,
];

/// The flags with which clone makes namespaces.
const NAMESPACES: [libc::c_int; 7] = [
    libc::CLONE_NEWNS,
    libc::CLONE_NEWCGROUP,
    libc::CLONE_NEWUTS,
    libc::CLONE_NEWIPC,
    libc::CLONE_NEWUSER,
    libc::CLONE_NEWPID,
    libc::CLONE_NEWNET,
];

/// A command that runs confined: bubblewrap and its arguments, and the
/// seccomp filters that bubblewrap reads from the descriptors that the
/// arguments name.
pub(crate) struct Confined {
    pub(crate) program: PathBuf,
    pub(crate) arguments: Vec<OsString>,
    filters: Vec<OwnedFd>,
}

impl Confined {
    /// Returns the command that runs the program with the arguments
    /// confined, in the workspace.
    pub(crate) fn new(
        program: &str,
        arguments: &[String],
        workspace: &Path,
    ) -> Result<Self, String> {
        let filters = filters()?
            .iter()
            .map(piped)
            .collect::<io::Result<Vec<_>>>()
            .map_err(|error| format!("pass the seccomp filters to bubblewrap: {error}"))?;
        let mut confined: Vec<OsString> = [
            "--unshare-user",
            "--unshare-pid",
            "--unshare-ipc",
            "--unshare-uts",
            "--disable-userns",
            "--die-with-parent",
            "--ro-bind",
            "/",
            "/",
            "--tmpfs",
            "/tmp",
            "--proc",
            "/proc",
            "--dev",
            "/dev",
        ]
        .map(OsString::from)
        .to_vec();
        let workspace = workspace.as_os_str();
        confined.extend([OsStr::new("--bind"), workspace, workspace].map(OsString::from));
        confined.extend([OsStr::new("--chdir"), workspace].map(OsString::from));
        for filter in &filters {
            confined.push("--add-seccomp-fd".into());
            confined.push(filter.as_raw_fd().to_string().into());
        }
        confined.push("--".into());
        confined.push(program.into());
        confined.extend(arguments.iter().map(OsString::from));
        Ok(Self {
            program: bubblewrap()?,
            arguments: confined,
            filters,
        })
    }

    /// Returns what the child runs before bubblewrap, which lets bubblewrap
    /// inherit the descriptors of the filters.
    pub(crate) fn inherit(&self) -> impl FnMut() -> io::Result<()> + Send + Sync + 'static {
        let descriptors: Vec<RawFd> = self.filters.iter().map(AsRawFd::as_raw_fd).collect();
        move || {
            for &descriptor in &descriptors {
                // SAFETY: fcntl changes only the flags of a descriptor that the
                // child holds.
                if unsafe { libc::fcntl(descriptor, libc::F_SETFD, 0) } == -1 {
                    return Err(io::Error::last_os_error());
                }
            }
            Ok(())
        }
    }
}

/// Returns bubblewrap, which is next to the runner, or at AVIARY_BWRAP.
fn bubblewrap() -> Result<PathBuf, String> {
    if let Some(path) = env::var_os("AVIARY_BWRAP") {
        return Ok(path.into());
    }
    let runner = env::current_exe().map_err(|error| format!("find the runner: {error}"))?;
    Ok(runner.with_file_name("bwrap"))
}

/// Returns the seccomp filters: one that refuses the calls that change
/// mounts or namespaces, and clone with a namespace's flag, with EPERM, and
/// one that answers clone3, whose flags a filter cannot read, with ENOSYS, so
/// that the C library falls back to clone.
fn filters() -> Result<[BpfProgram; 2], String> {
    let arch = env::consts::ARCH
        .try_into()
        .map_err(|error| format!("filter the calls of {}: {error}", env::consts::ARCH))?;
    let mut refused: BTreeMap<i64, Vec<SeccompRule>> =
        REFUSED.iter().map(|&call| (call, Vec::new())).collect();
    let mut cloning = Vec::new();
    for flag in NAMESPACES {
        let flag = flag as u64;
        let condition = SeccompCondition::new(
            0,
            SeccompCmpArgLen::Qword,
            SeccompCmpOp::MaskedEq(flag),
            flag,
        );
        cloning.push(
            condition
                .and_then(|condition| SeccompRule::new(vec![condition]))
                .map_err(|error| error.to_string())?,
        );
    }
    refused.insert(libc::SYS_clone, cloning);
    let errno = |code: libc::c_int| SeccompAction::Errno(code as u32);
    let compiled = |filter: Result<SeccompFilter, seccompiler::BackendError>| {
        filter
            .and_then(BpfProgram::try_from)
            .map_err(|error| format!("compile a seccomp filter: {error}"))
    };
    Ok([
        compiled(SeccompFilter::new(
            refused,
            SeccompAction::Allow,
            errno(libc::EPERM),
            arch,
        ))?,
        compiled(SeccompFilter::new(
            [(libc::SYS_clone3, Vec::new())].into(),
            SeccompAction::Allow,
            errno(libc::ENOSYS),
            arch,
        ))?,
    ])
}

/// Returns the read end of a pipe that holds the program, which closes when
/// a process runs another program.
fn piped(program: &BpfProgram) -> io::Result<OwnedFd> {
    let mut ends = [0; 2];
    // SAFETY: pipe2 writes two descriptors into the array.
    if unsafe { libc::pipe2(ends.as_mut_ptr(), libc::O_CLOEXEC) } == -1 {
        return Err(io::Error::last_os_error());
    }
    // SAFETY: pipe2 has opened both, and nothing else owns them.
    let (read, write) = unsafe { (OwnedFd::from_raw_fd(ends[0]), OwnedFd::from_raw_fd(ends[1])) };
    let bytes: Vec<u8> = program
        .iter()
        .flat_map(|instruction| {
            let mut bytes = Vec::with_capacity(8);
            bytes.extend_from_slice(&instruction.code.to_ne_bytes());
            bytes.push(instruction.jt);
            bytes.push(instruction.jf);
            bytes.extend_from_slice(&instruction.k.to_ne_bytes());
            bytes
        })
        .collect();
    // A pipe holds far more than a filter, so the write does not wait for a
    // reader.
    let mut written = 0;
    while written < bytes.len() {
        // SAFETY: write reads from the rest of the buffer.
        let count = unsafe {
            libc::write(
                write.as_raw_fd(),
                bytes[written..].as_ptr().cast(),
                bytes.len() - written,
            )
        };
        if count < 0 {
            return Err(io::Error::last_os_error());
        }
        written += count as usize;
    }
    Ok(read)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_command_runs_confined_in_the_workspace() {
        let command = ["-c".to_owned(), "ls".to_owned()];
        let confined = Confined::new("sh", &command, Path::new("/home/workspace")).unwrap();
        let arguments: Vec<&str> = confined
            .arguments
            .iter()
            .map(|argument| argument.to_str().unwrap())
            .collect();
        let joined = arguments.join(" ");
        for expected in [
            "--unshare-user --unshare-pid",
            "--disable-userns --die-with-parent",
            "--ro-bind / /",
            "--tmpfs /tmp",
            "--bind /home/workspace /home/workspace --chdir /home/workspace",
            "-- sh -c ls",
        ] {
            assert!(joined.contains(expected), "{joined} lacks {expected}");
        }
        assert_eq!(
            arguments
                .iter()
                .filter(|&&argument| argument == "--add-seccomp-fd")
                .count(),
            2
        );
        assert!(joined.ends_with("-- sh -c ls"));
    }
}
