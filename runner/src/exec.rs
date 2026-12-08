//! Commands that a person runs in the sandbox, as the agent's user and in its
//! workspace, confined as crate::confine tells, over a WebSocket that speaks
//! Kubernetes' exec protocol, v5.channel.k8s.io:
//!
//!   GET /exec?command=…&tty=…&stdin=…   runs a command, a login shell by default
//!
//! Each binary message begins with its channel: 0 is the command's input, 1
//! its output, 2 its error output, 3 the status with which it ended, as JSON,
//! 4 a new size of its terminal, as JSON, and 255 closes a channel, as
//! [255, 0] closes the input. With a terminal, the error output is on 1 too.
//! On 5, the runner tells the record of each request that the command made
//! through its proxy, as JSON, for the Supervisor, which does not pass it
//! on. A connection that closes before the command ends hangs it up, which
//! ends every process that it started.

use std::env;
use std::os::unix::process::ExitStatusExt;
use std::path::Path;
use std::process::{ExitStatus, Stdio};
use std::time::Duration;

use axum::extract::RawQuery;
use axum::extract::ws::{Message, WebSocket, WebSocketUpgrade};
use axum::http::StatusCode;
use axum::response::{IntoResponse, Response};
use serde::Deserialize;
use serde_json::{Value, json};
use tokio::io::{AsyncRead, AsyncReadExt, AsyncWriteExt};
use tokio::process::Child;
use tokio::sync::mpsc;

use crate::confine::Confined;
use crate::harness;
use crate::proxy::{self, Proxy, Record};

/// The protocol that a client of the exec request speaks.
const PROTOCOL: &str = "v5.channel.k8s.io";

// The channels of the protocol.
const INPUT: u8 = 0;
const OUTPUT: u8 = 1;
const ERRORS: u8 = 2;
const STATUS: u8 = 3;
const RESIZE: u8 = 4;
const RECORDS: u8 = 5;
const CLOSE: u8 = 255;

/// How long a command that is hung up has to end before it is killed.
const HANG_UP_GRACE: Duration = Duration::from_secs(2);

/// How long the output and the records of a command that has ended may go
/// on, as those of a process that it left running.
const DRAIN: Duration = Duration::from_secs(1);

/// Where the tools that a command runs keep their caches, as the home is
/// read-only to it.
const CACHES: [(&str, &str); 2] = [
    ("XDG_CACHE_HOME", "/tmp/.cache"),
    ("npm_config_cache", "/tmp/.npm"),
];

/// What the exec request asks for.
struct Asked {
    /// The command and its arguments, or empty for a login shell.
    command: Vec<String>,
    /// Whether the command runs in a terminal.
    tty: bool,
    /// Whether the client sends the command's input.
    stdin: bool,
}

impl Asked {
    fn of(query: &str) -> Result<Self, String> {
        let mut asked = Asked {
            command: Vec::new(),
            tty: false,
            stdin: false,
        };
        for (name, value) in form_urlencoded::parse(query.as_bytes()) {
            match name.as_ref() {
                "command" => asked.command.push(value.into_owned()),
                "tty" => asked.tty = flag(&name, &value)?,
                "stdin" => asked.stdin = flag(&name, &value)?,
                _ => {}
            }
        }
        Ok(asked)
    }
}

fn flag(name: &str, value: &str) -> Result<bool, String> {
    value
        .parse()
        .map_err(|_| format!("{name} must be true or false"))
}

/// The size of a terminal, as channel 4 tells it.
#[derive(Deserialize)]
#[serde(rename_all = "PascalCase")]
struct Size {
    width: u16,
    height: u16,
}

/// Runs the command that the request asks for over the WebSocket that it
/// opens.
pub async fn exec(ws: WebSocketUpgrade, RawQuery(query): RawQuery) -> Response {
    let asked = match Asked::of(query.as_deref().unwrap_or_default()) {
        Ok(asked) => asked,
        Err(why) => return (StatusCode::BAD_REQUEST, why + "\n").into_response(),
    };
    let ws = ws.protocols([PROTOCOL]);
    if ws.selected_protocol().is_none() {
        let why = format!("the client must speak {PROTOCOL}\n");
        return (StatusCode::BAD_REQUEST, why).into_response();
    }
    ws.on_upgrade(move |socket| run(socket, asked))
}

/// Runs the command, and passes its input, output, records and status over
/// the socket.
async fn run(mut socket: WebSocket, asked: Asked) {
    let (frames, mut sent) = mpsc::channel::<Vec<u8>>(16);
    let (records, mut recorded) = mpsc::channel::<Record>(16);
    let started = if asked.tty {
        start_in_terminal(&asked, frames, records)
    } else {
        start_with_pipes(&asked, frames, records)
    };
    let mut started = match started {
        Ok(started) => started,
        Err(why) => {
            let failed = json!({"metadata": {}, "status": "Failure", "reason": "InternalError", "message": why});
            let _ = socket
                .send(frame(STATUS, failed.to_string().as_bytes()))
                .await;
            let _ = socket.send(Message::Close(None)).await;
            return;
        }
    };
    let mut ended = None;
    let mut told = false;
    let mut all_recorded = false;
    let drained = tokio::time::sleep(Duration::MAX);
    tokio::pin!(drained);
    loop {
        tokio::select! {
            received = socket.recv() => match received {
                Some(Ok(Message::Binary(data))) => started.take(&data).await,
                Some(Ok(Message::Close(_))) | Some(Err(_)) | None => {
                    started.hang_up().await;
                    return;
                }
                Some(Ok(_)) => {}
            },
            output = sent.recv(), if !told => match output {
                Some(output) => {
                    if socket.send(Message::Binary(output.into())).await.is_err() {
                        started.hang_up().await;
                        return;
                    }
                }
                // The command's output has ended.
                None => told = true,
            },
            record = recorded.recv(), if !all_recorded => match record {
                Some(record) => {
                    let record = serde_json::to_vec(&record).expect("a record is JSON");
                    if socket.send(frame(RECORDS, &record)).await.is_err() {
                        started.hang_up().await;
                        return;
                    }
                }
                // The proxy has closed, and its requests are over.
                None => all_recorded = true,
            },
            status = started.child.wait(), if ended.is_none() => {
                ended = Some(status);
                started.proxy.close();
                drained.as_mut().reset(tokio::time::Instant::now() + DRAIN);
            }
            () = &mut drained, if ended.is_some() && !(told && all_recorded) => {
                told = true;
                all_recorded = true;
            }
        }
        if let (Some(status), true, true) = (&ended, told, all_recorded) {
            let status = match status {
                Ok(status) => ended_with(*status),
                Err(error) => {
                    json!({"metadata": {}, "status": "Failure", "reason": "InternalError", "message": error.to_string()})
                }
            };
            let _ = socket
                .send(frame(STATUS, status.to_string().as_bytes()))
                .await;
            let _ = socket.send(Message::Close(None)).await;
            return;
        }
    }
}

/// A command that runs, where its input goes, and the proxy of its network,
/// which stops when the command is over.
struct Started {
    child: Child,
    input: Option<Input>,
    /// The signal that hangs the command up: a hangup for a terminal, as when
    /// a terminal closes, and a kill otherwise.
    hang_up: i32,
    proxy: Proxy,
}

/// Where a command's input goes.
enum Input {
    Terminal(pty_process::OwnedWritePty),
    Pipe(tokio::process::ChildStdin),
}

impl Started {
    /// Takes a message of the client: input, a size of the terminal, or the
    /// end of the input.
    async fn take(&mut self, data: &[u8]) {
        let Some((&channel, data)) = data.split_first() else {
            return;
        };
        match channel {
            INPUT => {
                let written = match &mut self.input {
                    Some(Input::Terminal(terminal)) => terminal.write_all(data).await,
                    Some(Input::Pipe(pipe)) => pipe.write_all(data).await,
                    None => Ok(()),
                };
                if written.is_err() {
                    self.input = None;
                }
            }
            RESIZE => {
                if let (Some(Input::Terminal(terminal)), Ok(size)) =
                    (&self.input, serde_json::from_slice::<Size>(data))
                {
                    let _ = terminal.resize(pty_process::Size::new(size.height, size.width));
                }
            }
            CLOSE if data == [INPUT] => self.input = None,
            _ => {}
        }
    }

    /// Hangs the command up, with its process group, and kills it if it does
    /// not end in time.
    async fn hang_up(mut self) {
        let Some(id) = self.child.id() else {
            return;
        };
        // The command leads a process group of its own.
        let group = -(id as i32);
        // SAFETY: kill only sends a signal.
        unsafe { libc::kill(group, self.hang_up) };
        if tokio::time::timeout(HANG_UP_GRACE, self.child.wait())
            .await
            .is_err()
        {
            // SAFETY: as above.
            unsafe { libc::kill(group, libc::SIGKILL) };
            let _ = self.child.wait().await;
        }
    }
}

/// Starts the command in a terminal, as the leader of a session of its own,
/// and passes the terminal's output to frames on channel 1, and the records
/// of its requests to records.
fn start_in_terminal(
    asked: &Asked,
    frames: mpsc::Sender<Vec<u8>>,
    records: mpsc::Sender<Record>,
) -> Result<Started, String> {
    let (pty, pts) = pty_process::open().map_err(|error| format!("open a terminal: {error}"))?;
    pty.resize(pty_process::Size::new(24, 80))
        .map_err(|error| format!("size the terminal: {error}"))?;
    let (program, arguments) = program(asked)?;
    let environment = environment(true)?;
    located(&program, &environment)?;
    let workspace = workspace()?;
    let confined = Confined::new(&program, &arguments, &workspace)?;
    let command = pty_process::Command::new(&confined.program)
        .args(&confined.arguments)
        .envs(environment)
        .current_dir(workspace)
        .kill_on_drop(true);
    // SAFETY: what the child runs before bubblewrap only makes system calls.
    let child = unsafe { command.pre_exec(confined.before()) }
        .spawn(pts)
        .map_err(|error| format!("start {}: {error}", confined.program.display()))?;
    let proxy = serve(confined, records)?;
    let (output, input) = pty.into_split();
    tokio::spawn(pass(output, OUTPUT, frames));
    Ok(Started {
        child,
        input: Some(Input::Terminal(input)),
        hang_up: libc::SIGHUP,
        proxy,
    })
}

/// Starts the command with pipes for its input and outputs, in a process
/// group of its own, and passes its output and error output to frames on
/// channels 1 and 2, and the records of its requests to records.
fn start_with_pipes(
    asked: &Asked,
    frames: mpsc::Sender<Vec<u8>>,
    records: mpsc::Sender<Record>,
) -> Result<Started, String> {
    let (program, arguments) = program(asked)?;
    let environment = environment(false)?;
    located(&program, &environment)?;
    let workspace = workspace()?;
    let confined = Confined::new(&program, &arguments, &workspace)?;
    let mut command = tokio::process::Command::new(&confined.program);
    command
        .args(&confined.arguments)
        .envs(environment)
        .current_dir(workspace)
        .stdin(if asked.stdin {
            Stdio::piped()
        } else {
            Stdio::null()
        })
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .process_group(0)
        .kill_on_drop(true);
    // SAFETY: as in start_in_terminal.
    unsafe { command.pre_exec(confined.before()) };
    let mut child = command
        .spawn()
        .map_err(|error| format!("start {}: {error}", confined.program.display()))?;
    let proxy = serve(confined, records)?;
    let output = child.stdout.take().expect("piped output");
    let errors = child.stderr.take().expect("piped error output");
    tokio::spawn(pass(output, OUTPUT, frames.clone()));
    tokio::spawn(pass(errors, ERRORS, frames));
    let input = child.stdin.take().map(Input::Pipe);
    Ok(Started {
        child,
        input,
        hang_up: libc::SIGKILL,
        proxy,
    })
}

/// Serves the proxy of the network that the confined command's child made.
fn serve(confined: Confined, records: mpsc::Sender<Record>) -> Result<Proxy, String> {
    Proxy::serve(confined.listener()?, records)
        .map_err(|error| format!("serve the proxy of the command's network: {error}"))
}

/// Passes what is read from the output to frames on the channel, until the
/// output ends or fails, as a terminal's does once its command has ended.
async fn pass(mut output: impl AsyncRead + Unpin, channel: u8, frames: mpsc::Sender<Vec<u8>>) {
    let mut buffer = vec![0; 32 << 10];
    loop {
        match output.read(&mut buffer).await {
            Ok(0) | Err(_) => return,
            Ok(read) => {
                let mut sent = Vec::with_capacity(read + 1);
                sent.push(channel);
                sent.extend_from_slice(&buffer[..read]);
                if frames.send(sent).await.is_err() {
                    return;
                }
            }
        }
    }
}

/// Returns the program and the arguments that the request asks for: its
/// command, or a login shell, bash if the image has it.
fn program(asked: &Asked) -> Result<(String, Vec<String>), String> {
    match asked.command.split_first() {
        Some((program, arguments)) => Ok((program.clone(), arguments.to_vec())),
        None if Path::new("/bin/bash").exists() => {
            Ok(("/bin/bash".to_owned(), vec!["-l".to_owned()]))
        }
        None => Ok(("/bin/sh".to_owned(), vec!["-l".to_owned()])),
    }
}

/// Returns the environment of a command: the harness's, which makes what the
/// agent installs reachable, a terminal's type for a command in one, UTF-8
/// text unless the image sets a locale, so that tools such as ls print names
/// that are not ASCII as they are, and the proxy of its network.
fn environment(tty: bool) -> Result<Vec<(String, String)>, String> {
    let mut variables: Vec<(String, String)> = harness::installing()
        .map_err(|failure| failure.to_string())?
        .into_iter()
        .map(|(name, value)| (name.to_owned(), value.to_string_lossy().into_owned()))
        .collect();
    if tty && env::var_os("TERM").is_none() {
        variables.push(("TERM".to_owned(), "xterm-256color".to_owned()));
    }
    if ["LC_ALL", "LC_CTYPE", "LANG"]
        .iter()
        .all(|name| env::var_os(name).is_none())
    {
        variables.push(("LANG".to_owned(), "C.UTF-8".to_owned()));
    }
    variables.extend(CACHES.map(|(name, value)| (name.to_owned(), value.to_owned())));
    variables.extend(proxy::environment());
    Ok(variables)
}

/// Checks that the program is a file, as its path or on the PATH of the
/// environment, so that a command that cannot start fails before bubblewrap
/// runs it.
fn located(program: &str, environment: &[(String, String)]) -> Result<(), String> {
    let found = if program.contains('/') {
        Path::new(program).is_file()
    } else {
        let path = environment
            .iter()
            .rev()
            .find(|(name, _)| name == "PATH")
            .map(|(_, value)| value.into())
            .or_else(|| env::var_os("PATH"))
            .unwrap_or_default();
        env::split_paths(&path).any(|directory| directory.join(program).is_file())
    };
    if found {
        Ok(())
    } else {
        Err(format!("start {program}: No such file or directory"))
    }
}

/// Returns the workspace, where the harness works too.
fn workspace() -> Result<std::path::PathBuf, String> {
    env::current_dir().map_err(|error| format!("find the workspace: {error}"))
}

/// Returns the status of a command that ended, as Kubernetes tells it: a
/// success, or a failure with the exit code, which is 128 and the signal for
/// a command that a signal ended.
fn ended_with(status: ExitStatus) -> Value {
    let code = status
        .code()
        .unwrap_or_else(|| 128 + status.signal().unwrap_or(0));
    if code == 0 {
        return json!({"metadata": {}, "status": "Success"});
    }
    json!({
        "metadata": {},
        "status": "Failure",
        "message": format!("command terminated with non-zero exit code: {code}"),
        "reason": "NonZeroExitCode",
        "details": {"causes": [{"reason": "ExitCode", "message": code.to_string()}]},
    })
}

/// Returns a binary message of the channel with the data.
fn frame(channel: u8, data: &[u8]) -> Message {
    let mut framed = Vec::with_capacity(data.len() + 1);
    framed.push(channel);
    framed.extend_from_slice(data);
    Message::Binary(framed.into())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn the_request_names_a_command_and_whether_it_has_a_terminal_and_input() {
        let asked =
            Asked::of("command=tar&command=-cf&command=-&command=my%20notes&stdin=true").unwrap();
        assert_eq!(asked.command, ["tar", "-cf", "-", "my notes"]);
        assert!(!asked.tty && asked.stdin);
        let shell = Asked::of("tty=true").unwrap();
        assert!(shell.command.is_empty() && shell.tty && !shell.stdin);
        assert!(Asked::of("tty=yes").is_err());
    }

    #[test]
    fn a_command_that_ended_tells_its_exit_code() {
        assert_eq!(
            ended_with(ExitStatus::from_raw(0)),
            json!({"metadata": {}, "status": "Success"})
        );
        let failed = ended_with(ExitStatus::from_raw(3 << 8));
        assert_eq!(failed["details"]["causes"][0]["message"], "3");
        // Killed by SIGKILL.
        let killed = ended_with(ExitStatus::from_raw(9));
        assert_eq!(killed["details"]["causes"][0]["message"], "137");
    }
}
