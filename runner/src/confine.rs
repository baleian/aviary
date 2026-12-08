//! The confinement of the commands that a person runs in the sandbox. Each
//! runs under bubblewrap, which comes with the runner, in user, PID, IPC and
//! UTS namespaces of its own: it changes what the agent's user may, but not
//! the runner's state, the files of messages or the runner itself, has a
//! /tmp of its own, does not see the runner and the harness, and its
//! processes end with it. Seccomp filters refuse the calls that change mounts
//! or namespaces, which the namespaces deny already.
//!
//! It also has a network of its own, which the runner makes before bubblewrap
//! runs, as bubblewrap cannot in gVisor: only loopback, where the runner
//! listens as crate::proxy, its way out.
//!
//! The harness runs under bubblewrap too, in user, PID, IPC and UTS
//! namespaces of its own, with the sandbox's files and network: it changes
//! what the agent's user may, but not the runner's state, the files of
//! messages or the runner itself, and it does not see the runner or people's
//! commands. The stdio MCP servers and the tools that it starts run there
//! with it.

use std::collections::BTreeMap;
use std::env;
use std::ffi::{CStr, OsStr, OsString};
use std::fs;
use std::io;
use std::mem;
use std::net::{SocketAddrV4, TcpListener};
use std::os::fd::{AsRawFd, FromRawFd, OwnedFd, RawFd};
use std::os::unix::net::UnixDatagram;
use std::path::{Path, PathBuf};
use std::ptr;

use seccompiler::{
    BpfProgram, SeccompAction, SeccompCmpArgLen, SeccompCmpOp, SeccompCondition, SeccompFilter,
    SeccompRule,
};

use crate::{files, proxy};

/// The directories in the home that the harness and people's commands read
/// but do not change: the runner's state, and the files of messages.
const KEPT: [&str; 2] = [".aviary", files::DIRECTORY];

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

/// A command that runs confined: bubblewrap and its arguments, the seccomp
/// filters that bubblewrap reads from the descriptors that the arguments
/// name, and the socket over which the child hands the runner the listener
/// that it makes in its network.
pub(crate) struct Confined {
    pub(crate) program: PathBuf,
    pub(crate) arguments: Vec<OsString>,
    filters: Vec<OwnedFd>,
    handoff: (UnixDatagram, UnixDatagram),
}

impl Confined {
    /// Returns the command that runs the program with the arguments
    /// confined, in the workspace.
    pub(crate) fn new(
        program: &str,
        arguments: &[String],
        home: &Path,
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
            "--bind",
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
        confined.extend(kept(home)?);
        confined.extend([OsStr::new("--chdir"), workspace.as_os_str()].map(OsString::from));
        for filter in &filters {
            confined.push("--add-seccomp-fd".into());
            confined.push(filter.as_raw_fd().to_string().into());
        }
        confined.push("--".into());
        confined.push(program.into());
        confined.extend(arguments.iter().map(OsString::from));
        let handoff = UnixDatagram::pair()
            .and_then(|(runner, child)| runner.set_nonblocking(true).map(|()| (runner, child)))
            .map_err(|error| format!("make a socket for the command's network: {error}"))?;
        Ok(Self {
            program: bubblewrap()?,
            arguments: confined,
            filters,
            handoff,
        })
    }

    /// Returns what the child runs before bubblewrap: it lets bubblewrap
    /// inherit the descriptors of the filters, and makes the network.
    pub(crate) fn before(&self) -> impl FnMut() -> io::Result<()> + Send + Sync + 'static {
        let descriptors: Vec<RawFd> = self.filters.iter().map(AsRawFd::as_raw_fd).collect();
        let handoff = self.handoff.1.as_raw_fd();
        // The maps of the network's user namespace keep the runner's user and
        // group, as bubblewrap's do.
        // SAFETY: getuid and getgid only read the IDs of the process.
        let (user, group) = unsafe { (libc::getuid(), libc::getgid()) };
        let (users, groups) = (format!("{user} {user} 1"), format!("{group} {group} 1"));
        move || {
            for &descriptor in &descriptors {
                // SAFETY: fcntl changes only the flags of a descriptor that the
                // child holds.
                check(unsafe { libc::fcntl(descriptor, libc::F_SETFD, 0) })?;
            }
            network(users.as_bytes(), groups.as_bytes(), handoff)
        }
    }

    /// Returns the listener that the child made in its network, once it has
    /// started bubblewrap.
    pub(crate) fn listener(self) -> Result<TcpListener, String> {
        received(&self.handoff.0)
            .map(TcpListener::from)
            .map_err(|error| format!("give the command a network of its own: {error}"))
    }
}

/// Makes the process a user namespace and a network namespace of its own,
/// with loopback up, listens at the proxy's address there, and sends the
/// listener over the handoff socket. It runs in the child that the runner
/// forked, before the child runs bubblewrap, so it only makes system calls:
/// the child must not allocate.
fn network(users: &[u8], groups: &[u8], handoff: RawFd) -> io::Result<()> {
    // SAFETY: unshare changes only the namespaces of the process.
    check(unsafe { libc::unshare(libc::CLONE_NEWUSER | libc::CLONE_NEWNET) })?;
    write(c"/proc/self/setgroups", b"deny")?;
    write(c"/proc/self/uid_map", users)?;
    write(c"/proc/self/gid_map", groups)?;
    loopback()?;
    let listener = listen(proxy::ADDRESS)?;
    send(handoff, listener.as_raw_fd())
}

/// Returns the result of a system call that fails with -1 and errno.
fn check(result: libc::c_int) -> io::Result<libc::c_int> {
    if result == -1 {
        Err(io::Error::last_os_error())
    } else {
        Ok(result)
    }
}

/// Writes the content to the file in one write, as the maps of a user
/// namespace take it.
fn write(path: &CStr, content: &[u8]) -> io::Result<()> {
    // SAFETY: open reads the path, which is a C string.
    let file = check(unsafe { libc::open(path.as_ptr(), libc::O_WRONLY | libc::O_CLOEXEC) })?;
    // SAFETY: open has opened the descriptor, and nothing else owns it.
    let file = unsafe { OwnedFd::from_raw_fd(file) };
    // SAFETY: write reads the content.
    let written = unsafe { libc::write(file.as_raw_fd(), content.as_ptr().cast(), content.len()) };
    match written {
        -1 => Err(io::Error::last_os_error()),
        written if written as usize == content.len() => Ok(()),
        _ => Err(io::ErrorKind::WriteZero.into()),
    }
}

/// Brings the loopback interface up, which a new network has down in Linux
/// and up in gVisor.
fn loopback() -> io::Result<()> {
    // SAFETY: socket makes a descriptor, which nothing else owns.
    let socket = unsafe {
        OwnedFd::from_raw_fd(check(libc::socket(
            libc::AF_INET,
            libc::SOCK_DGRAM | libc::SOCK_CLOEXEC,
            0,
        ))?)
    };
    // SAFETY: ifreq is plain data, for which zeros are valid.
    let mut request: libc::ifreq = unsafe { mem::zeroed() };
    request.ifr_name[0] = b'l' as libc::c_char;
    request.ifr_name[1] = b'o' as libc::c_char;
    // SAFETY: SIOCGIFFLAGS writes the flags into the request.
    check(unsafe {
        libc::ioctl(
            socket.as_raw_fd(),
            libc::SIOCGIFFLAGS as libc::Ioctl,
            ptr::from_mut(&mut request),
        )
    })?;
    // SAFETY: SIOCGIFFLAGS has set the flags.
    let flags = unsafe { request.ifr_ifru.ifru_flags };
    let up = libc::IFF_UP as libc::c_short;
    if flags & up == 0 {
        request.ifr_ifru.ifru_flags = flags | up;
        // SAFETY: SIOCSIFFLAGS reads the request.
        check(unsafe {
            libc::ioctl(
                socket.as_raw_fd(),
                libc::SIOCSIFFLAGS as libc::Ioctl,
                ptr::from_ref(&request),
            )
        })?;
    }
    Ok(())
}

/// Returns a TCP socket that listens at the address.
fn listen(address: SocketAddrV4) -> io::Result<OwnedFd> {
    // SAFETY: socket makes a descriptor, which nothing else owns.
    let socket = unsafe {
        OwnedFd::from_raw_fd(check(libc::socket(
            libc::AF_INET,
            libc::SOCK_STREAM | libc::SOCK_CLOEXEC,
            0,
        ))?)
    };
    // SAFETY: sockaddr_in is plain data, for which zeros are valid.
    let mut raw: libc::sockaddr_in = unsafe { mem::zeroed() };
    raw.sin_family = libc::AF_INET as libc::sa_family_t;
    raw.sin_port = address.port().to_be();
    raw.sin_addr.s_addr = u32::from(*address.ip()).to_be();
    // SAFETY: bind reads the address, whose size it is given.
    check(unsafe {
        libc::bind(
            socket.as_raw_fd(),
            ptr::from_ref(&raw).cast(),
            mem::size_of::<libc::sockaddr_in>() as libc::socklen_t,
        )
    })?;
    // SAFETY: listen changes only the socket.
    check(unsafe { libc::listen(socket.as_raw_fd(), 128) })?;
    Ok(socket)
}

/// The buffer of a control message that carries one descriptor, aligned as
/// its header must be.
#[repr(C, align(8))]
struct Control([u8; 32]);

/// Sends the descriptor over the socket.
fn send(socket: RawFd, descriptor: RawFd) -> io::Result<()> {
    let mut control = Control([0; 32]);
    let mut byte = [0_u8; 1];
    let mut part = libc::iovec {
        iov_base: byte.as_mut_ptr().cast(),
        iov_len: byte.len(),
    };
    // SAFETY: msghdr is plain data, for which zeros are valid.
    let mut message: libc::msghdr = unsafe { mem::zeroed() };
    message.msg_iov = &mut part;
    message.msg_iovlen = 1;
    message.msg_control = control.0.as_mut_ptr().cast();
    // SAFETY: CMSG_SPACE only computes a size.
    message.msg_controllen = unsafe { libc::CMSG_SPACE(mem::size_of::<RawFd>() as u32) } as _;
    // SAFETY: the message has room for one header and its descriptor, which
    // CMSG_FIRSTHDR and CMSG_DATA point into.
    unsafe {
        let header = libc::CMSG_FIRSTHDR(&message);
        (*header).cmsg_level = libc::SOL_SOCKET;
        (*header).cmsg_type = libc::SCM_RIGHTS;
        (*header).cmsg_len = libc::CMSG_LEN(mem::size_of::<RawFd>() as u32) as _;
        ptr::write_unaligned(libc::CMSG_DATA(header).cast::<RawFd>(), descriptor);
    }
    // SAFETY: sendmsg reads the message, whose pointers are valid.
    if unsafe { libc::sendmsg(socket, &message, 0) } == -1 {
        return Err(io::Error::last_os_error());
    }
    Ok(())
}

/// Returns the descriptor that the socket received.
fn received(socket: &UnixDatagram) -> io::Result<OwnedFd> {
    let mut control = Control([0; 32]);
    let mut byte = [0_u8; 1];
    let mut part = libc::iovec {
        iov_base: byte.as_mut_ptr().cast(),
        iov_len: byte.len(),
    };
    // SAFETY: msghdr is plain data, for which zeros are valid.
    let mut message: libc::msghdr = unsafe { mem::zeroed() };
    message.msg_iov = &mut part;
    message.msg_iovlen = 1;
    message.msg_control = control.0.as_mut_ptr().cast();
    message.msg_controllen = control.0.len() as _;
    // SAFETY: recvmsg writes into the buffers that the message points to.
    if unsafe { libc::recvmsg(socket.as_raw_fd(), &mut message, libc::MSG_CMSG_CLOEXEC) } == -1 {
        return Err(io::Error::last_os_error());
    }
    // SAFETY: recvmsg has set the control message's length, which
    // CMSG_FIRSTHDR checks.
    let header = unsafe { libc::CMSG_FIRSTHDR(&message) };
    // SAFETY: a header that is not null lies in the buffer.
    if header.is_null()
        || unsafe { ((*header).cmsg_level, (*header).cmsg_type) }
            != (libc::SOL_SOCKET, libc::SCM_RIGHTS)
    {
        return Err(io::Error::other("no descriptor came"));
    }
    // SAFETY: an SCM_RIGHTS message carries a descriptor, which the runner
    // now holds and nothing else owns.
    Ok(unsafe {
        OwnedFd::from_raw_fd(ptr::read_unaligned(libc::CMSG_DATA(header).cast::<RawFd>()))
    })
}

/// Returns bubblewrap and its arguments that run the harness's program with
/// the arguments in the workspace.
pub(crate) fn harness(
    program: &Path,
    arguments: &[String],
    home: &Path,
    workspace: &Path,
) -> Result<(PathBuf, Vec<OsString>), String> {
    let mut confined: Vec<OsString> = [
        "--unshare-user",
        "--unshare-pid",
        "--unshare-ipc",
        "--unshare-uts",
        "--die-with-parent",
        "--bind",
        "/",
        "/",
        "--proc",
        "/proc",
        "--dev",
        "/dev",
    ]
    .map(OsString::from)
    .to_vec();
    confined.extend(kept(home)?);
    confined.extend([OsStr::new("--chdir"), workspace.as_os_str()].map(OsString::from));
    confined.push("--".into());
    confined.push(program.into());
    confined.extend(arguments.iter().map(OsString::from));
    Ok((bubblewrap()?, confined))
}

/// Returns the arguments of bubblewrap that bind the directories in the home
/// that are kept, and the runner's own directory, read-only. It makes the
/// kept directories, so that bubblewrap can bind them.
fn kept(home: &Path) -> Result<Vec<OsString>, String> {
    let mut kept = Vec::new();
    for directory in KEPT {
        let directory = home.join(directory);
        fs::create_dir_all(&directory)
            .map_err(|error| format!("make {}: {error}", directory.display()))?;
        kept.push(directory);
    }
    let runner = env::current_exe().map_err(|error| format!("find the runner: {error}"))?;
    kept.extend(runner.parent().map(Path::to_path_buf));
    Ok(kept
        .iter()
        .flat_map(|directory| {
            let directory = directory.as_os_str();
            [OsStr::new("--ro-bind"), directory, directory].map(OsString::from)
        })
        .collect())
}

/// Checks that the program is a file, as its path or on the path, so that a
/// program that cannot start fails before bubblewrap runs it.
pub(crate) fn located(program: &str, path: &OsStr) -> Result<(), String> {
    let found = if program.contains('/') {
        Path::new(program).is_file()
    } else {
        env::split_paths(path).any(|directory| directory.join(program).is_file())
    };
    if found {
        Ok(())
    } else {
        Err(format!("start {program}: No such file or directory"))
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
        let home = tempfile::tempdir().unwrap();
        let home = home.path();
        let workspace = home.join("workspace");
        let command = ["-c".to_owned(), "ls".to_owned()];
        let confined = Confined::new("sh", &command, home, &workspace).unwrap();
        let arguments: Vec<&str> = confined
            .arguments
            .iter()
            .map(|argument| argument.to_str().unwrap())
            .collect();
        let joined = arguments.join(" ");
        let home = home.display();
        for expected in [
            "--unshare-user --unshare-pid".to_owned(),
            "--disable-userns --die-with-parent".to_owned(),
            "--bind / / --tmpfs /tmp".to_owned(),
            format!("--ro-bind {home}/.aviary {home}/.aviary"),
            format!("--ro-bind {home}/.attachments {home}/.attachments"),
            format!("--chdir {home}/workspace"),
            "-- sh -c ls".to_owned(),
        ] {
            assert!(joined.contains(&expected), "{joined} lacks {expected}");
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
