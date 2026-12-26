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
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, OnceLock};
use std::task::Context;

use agent_client_protocol::schema::ProtocolVersion;
use agent_client_protocol::v1::ConnectionTo;
use agent_client_protocol::v1::schema::{
    CancelNotification, ClientCapabilities, ClientSessionCapabilities, ContentBlock,
    InitializeRequest, McpServer, McpServerStdio, MessageId, NewSessionRequest, NoticeCapabilities,
    PromptRequest, PromptResponse, RequestPermissionRequest, ResumeSessionRequest, SessionId,
    SessionNotification, SessionUpdate, SubagentCapabilities, TextContent,
};
use agent_client_protocol::{AcpAgent, Agent, ByteStreams, Client};
use futures::channel::{mpsc, oneshot};
use futures::future::{AbortHandle, AbortRegistration, Abortable};
use futures::{FutureExt, StreamExt};
use serde_json::{Value, json};
use tokio::process::{Child, Command};
use tokio_util::compat::{TokioAsyncReadCompatExt, TokioAsyncWriteCompatExt};

mod pace;
mod v2;

#[derive(Clone)]
pub(crate) enum Peer {
    V1(ConnectionTo<Agent>),
    V2(agent_client_protocol::v2::ConnectionTo<Agent>),
}

impl Peer {
    pub fn cancel(&self, session: &SessionId) -> Result<(), agent_client_protocol::Error> {
        match self {
            Peer::V1(c) => c.send_notification(CancelNotification::new(session.clone())),
            Peer::V2(c) => c.send_notification(
                agent_client_protocol::v2::schema::CancelSessionNotification::new(
                    session.0.clone(),
                ),
            ),
        }
    }

    /// Waits until the harness has closed its output and all of it is handled.
    async fn closed(&self) {
        match self {
            Peer::V1(c) => c.incoming_closed().await,
            Peer::V2(c) => c.incoming_closed().await,
        }
    }

    fn is_closed(&self) -> bool {
        match self {
            Peer::V1(c) => c.is_incoming_closed(),
            Peer::V2(c) => c.is_incoming_closed(),
        }
    }
}

pub fn uses_v2() -> bool {
    env::var("AVIARY_ACP_VERSION").as_deref() == Ok("2")
}

use crate::confine;
use crate::event;
use crate::mcp::Titles;
use crate::show;
use crate::surfaces;
use crate::turn::{
    Cut, FAILED, FINISHED, OUTPUT_LIMIT, Order, Origin, Runner, STARTED, Start, Told,
};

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
    /// The runner ends the harness for it, with all that runs in it.
    cut: bool,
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
            cut: false,
        }
    }

    pub(crate) fn limit() -> Self {
        Self::new(
            OUTPUT_LIMIT,
            "Output limit exceeded. Ask for less output or split the work.",
        )
    }

    /// The harness told more at once than the runner takes.
    fn overlong() -> Self {
        Self::new(
            OUTPUT_LIMIT,
            format!(
                "The harness sent more than {} MiB at once. Have large results written to files.",
                pace::MAX_LINE >> 20
            ),
        )
    }

    fn cut(why: Cut) -> Self {
        let failure = match why {
            Cut::OutputLimit => Self::limit(),
            Cut::Unstopped => Self::harness("The harness did not stop in time, so it was ended."),
        };
        Self {
            cut: true,
            ..failure
        }
    }

    /// Returns the data of a failed event. A harness can say any amount, of
    /// which the beginning tells enough.
    pub(crate) fn to_json(&self) -> Value {
        const MOST: usize = 256 << 10;
        let beginning = |text: &str| text[..text.floor_char_boundary(MOST)].to_owned();
        let mut failed = json!({"reason": self.reason, "message": beginning(&self.message)});
        if let Some(data) = &self.data {
            let encoded = data.to_string();
            failed["data"] = match encoded.len() > MOST {
                true => json!(beginning(&encoded)),
                false => data.clone(),
            };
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
        let mut assigned = true;
        let result = run_harness(runner, order, &mut orders, &mut session, &mut assigned).await;
        runner.detach(match &result {
            Err(failure) if failure.reason == OUTPUT_LIMIT => OUTPUT_LIMIT,
            _ => "disconnected",
        });
        match result {
            Ok(next) => left = next,
            Err(failure) => {
                eprintln!("{failure}");
                // A new order can be queued while an idle harness disconnects.
                if assigned {
                    runner.emit(FAILED, failure.to_json());
                }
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
    assigned: &mut bool,
) -> Result<Option<Order>, Failure> {
    // The harness session of an earlier runner, if any.
    if session.is_none() {
        *session = remembered()?;
    }
    instruct(&first.start.instructions)?;
    let session_events = first.start.session_events;
    let limit = session_events.then(|| runner.attach()).transpose()?;
    let given_up = limit.as_ref().map(AbortRegistration::handle);
    let surfaces = first.start.surfaces;
    let drawing = drawing(surfaces)?;
    // Spawned here rather than by AcpAgent, to notice a harness that exits
    // between turns.
    let mut process = spawn(&first.start)?;
    let overlong = Arc::<AtomicBool>::default();
    let harness = ByteStreams::new(
        process.stdin.take().expect("no stdin").compat_write(),
        pace::Output::new(
            process.stdout.take().expect("no stdout").compat(),
            {
                let runner = Arc::clone(runner);
                move |cx: &Context<'_>| runner.poll_room(cx)
            },
            Arc::clone(&overlong),
        ),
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
        parent: OnceLock::new(),
        in_prompt: AtomicBool::new(false),
        session_events,
        context_told: AtomicBool::new(false),
        prompt: Default::default(),
    });
    // The turn that needs a new harness.
    let mut left = None;
    // The runner's own failure, if it ends the connection.
    let unready = Cell::new(None);

    let serve = async |harness: Peer| {
        // Cancellation before a prompt still reports the session. Ending the
        // harness must also interrupt one stuck in initialize, new or resume.
        let mut cancelled = false;
        let ready = tokio::select! {
            result = open_session(&harness, session.clone(), cwd, drawing, &mcp_servers, &report) => result,
            cut = async {
                loop {
                    match first.told.next().await {
                        Some(Told::End(cut)) => break cut,
                        Some(Told::Stop) => cancelled = true,
                        Some(_) => {}
                        None => break Cut::Unstopped,
                    }
                }
            } => Err(Failure::cut(cut)),
        };
        let (session_id, unsupported) = ready.map_err(|failure| {
            unready.set(Some(failure));
            agent_client_protocol::Error::internal_error()
        })?;
        if session_events {
            runner.connected(harness.clone());
        }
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
            *assigned = true;
            // It can close its output before its exit is noticed, or still be
            // telling of something after it was given up for a new one.
            if harness.is_closed() || given_up.as_ref().is_some_and(AbortHandle::is_aborted) {
                left = Some(Order {
                    start,
                    told,
                    before,
                });
                return Ok(());
            }
            if start.environment != environment
                || start.instructions != instructions
                || start.mcp_servers != mcp_servers
                || start.surfaces != surfaces
                || start.session_events != session_events
            {
                if runner.has_activity() {
                    let failure =
                        Failure::new("harness_busy", "Cannot replace a harness with active work.");
                    runner.emit(FAILED, failure.to_json());
                    *assigned = false;
                    continue;
                }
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
            runner.emit(STARTED, started);
            // Every turn of the harness goes without them, and says so.
            if !unsupported.is_empty() {
                runner.emit(UNSUPPORTED, json!({"servers": unsupported}));
            }
            // A turn cancelled before its prompt is sent is never sent: a
            // harness may fail if it is cancelled just as it receives the
            // prompt.
            while let Ok(told) = told.try_recv() {
                cancelled |= matches!(told, Told::Stop | Told::End(_));
            }
            if std::mem::take(&mut cancelled) {
                runner.emit(FINISHED, json!({"stop_reason": "cancelled"}));
                *assigned = false;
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
            match run_turn(&harness, &session_id, prompt, &mut told, &report).await {
                Ok(outcome) => {
                    let context_told = report.context_told.load(Ordering::Relaxed);
                    runner.emit(FINISHED, event::finished(outcome, context_told));
                }
                // Rejecting an input or reporting idle with an error
                // does not end independent work on this connection.
                Err(failure)
                    if runner.has_activity()
                        && !failure.cut
                        && failure.reason == "harness_error"
                        && !harness.is_closed() =>
                {
                    runner.emit(FAILED, failure.to_json());
                }
                Err(failure) => {
                    unready.set(Some(failure));
                    return Err(agent_client_protocol::Error::internal_error());
                }
            }
            *assigned = false;
        }
    };
    let connection = async {
        if uses_v2() && session_events {
            v2::connect(harness, report.clone(), async |peer| {
                serve(Peer::V2(peer)).await
            })
            .await
        } else {
            Client
                .v1()
                .on_receive_notification(
                    {
                        let report = report.clone();
                        let mut follow_up = None;
                        async move |notification: SessionNotification, _| {
                            if tells_of_work(&notification.update) {
                                report.runner.progressed();
                            }
                            dispatch(report.update(notification, &mut follow_up)).await
                        }
                    },
                    agent_client_protocol::on_receive_notification!(),
                )
                .on_receive_request(
                    {
                        let report = report.clone();
                        async move |request: RequestPermissionRequest, responder, _| {
                            let origin = report.origin(&request.session_id);
                            let accepted = report.runner.request_approval(
                                request.into(),
                                crate::turn::ReplyTo::V1(responder),
                                &report.titles,
                                origin,
                            )?;
                            dispatch(accepted).await
                        }
                    },
                    agent_client_protocol::on_receive_request!(),
                )
                .connect_with(harness, async |peer| serve(Peer::V1(peer)).await)
                .await
        }
    };
    let ended = match limit {
        Some(limit) => Abortable::new(connection, limit).await,
        None => Ok(connection.await),
    };
    match ended {
        Ok(result) => result.map_err(|error| match unready.take() {
            _ if overlong.load(Ordering::Relaxed) => Failure::overlong(),
            Some(failure) => failure,
            None => Failure::answered(error),
        })?,
        Err(_) if left.is_some() => {}
        Err(_) => return Err(Failure::limit()),
    }
    Ok(left)
}

async fn open_session(
    harness: &Peer,
    session: Option<SessionId>,
    cwd: PathBuf,
    drawing: Option<McpServer>,
    mcp_servers: &[crate::mcp::Server],
    report: &Arc<Report>,
) -> Result<(SessionId, Vec<Value>), Failure> {
    let harness = match harness {
        Peer::V1(peer) => peer,
        Peer::V2(peer) => return v2::open(peer, session, cwd, drawing, mcp_servers, report).await,
    };
    // A harness that cannot send notices may put them in the agent's
    // messages instead.
    let notices = ClientSessionCapabilities::new().notices(NoticeCapabilities::new());
    let mut capabilities = ClientCapabilities::new().session(notices);
    if report.session_events {
        capabilities = capabilities.subagents(SubagentCapabilities::new());
    }
    let initialized = harness
        .send_request(InitializeRequest::new(ProtocolVersion::V1).client_capabilities(capabilities))
        .block_task()
        .await
        .map_err(Failure::answered)?;
    if initialized.protocol_version != ProtocolVersion::V1 {
        // In v2 a prompt reply only acknowledges the input.
        return Err(Failure::harness("The harness did not select ACP v1."));
    }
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
            let _ = report.parent.set(session_id.clone());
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
            let (send, recv) = oneshot::channel();
            let report = Arc::clone(report);
            harness
                .prepare_request(NewSessionRequest::new(cwd).mcp_servers(servers))
                .on_receiving_result(async move |result| {
                    if let Ok(opened) = &result {
                        let _ = report.parent.set(opened.session_id.clone());
                    }
                    let _ = send.send(result);
                    Ok(())
                })
                .map_err(Failure::answered)?;
            let session_id = recv
                .await
                .map_err(Failure::harness)?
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
    harness: &Peer,
    session: &SessionId,
    prompt_blocks: Vec<ContentBlock>,
    told: &mut mpsc::UnboundedReceiver<Told>,
    report: &Arc<Report>,
) -> Result<PromptResponse, Failure> {
    let runner = &report.runner;
    let (send, prompt) = oneshot::channel();
    let wait = async {
        match harness {
            Peer::V2(peer) => v2::prompt(peer, session, prompt_blocks, report, send).await?,
            Peer::V1(harness) => {
                let report = Arc::clone(report);
                report.in_prompt.store(true, Ordering::Release);
                // Close the prompt in ACP dispatch order. A block_task waiter can wake
                // after the first autonomous notification has already been delivered.
                harness
                    .prepare_request(PromptRequest::new(session.clone(), prompt_blocks))
                    .on_receiving_result(async move |result| {
                        report.in_prompt.store(false, Ordering::Release);
                        let _ = send.send(result.map_err(Failure::answered));
                        Ok(())
                    })
                    .map_err(Failure::answered)?;
            }
        }
        // The acknowledgement leaves no request for the connection to fail,
        // so a harness that exits has to be noticed here. Its last messages
        // are handled first, and can still end the prompt.
        tokio::select! {
            biased;
            outcome = prompt => outcome.map_err(Failure::harness)?,
            () = harness.closed() => Err(Failure::harness("The harness exited.")),
        }
    }
    .fuse();
    futures::pin_mut!(wait);
    loop {
        futures::select_biased! {
            outcome = wait => return outcome,
            told = told.select_next_some() => match told {
                // Drop this harness even if it ignores cancellation or is
                // blocked writing to stdout. The turn owns the failure.
                Told::End(cut) => return Err(Failure::cut(cut)),
                Told::Stop => runner.stop_waiting(|| {
                    harness.cancel(session)
                }).map_err(Failure::answered)?,
                Told::Approval { request, option_id } => {
                    runner.answer_approval(&request, &option_id).map_err(Failure::answered)?;
                }
                Told::Surface { request, answer } => runner.answer_surface(&request, answer),
            },
        }
    }
}

/// Whether an update tells of work, rather than of the session itself. What
/// the runner does not know counts: a turn that works must not seem stalled.
fn tells_of_work(update: &SessionUpdate) -> bool {
    !matches!(
        update,
        SessionUpdate::AvailableCommandsUpdate(_)
            | SessionUpdate::ConfigOptionUpdate(_)
            | SessionUpdate::CurrentModeUpdate(_)
            | SessionUpdate::Notice(_)
            | SessionUpdate::SessionInfoUpdate(_)
            | SessionUpdate::UsageUpdate(_)
    )
}

// A callback error alone does not stop dispatch. At the session limit
// the connection has been aborted. Do not let any later messages through.
async fn dispatch(accepted: bool) -> Result<(), agent_client_protocol::Error> {
    if accepted {
        Ok(())
    } else {
        std::future::pending().await
    }
}

/// One connection, including the intervals between prompts.
struct Report {
    runner: Arc<Runner>,
    titles: Titles,
    parent: OnceLock<SessionId>,
    in_prompt: AtomicBool,
    session_events: bool,
    /// Whether the harness has told how full its context is in the turn.
    context_told: AtomicBool,
    prompt: v2::Prompt,
}

impl Report {
    fn origin(&self, session: &SessionId) -> Origin {
        let parent = self.parent.get() == Some(session);
        if parent && self.in_prompt.load(Ordering::Acquire) {
            Origin::Prompt
        } else if !self.session_events {
            Origin::Untracked
        } else if parent {
            Origin::Parent
        } else {
            Origin::Child
        }
    }

    fn update(&self, notification: SessionNotification, follow_up: &mut Option<MessageId>) -> bool {
        let SessionNotification {
            session_id, update, ..
        } = notification;
        // Live information from the harness, such as a warning about the
        // model. It is not something the agent does in the turn.
        if let SessionUpdate::Notice(notice) = update {
            let description = notice
                .description
                .map(|description| format!(": {description}"))
                .unwrap_or_default();
            eprintln!(
                "harness {}: {:.1000}{description:.1000}",
                event::name(&notice.severity),
                notice.title
            );
            return true;
        }
        let origin = self.origin(&session_id);
        if origin == Origin::Untracked {
            return true;
        }
        let mut foreground = origin == Origin::Prompt;
        match update {
            // A new prompt can start between chunks of a parent's follow-up.
            // Message IDs are local to a session.
            SessionUpdate::AgentMessageChunk(ref chunk)
            | SessionUpdate::AgentThoughtChunk(ref chunk) => {
                if origin == Origin::Parent {
                    *follow_up = chunk.message_id.clone().filter(|id| !id.0.is_empty());
                } else if foreground && follow_up.is_some() {
                    if chunk.message_id == *follow_up {
                        foreground = false;
                    } else {
                        *follow_up = None;
                    }
                }
            }
            SessionUpdate::SubagentUpdate(child) => {
                if !self.session_events
                    || child.session_id == session_id
                    || self
                        .parent
                        .get()
                        .is_none_or(|root| root == &child.session_id)
                {
                    return true;
                }
                return self.runner.subagent(&session_id, child, foreground);
            }
            // The title of a subagent's session is not the conversation's.
            SessionUpdate::SessionInfoUpdate(_) if origin == Origin::Child => return true,
            // Both transcripts carry the message, even inside a prompt.
            SessionUpdate::SessionMessage(message) => {
                return !self.session_events
                    || self
                        .runner
                        .session_update(&session_id, "session.message", json!(message));
            }
            SessionUpdate::SessionMessageChunk(chunk) => {
                return !self.session_events
                    || self.runner.session_update(
                        &session_id,
                        "session.message_chunk",
                        json!(chunk),
                    );
            }
            _ => {}
        }
        if foreground && matches!(update, SessionUpdate::UsageUpdate(_)) {
            self.context_told.store(true, Ordering::Relaxed);
        }
        let Some((name, data)) = event::of(update) else {
            return true;
        };
        self.publish(&session_id, foreground, name, data)
    }

    fn publish(
        &self,
        session_id: &SessionId,
        foreground: bool,
        name: &'static str,
        mut data: Value,
    ) -> bool {
        let tool = matches!(name, "tool.call" | "tool.update");
        if !foreground {
            if tool {
                self.titles.mark(&mut data);
            }
            return self.runner.session_update(session_id, name, data);
        }
        if tool {
            self.runner.tool(&self.titles, name, data);
        } else {
            self.runner.emit(name, data);
        }
        true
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
/// crate::confine tells. It gets a process group of its own: a signal to its
/// group, which the kernel sends too when the group is left with stopped
/// processes, would else end the runner, and the sandbox with it.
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
        .process_group(0)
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
