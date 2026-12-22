//! The harness process and its ACP session, on which the session's turns run
//! one at a time.

use std::cell::Cell;
use std::env;
use std::error::Error;
use std::ffi::OsString;
use std::fmt::{self, Display};
use std::fs;
use std::io;
use std::path::{Path, PathBuf};
use std::process::Stdio;
use std::str::FromStr;
use std::sync::Arc;
use std::sync::atomic::{AtomicBool, Ordering};

use agent_client_protocol::schema::ProtocolVersion;
use agent_client_protocol::v1::ConnectionTo;
use agent_client_protocol::v1::schema::{
    CancelNotification, ClientCapabilities, ClientSessionCapabilities, ContentBlock,
    InitializeRequest, McpServer, McpServerStdio, NewSessionRequest, NoticeCapabilities,
    PromptRequest, PromptResponse, RequestPermissionRequest, ResumeSessionRequest, SessionId,
    SessionNotification, SessionUpdate, TextContent,
};
use agent_client_protocol::{AcpAgent, Agent, ByteStreams, Client};
use futures::channel::mpsc;
use futures::{FutureExt, StreamExt};
use serde_json::{Value, json};
use tokio::process::{Child, Command};
use tokio_util::compat::{TokioAsyncReadCompatExt, TokioAsyncWriteCompatExt};

mod pace;

use crate::confine;
use crate::event;
use crate::mcp::Titles;
use crate::show;
use crate::surfaces;
use crate::turn::{FAILED, FINISHED, Order, Runner, STARTED, Start, Told};

const HARNESS_COMMAND: &str = "AVIARY_HARNESS_COMMAND";
const INSTRUCTIONS_FILE: &str = "AVIARY_INSTRUCTIONS_FILE";
const MCP_TOOL_TITLE: &str = "AVIARY_MCP_TOOL_TITLE";
/// The directory in which the harness reads skills, if the image says.
const SKILLS_DIR: &str = "AVIARY_SKILLS_DIR";

/// Names the MCP servers of a turn whose transport the harness does not
/// support.
const UNSUPPORTED: &str = "mcp.unsupported";

/// The reason a turn failed, as reported in its failed event.
#[derive(Debug)]
pub(crate) struct Failure {
    reason: &'static str,
    message: String,
    /// What the harness gave with its error, as it gave it.
    data: Option<Value>,
}

impl Failure {
    /// The harness could not be started or returned an error, which includes
    /// errors of the model provider.
    fn harness(error: impl Display) -> Self {
        Self::new("harness_error", error)
    }

    /// The harness returned an error.
    fn answered(error: agent_client_protocol::Error) -> Self {
        Self {
            data: error.data,
            ..Self::harness(error.message)
        }
    }

    /// The harness could not resume its session, for example because its
    /// stored state is gone or unreadable.
    fn forgotten(error: agent_client_protocol::Error) -> Self {
        Self {
            data: error.data,
            ..Self::new(
                "resume_failed",
                format!("resume harness session: {}", error.message),
            )
        }
    }

    /// An error of the runner itself, such as a missing variable.
    fn runner(error: impl Display) -> Self {
        Self::new("runner_error", error)
    }

    fn new(reason: &'static str, error: impl Display) -> Self {
        Self {
            reason,
            message: error.to_string(),
            data: None,
        }
    }

    pub(crate) fn limit() -> Self {
        Self::new(
            "output_limit",
            "The turn exceeded its output limit. Ask for less output or split the work.",
        )
    }

    pub(crate) fn to_json(&self) -> Value {
        let mut failed = json!({"reason": self.reason, "message": self.message});
        if let Some(data) = &self.data {
            failed["data"] = data.clone();
        }
        failed
    }
}

impl Display for Failure {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "{}: {}", self.reason, self.message)
    }
}

impl Error for Failure {}

/// Runs turns as they arrive. When the harness exits or fails, the turn it
/// was running fails, if it was running one, and the next turn starts a new
/// harness that resumes the session.
pub async fn run_turns(runner: &Arc<Runner>, mut orders: mpsc::UnboundedReceiver<Order>) {
    let mut session = None;
    // A turn that the last harness left to a new one.
    let mut left = None;
    loop {
        let order = match left.take() {
            Some(order) => order,
            None => match orders.next().await {
                Some(order) => order,
                None => return,
            },
        };
        match run_harness(runner, order, &mut orders, &mut session).await {
            Ok(next) => left = next,
            Err(failure) => {
                eprintln!("{failure}");
                runner.emit(FAILED, &failure.to_json());
            }
        }
    }
}

/// Starts a harness and runs turns on it, beginning with `first`, until the
/// harness exits or a turn fails. A turn whose environment, instructions or
/// MCP servers differ from those of `first`, or that draws surfaces where
/// `first` does not or the other way, is returned instead of run, since a
/// harness may read them only when it starts.
async fn run_harness(
    runner: &Arc<Runner>,
    mut first: Order,
    orders: &mut mpsc::UnboundedReceiver<Order>,
    session: &mut Option<SessionId>,
) -> Result<Option<Order>, Failure> {
    // The harness session of an earlier runner, if any.
    if session.is_none() {
        *session = remembered()?;
    }
    instruct(&first.start.instructions)?;
    let surfaces = first.start.surfaces;
    let drawing = drawing(surfaces)?;
    // Spawned here rather than by AcpAgent, to notice a harness that exits
    // between turns.
    let mut process = spawn(&first.start)?;
    let harness = ByteStreams::new(
        process.stdin.take().expect("no stdin").compat_write(),
        pace::Output::new(process.stdout.take().expect("no stdout").compat()),
    );
    let ended = process.wait().fuse();
    futures::pin_mut!(ended);
    let cwd = env::current_dir().map_err(Failure::runner)?;
    let environment = first.start.environment.clone();
    let instructions = first.start.instructions.clone();
    let mcp_servers = first.start.mcp_servers.clone();
    let report = Arc::new(Report {
        runner: runner.clone(),
        titles: Titles::new(
            &env::var(MCP_TOOL_TITLE).unwrap_or_default(),
            &mcp_servers,
            surfaces,
        ),
        context_told: AtomicBool::new(false),
    });
    // The turn that needs a new harness.
    let mut left = None;
    // The runner's own failure, if it ends the connection.
    let unready = Cell::new(None);

    Client
        .v1()
        .on_receive_notification(
            {
                let report = report.clone();
                async move |notification: SessionNotification, _| {
                    report.update(notification.update);
                    Ok(())
                }
            },
            agent_client_protocol::on_receive_notification!(),
        )
        .on_receive_request(
            {
                let report = report.clone();
                async move |request: RequestPermissionRequest, responder, _| {
                    report
                        .runner
                        .request_approval(request, responder, &report.titles)
                }
            },
            agent_client_protocol::on_receive_request!(),
        )
        .connect_with(harness, async |harness: ConnectionTo<Agent>| {
            // Cancellation before a prompt still reports the session. Exhaustion
            // must also interrupt a harness stuck in initialize, new or resume.
            let mut cancelled = false;
            let ready = tokio::select! {
                result = open_session(&harness, session.clone(), cwd, drawing, &mcp_servers) => result,
                _ = async {
                    while let Some(command) = first.told.next().await {
                        match command {
                            Told::Exhausted => break,
                            Told::Stop => cancelled = true,
                            _ => {}
                        }
                    }
                } => Err(Failure::limit()),
            };
            let (session_id, unsupported) = ready.map_err(|failure| {
                unready.set(Some(failure));
                agent_client_protocol::Error::internal_error()
            })?;
            let mut next = Some(first);
            *session = Some(session_id.clone());
            loop {
                let Order {
                    start,
                    mut told,
                    before,
                } = match next.take() {
                    Some(order) => order,
                    // The harness first: a turn that comes as it exits is
                    // left to a new one.
                    None => futures::select_biased! {
                        status = ended => {
                            // No turn runs on a harness between turns, so
                            // its exit fails none.
                            eprintln!("{}", Failure::harness(match status {
                                Ok(status) => format!("harness exited ({status})"),
                                Err(error) => format!("wait for harness: {error}"),
                            }));
                            return Ok(());
                        }
                        order = orders.next() => match order {
                            Some(order) => order,
                            None => return Ok(()),
                        },
                    },
                };
                if start.environment != environment
                    || start.instructions != instructions
                    || start.mcp_servers != mcp_servers
                    || start.surfaces != surfaces
                {
                    left = Some(Order {
                        start,
                        told,
                        before,
                    });
                    return Ok(());
                }
                // Again for every turn, since the agent can change the file.
                if let Err(failure) = instruct(&start.instructions) {
                    unready.set(Some(failure));
                    return Err(agent_client_protocol::Error::internal_error());
                }
                let mut started = json!({"harness_session_id": session_id.to_string()});
                if let Some(before) = &before {
                    started["before"] = json!(before);
                }
                runner.emit(STARTED, &started);
                // Every turn of the harness goes without them, and says so.
                if !unsupported.is_empty() {
                    runner.emit(UNSUPPORTED, &json!({"servers": unsupported}));
                }
                // A turn cancelled before its prompt is sent is never sent: a
                // harness may fail if it is cancelled just as it receives the
                // prompt.
                while let Ok(told) = told.try_recv() {
                    cancelled |= matches!(told, Told::Stop | Told::Exhausted);
                }
                if std::mem::take(&mut cancelled) {
                    runner.emit(FINISHED, &json!({"stop_reason": "cancelled"}));
                    continue;
                }
                report.context_told.store(false, Ordering::Relaxed);
                let mut prompt = start.prompt;
                // The A2UI message that tells the agent of the action goes
                // after the message's text.
                if let Some(action) = &start.action {
                    let text = prompt
                        .iter()
                        .take_while(|block| matches!(block, ContentBlock::Text(_)))
                        .count();
                    prompt.insert(text, ContentBlock::Text(TextContent::new(action.told())));
                }
                let outcome = run_turn(&harness, &session_id, prompt, &mut told, runner)
                    .await
                    .map_err(|failure| {
                        unready.set(Some(failure));
                        agent_client_protocol::Error::internal_error()
                    })?;
                let context_told = report.context_told.load(Ordering::Relaxed);
                runner.emit(FINISHED, &event::finished(outcome, context_told));
            }
        })
        .await
        .map_err(|error| match unready.take() {
            Some(failure) => failure,
            None => Failure::answered(error),
        })?;
    Ok(left)
}

async fn open_session(
    harness: &ConnectionTo<Agent>,
    session: Option<SessionId>,
    cwd: PathBuf,
    drawing: Option<McpServer>,
    mcp_servers: &[crate::mcp::Server],
) -> Result<(SessionId, Vec<Value>), Failure> {
    // A harness that cannot send notices may put them in the agent's
    // messages instead.
    let notices = ClientSessionCapabilities::new().notices(NoticeCapabilities::new());
    let initialized = harness
        .send_request(
            InitializeRequest::new(ProtocolVersion::V1)
                .client_capabilities(ClientCapabilities::new().session(notices)),
        )
        .block_task()
        .await
        .map_err(Failure::answered)?;
    let takes = &initialized.agent_capabilities.mcp_capabilities;
    let mut servers: Vec<McpServer> = drawing.into_iter().collect();
    let mut unsupported = Vec::new();
    for server in mcp_servers {
        match server.given(takes) {
            Some(server) => servers.push(server),
            None => {
                eprintln!(
                    "leaving out MCP server {}: the harness does not support {}",
                    server.name, server.transport
                );
                unsupported.push(json!({
                    "id": server.id, "name": server.name, "transport": server.transport,
                }));
            }
        }
    }
    let session_id = match session {
        Some(session_id) => {
            harness
                .send_request(
                    ResumeSessionRequest::new(session_id.clone(), cwd).mcp_servers(servers),
                )
                .block_task()
                .await
                .map_err(Failure::forgotten)?;
            session_id
        }
        None => {
            let session_id = harness
                .send_request(NewSessionRequest::new(cwd).mcp_servers(servers))
                .block_task()
                .await
                .map_err(Failure::answered)?
                .session_id;
            remember(&session_id)?;
            session_id
        }
    };
    Ok((session_id, unsupported))
}

/// Passes cancellations and answers to the harness in order until the prompt ends.
async fn run_turn(
    harness: &ConnectionTo<Agent>,
    session: &SessionId,
    prompt: Vec<ContentBlock>,
    told: &mut mpsc::UnboundedReceiver<Told>,
    runner: &Runner,
) -> Result<PromptResponse, Failure> {
    let prompt = harness
        .send_request(PromptRequest::new(session.clone(), prompt))
        .block_task()
        .fuse();
    futures::pin_mut!(prompt);
    loop {
        futures::select! {
            outcome = prompt => return outcome.map_err(Failure::answered),
            told = told.select_next_some() => match told {
                // Drop this harness even if it ignores cancellation or is
                // blocked writing to stdout. The turn owns the failure.
                Told::Exhausted => return Err(Failure::limit()),
                Told::Stop => runner.stop_waiting(|| {
                    harness.send_notification(CancelNotification::new(session.clone()))
                }).map_err(Failure::answered)?,
                Told::Approval { request, option_id } => {
                    runner.answer_approval(&request, &option_id).map_err(Failure::answered)?;
                }
                Told::Surface { request, answer } => runner.answer_surface(&request, answer),
            },
        }
    }
}

/// Reports what a harness does as events of the running turn.
struct Report {
    runner: Arc<Runner>,
    titles: Titles,
    /// Whether the harness has told how full its context is in the turn.
    context_told: AtomicBool,
}

impl Report {
    fn update(&self, update: SessionUpdate) {
        // Live information from the harness, such as a warning about the
        // model. It is not something the agent does in the turn.
        if let SessionUpdate::Notice(notice) = update {
            let description = notice
                .description
                .map(|description| format!(": {description}"))
                .unwrap_or_default();
            eprintln!(
                "harness {}: {}{description}",
                event::name(&notice.severity),
                notice.title
            );
            return;
        }
        if matches!(update, SessionUpdate::UsageUpdate(_)) {
            self.context_told.store(true, Ordering::Relaxed);
        }
        if let Some((name, data)) = event::of(update) {
            if name == "tool.call" || name == "tool.update" {
                self.runner.tool(&self.titles, name, data);
            } else {
                self.runner.emit(name, &data);
            }
        }
    }
}

/// Readies the harness to draw surfaces, or not: the skill that teaches it
/// goes where the runner's MCP server says, and where the image says that the
/// harness reads skills, or goes from both. Returns the runner's MCP server
/// for a harness that draws.
fn drawing(surfaces: bool) -> Result<Option<McpServer>, Failure> {
    let home = PathBuf::from(variable("HOME")?);
    let read = home.join(".aviary/skills");
    let mut directories = vec![read.clone()];
    directories.extend(env::var_os(SKILLS_DIR).map(PathBuf::from));
    for directory in &directories {
        let readied = match surfaces {
            true => surfaces::install(directory),
            false => surfaces::remove(directory),
        };
        readied.map_err(|error| {
            Failure::runner(format!(
                "ready the skill in {}: {error}",
                directory.display()
            ))
        })?;
    }
    if !surfaces {
        return Ok(None);
    }
    let runner = env::current_exe().map_err(Failure::runner)?;
    let skill = read.join(surfaces::SKILL).join("SKILL.md");
    Ok(Some(McpServer::Stdio(
        McpServerStdio::new(show::SERVER, runner).args(vec![
            "mcp".to_owned(),
            surfaces::socket().to_string_lossy().into_owned(),
            skill.to_string_lossy().into_owned(),
        ]),
    )))
}

/// Starts the image's harness with the environment of the turn, confined as
/// crate::confine tells.
fn spawn(start: &Start) -> Result<Child, Failure> {
    let command = variable(HARNESS_COMMAND)?;
    let command = AcpAgent::from_str(&command)
        .map_err(Failure::harness)?
        .into_config();
    let installing = installing()?;
    let path = &installing
        .iter()
        .find(|(name, _)| *name == "PATH")
        .expect("a PATH")
        .1;
    confine::located(&command.command().to_string_lossy(), path).map_err(Failure::harness)?;
    let home = PathBuf::from(variable("HOME")?);
    let workspace = env::current_dir().map_err(Failure::runner)?;
    let (program, arguments) =
        confine::harness(command.command(), command.arguments(), &home, &workspace)
            .map_err(Failure::runner)?;
    Command::new(&program)
        .args(arguments)
        .envs(installing)
        .envs(command.environment())
        .envs(&start.environment)
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .kill_on_drop(true)
        .spawn()
        .map_err(|error| Failure::harness(format!("start {}: {error}", program.display())))
}

/// Returns the environment that makes what the agent installs go into the
/// session's home, which outlives the harness: npm and pip install under
/// ~/.local, whose bin directory comes first on PATH. pip falls back to
/// ~/.local by itself when it cannot write to the system Python, but Debian
/// allows that outside a virtual environment only with
/// PIP_BREAK_SYSTEM_PACKAGES.
pub(crate) fn installing() -> Result<[(&'static str, OsString); 3], Failure> {
    let local = Path::new(&variable("HOME")?).join(".local");
    let mut paths = vec![local.join("bin")];
    paths.extend(env::split_paths(&env::var_os("PATH").unwrap_or_default()));
    let path = env::join_paths(paths).map_err(Failure::runner)?;
    Ok([
        ("NPM_CONFIG_PREFIX", local.into_os_string()),
        ("PATH", path),
        ("PIP_BREAK_SYSTEM_PACKAGES", "1".into()),
    ])
}

/// Writes the agent's instructions, even empty ones, to the file that the
/// image names in `AVIARY_INSTRUCTIONS_FILE`.
fn instruct(instructions: &str) -> Result<(), Failure> {
    let Ok(file) = env::var(INSTRUCTIONS_FILE) else {
        if instructions.is_empty() {
            return Ok(());
        }
        return Err(Failure::runner(format!(
            "agent has instructions but the harness image does not set {INSTRUCTIONS_FILE}"
        )));
    };
    let file = Path::new(&file);
    if let Some(directory) = file.parent() {
        fs::create_dir_all(directory).map_err(Failure::runner)?;
    }
    fs::write(file, instructions).map_err(Failure::runner)
}

fn session_file() -> Result<PathBuf, Failure> {
    Ok(Path::new(&variable("HOME")?).join(".aviary/harness-session"))
}

/// Returns the stored harness session ID, if any.
fn remembered() -> Result<Option<SessionId>, Failure> {
    match fs::read_to_string(session_file()?) {
        Ok(id) => Ok(Some(SessionId::new(id))),
        Err(error) if error.kind() == io::ErrorKind::NotFound => Ok(None),
        Err(error) => Err(Failure::runner(error)),
    }
}

/// Stores the harness session ID atomically, by writing a temporary file and
/// renaming it.
fn remember(session: &SessionId) -> Result<(), Failure> {
    let file = session_file()?;
    if let Some(directory) = file.parent() {
        fs::create_dir_all(directory).map_err(Failure::runner)?;
    }
    let written = file.with_extension("new");
    fs::write(&written, session.to_string()).map_err(Failure::runner)?;
    fs::rename(&written, &file).map_err(Failure::runner)
}

fn variable(name: &str) -> Result<String, Failure> {
    env::var(name).map_err(|_| Failure::runner(format!("{name} is not set")))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn failure_reports_reason_and_whole_message() {
        assert_eq!(
            Failure::harness("the model is out of order").to_json(),
            json!({"reason": "harness_error", "message": "the model is out of order"})
        );
        let long = Failure::runner("가".repeat(5000));
        assert_eq!(long.message, "가".repeat(5000));
        let error =
            agent_client_protocol::Error::internal_error().data(json!({"details": "quota"}));
        assert_eq!(
            Failure::answered(error).to_json(),
            json!({"reason": "harness_error", "message": "Internal error", "data": {"details": "quota"}})
        );
    }
}
