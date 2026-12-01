//! The runner of a session. It runs in the session's sandbox, takes turns
//! over HTTP one at a time, drives the harness over the Agent Client Protocol
//! (ACP), and records what the agent does as the numbered events of each turn.
//!
//!   PUT  /turns/{turn}                       starts a turn
//!   GET  /turns/{turn}/events                streams the turn's events
//!   POST /turns/{turn}/cancel                cancels the turn
//!   PUT  /turns/{turn}/approvals/{request}   answers an approval request
//!   PUT  /turns/{turn}/surfaces/{request}    answers the surface that a call waits on
//!   PUT  /files/{path}                       writes a file attached to a message
//!   GET  /workspace                          lists a directory of the workspace
//!   GET  /workspace/content                  reads a file of the workspace
//!   PUT  /workspace/content                  writes a file of the workspace
//!   GET  /workspace/search                   finds files of the workspace by name
//!   GET  /workspace/archive                  sends a directory of the workspace as a ZIP file
//!   GET  /healthz                            answers once the runner serves
//!
//! A turn's prompt is its message's text, followed by a link to each file
//! attached to the message. For a message that reports what a person did on
//! a surface, the A2UI message that tells an agent of the action follows the
//! text.
//!
//! Every request is idempotent, so a caller can retry one whose outcome it
//! does not know. Requests from the runner's own sandbox are refused, so that
//! the agent cannot answer its own approval requests.
//!
//! A permission request from the harness becomes an approval request of the
//! turn, which waits until a person answers it or the turn is cancelled or
//! ends.
//!
//! A harness also gets the runner's own MCP server, `aviary`, whose tool
//! `show` draws surfaces in the conversation: the runner checks each call's
//! A2UI messages and reports them as turn events. If the image says how the
//! harness titles tool calls, a call of show needs no approval and is
//! reported as a tool call only when it fails. A call may wait on one of the
//! surfaces until a person answers there; the wait is a request of the turn,
//! numbered with its approval requests, and the answer is the call's result.
//! A harness that starts for a message whose sender shows no surfaces gets
//! neither the server nor the skill that teaches to draw.
//!
//! The harness is started for the first turn and kept for later turns. A turn
//! gets a new harness if the last one exited or failed, or if the turn has a
//! different environment, instructions or set of MCP servers, or if its
//! sender shows surfaces and the last turn's did not, or the reverse. The
//! runner stores the harness session ID in the home, which outlives the
//! sandbox's processes, so a new harness, or a new runner in a sandbox that
//! kept only its files, resumes the same session.
//!
//! A harness reaches its MCP servers at their URLs, with each server's
//! headers. A server whose transport the harness does not support is left
//! out, and every turn of that harness names it in an `mcp.unsupported`
//! event. Calls of a server's tools name the server and the tool in `mcp`, if
//! the image says how the harness titles them.

use std::cell::Cell;
use std::collections::{BTreeMap, HashMap};
use std::convert::Infallible;
use std::env;
use std::error::Error;
use std::ffi::OsString;
use std::fmt::{self, Display};
use std::fs;
use std::io;
use std::path::{Path, PathBuf};
use std::process::{self, Stdio};
use std::str::FromStr;
use std::sync::{Arc, Mutex};

use agent_client_protocol::schema::ProtocolVersion;
use agent_client_protocol::v1::ConnectionTo;
use agent_client_protocol::v1::schema::{
    CancelNotification, ClientCapabilities, ClientSessionCapabilities, ContentBlock, ContentChunk,
    HttpHeader, InitializeRequest, McpCapabilities, McpServer, McpServerHttp, McpServerSse,
    McpServerStdio, NewSessionRequest, NoticeCapabilities, PermissionOptionKind, PromptRequest,
    RequestPermissionOutcome, RequestPermissionRequest, RequestPermissionResponse,
    ResumeSessionRequest, SelectedPermissionOutcome, SessionId, SessionNotification, SessionUpdate,
    TextContent, ToolCallContent, ToolCallStatus, ToolCallUpdate,
};
use agent_client_protocol::{AcpAgent, Agent, ByteStreams, Client, Responder, V1};
use axum::extract::connect_info::Connected;
use axum::extract::{ConnectInfo, DefaultBodyLimit, Path as Named, Request, State};
use axum::http::{HeaderMap, StatusCode, header};
use axum::middleware;
use axum::response::sse::{self, KeepAlive, Sse};
use axum::response::{IntoResponse, Response};
use axum::routing::{get, post, put};
use axum::serve::IncomingStream;
use axum::{Json, Router};
use futures::channel::mpsc;
use futures::{FutureExt, Stream, StreamExt};
use serde::{Deserialize, Serialize};
use serde_json::{Map, Value, json};
use tokio::io::{AsyncBufReadExt, AsyncReadExt, AsyncWriteExt, BufReader};
use tokio::net::{TcpListener, UnixListener, UnixStream};
use tokio::process::Command;
use tokio::signal::unix::{SignalKind, signal};
use tokio::sync::{oneshot, watch};
use tokio_util::compat::{TokioAsyncReadCompatExt, TokioAsyncWriteCompatExt};

mod a2ui;
mod files;
mod mcp;
mod surfaces;
mod workspace;

const HARNESS_COMMAND: &str = "AVIARY_HARNESS_COMMAND";
const MAX_TOOL_OUTPUT: &str = "AVIARY_MAX_TOOL_OUTPUT_BYTES";
const INSTRUCTIONS_FILE: &str = "AVIARY_INSTRUCTIONS_FILE";
/// The directory in which the harness reads skills.
const SKILLS_DIR: &str = "AVIARY_SKILLS_DIR";
const MCP_TOOL_TITLE: &str = "AVIARY_MCP_TOOL_TITLE";
const MCP_SERVERS: &str = "AVIARY_MCP_SERVERS";
const ADDRESS: &str = "AVIARY_RUNNER_ADDRESS";

/// The listen address if `AVIARY_RUNNER_ADDRESS` is not set.
const LISTENS: &str = "0.0.0.0:8700";

// The events that end a turn.
const FINISHED: &str = "finished";
const FAILED: &str = "failed";

const REQUESTED: &str = "approval.requested";
const RESOLVED: &str = "approval.resolved";

const SURFACE_UPDATE: &str = "surface.update";
const SURFACE_WAITING: &str = "surface.waiting";
const SURFACE_ANSWERED: &str = "surface.answered";
/// A call that waited on a surface ended without an answer: the turn was
/// stopped, or the harness cancelled the call.
const SURFACE_CANCELLED: &str = "surface.cancelled";

/// Names the MCP servers of a turn whose transport the harness does not
/// support.
const UNSUPPORTED: &str = "mcp.unsupported";

fn main() -> Result<(), Box<dyn Error>> {
    // Not the current-thread runtime: on it, waiting for the harness process
    // busy-polls and keeps a CPU busy for as long as the harness runs.
    let runtime = tokio::runtime::Builder::new_multi_thread()
        .worker_threads(1)
        .enable_all()
        .build()?;
    // The harness starts the runner's MCP server with the path of the
    // runner's socket.
    let mut arguments = env::args_os().skip(1);
    if arguments.next().is_some_and(|command| command == "mcp") {
        let socket = arguments
            .next()
            .ok_or("usage: aviary-runner mcp <socket> [<skill>]")?;
        let skill = arguments.next().map(PathBuf::from);
        return runtime.block_on(mcp::serve(socket.into(), skill));
    }
    runtime.block_on(serve())
}

/// Serves the HTTP API and runs turns until the process is killed.
async fn serve() -> Result<(), Box<dyn Error>> {
    // The harness works in the home's workspace, which a new session does
    // not have yet.
    let home = PathBuf::from(env::var("HOME")?);
    let workspace = home.join("workspace");
    fs::create_dir_all(&workspace)?;
    env::set_current_dir(&workspace)?;
    // Install the drawing skill at the path that show's description gives.
    // Where the harness reads skills, each harness gets it when it starts.
    let skills = home.join(".aviary/skills");
    surfaces::install(&skills)?;
    let address = env::var(ADDRESS).unwrap_or_else(|_| LISTENS.to_owned());
    let listener = TcpListener::bind(&address).await?;
    // Whoever starts the runner on port 0 reads the address from this line.
    let listens = listener.local_addr()?;
    println!("listening on {listens}");
    // SIGTERM means that the sandbox's worker is going away. The runner keeps
    // serving so that the sandbox, with the session in it, can still be
    // suspended before the worker goes.
    let mut ended = signal(SignalKind::terminate())?;
    tokio::spawn(async move {
        while ended.recv().await.is_some() {
            eprintln!("SIGTERM received; serving until the sandbox is suspended or deleted");
        }
    });
    // The runner's MCP server passes calls of show to the runner over this
    // socket.
    let socket = env::temp_dir().join(format!("aviary-runner-{}.sock", process::id()));
    match fs::remove_file(&socket) {
        Err(error) if error.kind() != io::ErrorKind::NotFound => return Err(error.into()),
        _ => {}
    }
    let calls = UnixListener::bind(&socket)?;
    let mcp = McpServer::Stdio(
        McpServerStdio::new(mcp::SERVER, env::current_exe()?).args(vec![
            "mcp".to_owned(),
            socket.to_string_lossy().into_owned(),
            skills
                .join(surfaces::SKILL)
                .join("SKILL.md")
                .to_string_lossy()
                .into_owned(),
        ]),
    );
    let (orders, ordered) = mpsc::unbounded();
    let runner = Arc::new(Runner {
        turn: Mutex::new(None),
        changed: watch::Sender::new(()),
        orders,
        mcp,
    });
    tokio::spawn(take_calls(runner.clone(), calls));
    let mut routes = Router::new()
        .route("/turns/{turn}", put(start))
        .route("/turns/{turn}/events", get(events))
        .route("/turns/{turn}/cancel", post(cancel))
        .route("/turns/{turn}/approvals/{request}", put(answer))
        .route("/turns/{turn}/surfaces/{request}", put(answer_surface))
        // No limit here: the installation limits attachments before they
        // reach the runner.
        .route(
            "/files/{*path}",
            put(files::receive).layer(DefaultBodyLimit::disable()),
        )
        .route("/workspace", get(workspace::list))
        // No limit here: whoever passes a file on limits its size.
        .route(
            "/workspace/content",
            get(workspace::read)
                .put(workspace::write)
                .layer(DefaultBodyLimit::disable()),
        )
        .route("/workspace/search", get(workspace::search))
        .route("/workspace/archive", get(workspace::archive))
        .route("/healthz", get(healthy))
        .with_state(runner.clone());
    // On a loopback address, as in the tests, every caller is local.
    if !listens.ip().is_loopback() {
        routes = routes.layer(middleware::from_fn(from_elsewhere));
    }
    let served = routes.into_make_service_with_connect_info::<Ours>();
    tokio::spawn(async move { axum::serve(listener, served).await });
    run_turns(&runner, ordered).await;
    Ok(())
}

/// Answers once the runner serves. It is the sandbox's wake-up probe.
async fn healthy() -> &'static str {
    "ok\n"
}

/// Whether a connection comes from the runner's own sandbox, that is, from a
/// loopback address or from the sandbox's own address.
#[derive(Clone, Copy)]
struct Ours(bool);

impl Connected<IncomingStream<'_, TcpListener>> for Ours {
    fn connect_info(stream: IncomingStream<'_, TcpListener>) -> Self {
        let remote = stream.remote_addr().ip().to_canonical();
        Ours(match stream.io().local_addr() {
            Ok(local) => remote.is_loopback() || local.ip().to_canonical() == remote,
            // Fail closed.
            Err(_) => true,
        })
    }
}

/// Refuses requests from the runner's own sandbox.
async fn from_elsewhere(
    ConnectInfo(Ours(ours)): ConnectInfo<Ours>,
    request: Request,
    next: middleware::Next,
) -> Response {
    if ours {
        return (
            StatusCode::FORBIDDEN,
            "requests from the runner's own sandbox are forbidden\n",
        )
            .into_response();
    }
    next.run(request).await
}

/// The state shared by the HTTP handlers and the harness loop.
struct Runner {
    /// The running turn, or the last one.
    turn: Mutex<Option<Turn>>,
    /// Notifies event readers that the turn has changed.
    changed: watch::Sender<()>,
    /// Sends started turns to the harness loop.
    orders: mpsc::UnboundedSender<Order>,
    /// The runner's own MCP server, which every harness gets.
    mcp: McpServer,
}

struct Turn {
    id: String,
    /// An event's number is its index plus one.
    events: Vec<Event>,
    ended: bool,
    /// Sends cancellations and answers to approval requests to the harness
    /// loop, in order.
    tell: mpsc::UnboundedSender<Told>,
    /// How many requests for a person the turn has made: its approval
    /// requests and the calls of show that wait on a surface.
    requests: usize,
    /// The call of show that waits for a person to answer, if any.
    waiting: Option<Waiting>,
}

/// A call of show that waits for a person to answer on a surface.
struct Waiting {
    request: String,
    surface: String,
    answer: oneshot::Sender<mcp::Reply>,
}

impl Turn {
    /// Appends an event. An event that ends the turn also fails the call of
    /// show that waits, if any.
    fn push(&mut self, name: &'static str, data: &Value) {
        self.events.push(Event {
            name,
            data: data.to_string(),
        });
        if name == FINISHED || name == FAILED {
            self.ended = true;
            self.waiting = None;
            surfaces::end(&self.id);
        }
    }
}

#[derive(Clone)]
struct Event {
    name: &'static str,
    /// Serialized JSON.
    data: String,
}

/// A started turn, on its way to the harness loop.
struct Order {
    start: Start,
    told: mpsc::UnboundedReceiver<Told>,
}

/// The request body that starts a turn.
#[derive(Deserialize)]
struct Start {
    /// The user's message.
    text: String,
    /// The message's files, in order, as paths relative to the attachments
    /// directory, where they were written beforehand.
    #[serde(default)]
    files: Vec<String>,
    /// The files elsewhere that the message names, in order.
    #[serde(default)]
    links: Vec<files::Link>,
    /// The agent's instructions, written to the instructions file before
    /// every turn.
    #[serde(default)]
    instructions: String,
    /// Variables added to the runner's environment for the harness, such as
    /// the agent's model. A harness keeps those that it started with, so a
    /// turn that has others gets a new harness.
    #[serde(default)]
    environment: BTreeMap<String, String>,
    /// The MCP servers that the harness can use. A harness keeps those that
    /// it started with too.
    #[serde(default)]
    mcp_servers: Vec<Mcp>,
    /// What a person did on a surface of an earlier turn, if the message
    /// reports that: a button's action.
    #[serde(default)]
    action: Option<surfaces::Acted>,
    /// Whether the sender of the message shows the surfaces that the agent
    /// draws, which it does not unless the request says so. A harness draws
    /// them or not as it started.
    #[serde(default)]
    surfaces: bool,
}

/// An MCP server of a turn.
#[derive(Deserialize, Clone, PartialEq)]
struct Mcp {
    /// Names the server in the events of the turn.
    id: String,
    /// Names the server, and its tools, to the harness.
    name: String,
    /// "http" for Streamable HTTP, or "sse".
    transport: String,
    url: String,
    /// Sent with every request to the server.
    #[serde(default)]
    headers: Vec<Header>,
}

/// A header of the requests to an MCP server.
#[derive(Deserialize, Clone, PartialEq)]
struct Header {
    name: String,
    value: String,
}

/// The request body that answers an approval request.
#[derive(Deserialize)]
struct Answer {
    option_id: String,
}

/// The request body that answers a surface: what the person said, with a
/// button or in words, and the surface's data if the person changed it.
#[derive(Deserialize)]
struct Answered {
    text: String,
    #[serde(default)]
    action: Option<Action>,
    #[serde(default)]
    data: Option<Map<String, Value>>,
}

/// The action of a button that a person pressed.
#[derive(Deserialize, Serialize)]
struct Action {
    name: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    context: Option<Map<String, Value>>,
}

/// A message from an HTTP handler to the running turn.
enum Told {
    Stop,
    Answer { request: String, option_id: String },
}

impl Runner {
    /// Appends an event to the running turn, if there is one.
    fn emit(&self, name: &'static str, data: &Value) {
        let mut turn = self.turn.lock().expect("turn lock poisoned");
        if let Some(turn) = turn.as_mut().filter(|turn| !turn.ended) {
            turn.push(name, data);
        }
        drop(turn);
        self.changed.send_replace(());
    }

    /// Returns the number of the running turn's next request for a person.
    fn request(&self) -> String {
        let mut turn = self.turn.lock().expect("turn lock poisoned");
        let number = turn.as_mut().map_or(0, |turn| {
            turn.requests += 1;
            turn.requests
        });
        number.to_string()
    }

    /// Draws what a call of show draws in the running turn, and returns
    /// whether the call waits.
    fn show(&self, show: surfaces::Show) -> Result<Shown, String> {
        let mut turn = self.turn.lock().expect("turn lock poisoned");
        let Some(turn) = turn.as_mut().filter(|turn| !turn.ended) else {
            return Err("No turn is running.".to_owned());
        };
        if let (Some(_), Some(waiting)) = (&show.waits, &turn.waiting) {
            return Err(format!(
                "A call already waits on surface {:?}: a turn waits on one surface at a time.",
                waiting.surface
            ));
        }
        for (surface, message) in surfaces::take(&turn.id, &show)? {
            turn.push(SURFACE_UPDATE, &json!({"id": surface, "message": message}));
        }
        let shown = match show.waits {
            None => Shown::Now,
            Some(surface) => {
                turn.requests += 1;
                let request = turn.requests.to_string();
                turn.push(SURFACE_WAITING, &json!({"id": surface, "request": request}));
                let (answer, answered) = oneshot::channel();
                turn.waiting = Some(Waiting {
                    request: request.clone(),
                    surface,
                    answer,
                });
                Shown::Waiting {
                    turn: turn.id.clone(),
                    request,
                    answered,
                }
            }
        };
        self.changed.send_replace(());
        Ok(shown)
    }

    /// Gives the answer to the call that waits on request `request` of turn
    /// `id`, or returns 404 if it is not the current turn. Answers that are
    /// repeated or late are ignored.
    fn answer_surface(&self, id: &str, request: &str, answer: Answered) -> StatusCode {
        let mut turn = self.turn.lock().expect("turn lock poisoned");
        let Some(turn) = turn.as_mut().filter(|turn| turn.id == id) else {
            return StatusCode::NOT_FOUND;
        };
        let Some(waiting) = turn.waiting.take_if(|waiting| waiting.request == request) else {
            return StatusCode::NO_CONTENT;
        };
        // The agent gets what the person said. The surface's data is for
        // redrawing the surface as the person left it.
        let action = answer.action.map(|action| json!(action));
        let answered = object([
            ("text", Some(json!(answer.text))),
            ("action", action.clone()),
        ]);
        turn.push(
            SURFACE_ANSWERED,
            &object([
                ("id", Some(json!(waiting.surface))),
                ("request", Some(json!(waiting.request))),
                ("text", Some(json!(answer.text))),
                ("action", action),
                ("data", answer.data.map(Value::Object)),
            ]),
        );
        let _ = waiting.answer.send(mcp::Reply::Text(answered.to_string()));
        self.changed.send_replace(());
        StatusCode::NO_CONTENT
    }

    /// Ends the call that waits in turn `id`, if any, without an answer: the
    /// call fails with `why`. With `request`, only the call that waits on it.
    fn unwait(&self, id: &str, request: Option<&str>, why: &str) {
        let mut turn = self.turn.lock().expect("turn lock poisoned");
        let Some(turn) = turn.as_mut().filter(|turn| turn.id == id && !turn.ended) else {
            return;
        };
        let Some(waiting) = turn
            .waiting
            .take_if(|waiting| request.is_none_or(|request| waiting.request == request))
        else {
            return;
        };
        turn.push(
            SURFACE_CANCELLED,
            &json!({"id": waiting.surface, "request": waiting.request}),
        );
        let _ = waiting.answer.send(mcp::Reply::Error(why.to_owned()));
        self.changed.send_replace(());
    }

    /// Ends the call that waits in the running turn, if any, as unwait does.
    fn stop_waiting(&self, why: &str) {
        let id = self
            .turn
            .lock()
            .expect("turn lock poisoned")
            .as_ref()
            .map(|turn| turn.id.clone());
        if let Some(id) = id {
            self.unwait(&id, None, why);
        }
    }

    /// Ends the running turn, if there is one, with a failed event.
    fn fail(&self, failure: &Failure) {
        self.emit(FAILED, &failure.to_json());
    }

    /// Returns the event of turn `id` that follows event number `after`.
    fn next(&self, id: &str, after: usize) -> Next {
        let turn = self.turn.lock().expect("turn lock poisoned");
        match turn.as_ref().filter(|turn| turn.id == id) {
            // The runner has moved on to another turn.
            None => Next::Over,
            Some(turn) => match turn.events.get(after) {
                Some(event) => Next::Event(event.clone()),
                None if turn.ended => Next::Over,
                None => Next::Later,
            },
        }
    }

    /// Sends `told` to turn `id`, or returns 404 if it is not the current turn.
    fn tell(&self, id: &str, told: Told) -> StatusCode {
        let turn = self.turn.lock().expect("turn lock poisoned");
        match turn.as_ref().filter(|turn| turn.id == id) {
            None => StatusCode::NOT_FOUND,
            Some(turn) => {
                // Fails only if the turn has ended, which is not an error.
                let _ = turn.tell.unbounded_send(told);
                StatusCode::NO_CONTENT
            }
        }
    }
}

/// What a call of show does once it has drawn.
enum Shown {
    /// Returns.
    Now,
    /// Waits for the answer to request `request` of turn `turn`.
    Waiting {
        turn: String,
        request: String,
        answered: oneshot::Receiver<mcp::Reply>,
    },
}

enum Next {
    Event(Event),
    /// No new event yet, and the turn has not ended.
    Later,
    Over,
}

async fn start(
    State(runner): State<Arc<Runner>>,
    Named(id): Named<String>,
    Json(start): Json<Start>,
) -> StatusCode {
    if start.files.iter().any(|file| files::below(file).is_none()) {
        return StatusCode::BAD_REQUEST;
    }
    let mut turn = runner.turn.lock().expect("turn lock poisoned");
    match turn.as_ref() {
        Some(turn) if turn.id == id => return StatusCode::NO_CONTENT,
        Some(turn) if !turn.ended => {
            // The Supervisor gives a turn only once the one before it has
            // ended, so this one was left behind, as by a snapshot taken while
            // it ran. Stop it, and refuse the new turn until it has stopped.
            let _ = turn.tell.unbounded_send(Told::Stop);
            return StatusCode::CONFLICT;
        }
        _ => {}
    }
    let (tell, told) = mpsc::unbounded();
    *turn = Some(Turn {
        id,
        events: Vec::new(),
        ended: false,
        tell,
        requests: 0,
        waiting: None,
    });
    let _ = runner.orders.unbounded_send(Order { start, told });
    StatusCode::NO_CONTENT
}

/// Streams the turn's events as server-sent events, with the event number as
/// the ID. A client that reconnects with Last-Event-ID gets the events after
/// that number. The stream ends when the turn does.
async fn events(
    State(runner): State<Arc<Runner>>,
    Named(id): Named<String>,
    headers: HeaderMap,
) -> Result<Sse<impl Stream<Item = Result<sse::Event, Infallible>>>, StatusCode> {
    let after = headers
        .get(header::HeaderName::from_static("last-event-id"))
        .and_then(|after| after.to_str().ok())
        .and_then(|after| after.parse::<usize>().ok())
        .unwrap_or(0);
    let known = runner
        .turn
        .lock()
        .expect("turn lock poisoned")
        .as_ref()
        .is_some_and(|turn| turn.id == id);
    if !known {
        return Err(StatusCode::NOT_FOUND);
    }
    let changed = runner.changed.subscribe();
    let events = futures::stream::unfold((changed, after), move |(mut changed, after)| {
        let runner = runner.clone();
        let id = id.clone();
        async move {
            loop {
                // Marks the current value as seen before reading, so that no
                // change is missed.
                changed.borrow_and_update();
                match runner.next(&id, after) {
                    Next::Event(event) => {
                        let sent = sse::Event::default()
                            .id((after + 1).to_string())
                            .event(event.name)
                            .data(event.data);
                        return Some((Ok(sent), (changed, after + 1)));
                    }
                    Next::Over => return None,
                    Next::Later => changed.changed().await.ok()?,
                }
            }
        }
    });
    Ok(Sse::new(events).keep_alive(KeepAlive::default()))
}

async fn cancel(State(runner): State<Arc<Runner>>, Named(id): Named<String>) -> StatusCode {
    runner.tell(&id, Told::Stop)
}

async fn answer(
    State(runner): State<Arc<Runner>>,
    Named((id, request)): Named<(String, String)>,
    Json(answer): Json<Answer>,
) -> StatusCode {
    let option_id = answer.option_id;
    runner.tell(&id, Told::Answer { request, option_id })
}

async fn answer_surface(
    State(runner): State<Arc<Runner>>,
    Named((id, request)): Named<(String, String)>,
    Json(answer): Json<Answered>,
) -> StatusCode {
    runner.answer_surface(&id, &request, answer)
}

/// Takes the calls of show that the runner's MCP server passes on, one
/// connection per call.
async fn take_calls(runner: Arc<Runner>, calls: UnixListener) {
    loop {
        match calls.accept().await {
            Ok((call, _)) => {
                tokio::spawn(take_call(runner.clone(), call));
            }
            Err(error) => {
                eprintln!("take a call of show: {error}");
                tokio::time::sleep(std::time::Duration::from_millis(100)).await;
            }
        }
    }
}

/// Takes a call of show: reads its arguments as a line of JSON and writes
/// the reply as another. The MCP server cancels a call by closing the
/// connection.
async fn take_call(runner: Arc<Runner>, call: UnixStream) {
    // A call's messages fit within a turn's limit, with room for the JSON
    // around them.
    let longest = surfaces::MAX_TURN_BYTES as u64 + 65536;
    let (read, mut write) = call.into_split();
    let mut read = BufReader::new(read.take(longest));
    let mut line = String::new();
    if read.read_line(&mut line).await.unwrap_or(0) == 0 {
        return;
    }
    read.get_mut().set_limit(u64::MAX);
    let reply = if !line.ends_with('\n') {
        mcp::Reply::Error(format!(
            "The arguments of a call may have {} bytes.",
            surfaces::MAX_TURN_BYTES
        ))
    } else {
        // Parsed through a Value so that errors in the arguments give no
        // position: the agent did not write this line.
        match serde_json::from_str(&line)
            .and_then(serde_json::from_value)
            .map_err(|error| error.to_string())
            .and_then(|show| runner.show(show))
        {
            Ok(Shown::Now) => mcp::Reply::Text("Shown.".to_owned()),
            Ok(Shown::Waiting {
                turn,
                request,
                answered,
            }) => {
                let mut rest = Vec::new();
                tokio::select! {
                    answer = answered => answer.unwrap_or_else(|_| {
                        mcp::Reply::Error("The turn has ended.".to_owned())
                    }),
                    _ = read.read_to_end(&mut rest) => {
                        runner.unwait(&turn, Some(&request), "The call was cancelled.");
                        return;
                    }
                }
            }
            Err(error) => mcp::Reply::Error(error),
        }
    };
    let reply = serde_json::to_string(&reply).expect("serialize reply");
    let _ = write.write_all(format!("{reply}\n").as_bytes()).await;
}

/// The reason a turn failed, as reported in its failed event.
#[derive(Debug)]
struct Failure {
    /// harness_error, resume_failed or runner_error.
    reason: &'static str,
    message: String,
}

impl Failure {
    /// The harness could not be started or returned an error, which includes
    /// errors of the model provider.
    fn harness(error: impl Display) -> Self {
        Self::new("harness_error", error)
    }

    /// The harness returned an error. Only the message is kept: the error
    /// data is meant for programs, not people.
    fn answered(error: agent_client_protocol::Error) -> Self {
        Self::harness(error.message)
    }

    /// The harness could not resume its session, for example because its
    /// stored state is gone or unreadable.
    fn forgotten(error: agent_client_protocol::Error) -> Self {
        Self::new(
            "resume_failed",
            format!("resume harness session: {}", error.message),
        )
    }

    /// An error of the runner itself, such as a missing variable.
    fn runner(error: impl Display) -> Self {
        Self::new("runner_error", error)
    }

    fn new(reason: &'static str, error: impl Display) -> Self {
        // Harness errors can be long, and are stored with the turn.
        let message = error.to_string().chars().take(2000).collect();
        Self { reason, message }
    }

    fn to_json(&self) -> Value {
        json!({"reason": self.reason, "message": self.message})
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
async fn run_turns(runner: &Arc<Runner>, mut orders: mpsc::UnboundedReceiver<Order>) {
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
                runner.fail(&failure);
            }
        }
    }
}

/// Starts a harness and runs turns on it, beginning with `first`, until the
/// harness exits or a turn fails. A turn whose environment, instructions or
/// MCP servers differ from those of `first`, or whose sender shows surfaces
/// where the sender of `first` shows none, or the reverse, is returned
/// instead of run, since a harness may read them only when it starts.
async fn run_harness(
    runner: &Arc<Runner>,
    first: Order,
    orders: &mut mpsc::UnboundedReceiver<Order>,
    session: &mut Option<SessionId>,
) -> Result<Option<Order>, Failure> {
    // The harness session of an earlier runner, if any.
    if session.is_none() {
        *session = remembered()?;
    }
    instruct(&first.start.instructions)?;
    // The harness draws surfaces only for a sender that shows them: it gets
    // the skill where it reads skills, if the image says where, and the
    // runner's MCP server, or neither.
    let surfaces = first.start.surfaces;
    if let Ok(directory) = env::var(SKILLS_DIR) {
        let directory = Path::new(&directory);
        if surfaces {
            surfaces::install(directory).map_err(Failure::runner)?;
        } else {
            surfaces::remove(directory).map_err(Failure::runner)?;
        }
    }
    // Spawned here rather than by AcpAgent, to notice a harness that exits
    // between turns.
    let command = variable(HARNESS_COMMAND)?;
    let command = AcpAgent::from_str(&command)
        .map_err(Failure::harness)?
        .into_config();
    let mut process = Command::new(command.command())
        .args(command.arguments())
        .envs(installing()?)
        .envs(command.environment())
        .envs(&first.start.environment)
        // For an image that configures the harness for each server.
        .env(MCP_SERVERS, server_names(&first.start.mcp_servers))
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .kill_on_drop(true)
        .spawn()
        .map_err(|error| {
            Failure::harness(format!("start {}: {error}", command.command().display()))
        })?;
    let harness = ByteStreams::new(
        process.stdin.take().expect("no stdin").compat_write(),
        process.stdout.take().expect("no stdout").compat(),
    );
    let ended = process.wait().fuse();
    futures::pin_mut!(ended);
    let cwd = env::current_dir().map_err(Failure::runner)?;
    // Unset or 0 means no limit.
    let longest = env::var(MAX_TOOL_OUTPUT)
        .ok()
        .and_then(|bytes| bytes.parse::<usize>().ok())
        .filter(|bytes| *bytes > 0);
    let environment = first.start.environment.clone();
    let instructions = first.start.instructions.clone();
    let mcp_servers = first.start.mcp_servers.clone();
    let titles = Arc::new(McpTitles::new(
        &env::var(MCP_TOOL_TITLE).unwrap_or_default(),
        &mcp_servers,
    ));
    // The turn that needs a new harness.
    let mut left = None;
    // Set when session/resume fails.
    let forgotten = Cell::new(false);
    // The runner's own failure, if it ends the connection.
    let unready = Cell::new(None);
    // Approval requests to pass on to a person.
    let (asked, mut asking) = mpsc::unbounded();
    let mut next = Some(first);

    Client
        .v1()
        .on_receive_notification(
            {
                let runner = runner.clone();
                let titles = titles.clone();
                async move |notification: SessionNotification, _| {
                    match notification.update {
                        // Live information from the harness, such as a
                        // warning about the model. It is not something the
                        // agent does in the turn.
                        SessionUpdate::Notice(notice) => {
                            let description = notice
                                .description
                                .map(|description| format!(": {description}"))
                                .unwrap_or_default();
                            eprintln!(
                                "harness {}: {}{description}",
                                name(&notice.severity),
                                notice.title
                            );
                        }
                        update => {
                            if let Some((name, mut data)) = event(update, longest) {
                                let call = name == "tool.call" || name == "tool.update";
                                // What show draws is reported, not the call,
                                // unless the call failed.
                                if call && titles.shows(&data) {
                                    if let Some(failed) = titles.failed(&data) {
                                        runner.emit("tool.call", &failed);
                                    }
                                } else {
                                    if call {
                                        titles.mark(&mut data);
                                    }
                                    runner.emit(name, &data);
                                }
                            }
                        }
                    }
                    Ok(())
                }
            },
            agent_client_protocol::on_receive_notification!(),
        )
        .on_receive_request(
            async move |request: RequestPermissionRequest, responder, _| {
                // Answered later, by the turn loop.
                asked.unbounded_send((request, responder)).map_err(|_| {
                    agent_client_protocol::Error::internal_error().data("approval channel closed")
                })
            },
            agent_client_protocol::on_receive_request!(),
        )
        .connect_with(harness, async |harness: ConnectionTo<Agent>| {
            // A harness that cannot send notices may put them in the agent's
            // messages instead.
            let notices = ClientSessionCapabilities::new().notices(NoticeCapabilities::new());
            let initialized = harness
                .send_request(
                    InitializeRequest::new(ProtocolVersion::V1)
                        .client_capabilities(ClientCapabilities::new().session(notices)),
                )
                .block_task()
                .await?;
            let takes = &initialized.agent_capabilities.mcp_capabilities;
            let (supported, unsupported): (Vec<&Mcp>, Vec<&Mcp>) = mcp_servers
                .iter()
                .partition(|server| supports(takes, server));
            let mut servers = Vec::new();
            if surfaces {
                servers.push(runner.mcp.clone());
            }
            servers.extend(supported.into_iter().map(given));
            for server in &unsupported {
                eprintln!(
                    "leaving out MCP server {}: the harness does not support {}",
                    server.name, server.transport
                );
            }
            // Every turn of the harness goes without them, and says so.
            let unsupported = (!unsupported.is_empty()).then(|| {
                let servers: Vec<Value> = unsupported
                    .iter()
                    .map(|server| {
                        json!({"id": server.id, "name": server.name, "transport": server.transport})
                    })
                    .collect();
                json!({ "servers": servers })
            });
            let session_id = match session.clone() {
                Some(session_id) => {
                    harness
                        .send_request(
                            ResumeSessionRequest::new(session_id.clone(), cwd).mcp_servers(servers),
                        )
                        .block_task()
                        .await
                        .inspect_err(|_| forgotten.set(true))?;
                    session_id
                }
                None => {
                    let session_id = harness
                        .send_request(NewSessionRequest::new(cwd).mcp_servers(servers))
                        .block_task()
                        .await?
                        .session_id;
                    if let Err(failure) = remember(&session_id) {
                        unready.set(Some(failure));
                        return Err(agent_client_protocol::Error::internal_error());
                    }
                    session_id
                }
            };
            *session = Some(session_id.clone());
            loop {
                let Order { start, mut told } = match next.take() {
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
                    left = Some(Order { start, told });
                    return Ok(());
                }
                // Again for every turn, since the agent can change the file.
                if let Err(failure) = instruct(&start.instructions) {
                    unready.set(Some(failure));
                    return Err(agent_client_protocol::Error::internal_error());
                }
                runner.emit(
                    "started",
                    &json!({"harness_session_id": session_id.to_string()}),
                );
                if let Some(unsupported) = &unsupported {
                    runner.emit(UNSUPPORTED, unsupported);
                }
                // A turn cancelled before its prompt is sent is never sent: a
                // harness may fail if it is cancelled just as it receives the
                // prompt.
                let mut stopping = false;
                while let Ok(told) = told.try_recv() {
                    stopping |= matches!(told, Told::Stop);
                }
                if stopping {
                    runner.emit(FINISHED, &json!({"stop_reason": "cancelled"}));
                    continue;
                }
                let mut prompt = match files::prompt(start.text, &start.files, &start.links) {
                    Ok(prompt) => prompt,
                    Err(error) => {
                        unready.set(Some(Failure::runner(error)));
                        return Err(agent_client_protocol::Error::internal_error());
                    }
                };
                // The A2UI message that tells the agent of the action goes
                // after the text.
                if let Some(action) = &start.action {
                    let text = prompt
                        .iter()
                        .take_while(|block| matches!(block, ContentBlock::Text(_)))
                        .count();
                    prompt.insert(text, ContentBlock::Text(TextContent::new(action.told())));
                }
                let prompt = harness
                    .send_request(PromptRequest::new(session_id.clone(), prompt))
                    .block_task()
                    .fuse();
                futures::pin_mut!(prompt);
                // Approval requests wait for an answer for as long as the
                // turn runs.
                let mut waiting: Vec<Asked> = Vec::new();
                // The prompt returns when the turn ends, also after a
                // cancellation.
                let outcome = loop {
                    futures::select! {
                        // Fails if the harness exits mid-turn.
                        outcome = prompt => break outcome?,
                        told = told.select_next_some() => match told {
                            Told::Stop => {
                                // A turn may be cancelled more than once.
                                if !stopping {
                                    harness.send_notification(CancelNotification::new(session_id.clone()))?;
                                    stopping = true;
                                }
                                // Only now, so that the harness, already
                                // told to stop, ends the turn as cancelled.
                                runner.stop_waiting("The turn was stopped.");
                                // ACP requires pending permission requests
                                // to be answered as cancelled.
                                for asked in waiting.drain(..) {
                                    asked.responder.respond(RequestPermissionResponse::new(
                                        RequestPermissionOutcome::Cancelled,
                                    ))?;
                                    runner.emit(RESOLVED, &resolved(&asked.id, "cancelled", None));
                                }
                            }
                            // Answers that are repeated, late, or not among
                            // the request's options are ignored.
                            Told::Answer { request, option_id } => {
                                let answered = waiting.iter().position(|asked| {
                                    asked.id == request && asked.option(&option_id).is_some()
                                });
                                if let Some(at) = answered {
                                    let asked = waiting.remove(at);
                                    let option = asked.option(&option_id).expect("found above");
                                    asked.responder.respond(RequestPermissionResponse::new(option))?;
                                    runner.emit(
                                        RESOLVED,
                                        &resolved(&asked.id, "selected", Some(&option_id)),
                                    );
                                }
                            }
                        },
                        (request, responder) = asking.select_next_some() => {
                            if stopping {
                                responder.respond(RequestPermissionResponse::new(
                                    RequestPermissionOutcome::Cancelled,
                                ))?;
                                continue;
                            }
                            // Drawing a surface needs nobody's approval.
                            let call = &request.tool_call;
                            let call = json!({"id": call.tool_call_id.to_string(), "title": call.fields.title});
                            if titles.shows(&call) && let Some(allowed) = allowing(&request) {
                                responder.respond(RequestPermissionResponse::new(allowed))?;
                                continue;
                            }
                            let id = runner.request();
                            let mut data = requested(&id, &request, longest);
                            titles.mark(&mut data["tool_call"]);
                            runner.emit(REQUESTED, &data);
                            waiting.push(Asked { id, request, responder });
                        }
                    }
                };
                let usage = outcome.usage.map(|usage| {
                    object([
                        ("total_tokens", Some(json!(usage.total_tokens))),
                        ("input_tokens", Some(json!(usage.input_tokens))),
                        ("output_tokens", Some(json!(usage.output_tokens))),
                        ("thought_tokens", usage.thought_tokens.map(Value::from)),
                        (
                            "cached_read_tokens",
                            usage.cached_read_tokens.map(Value::from),
                        ),
                        (
                            "cached_write_tokens",
                            usage.cached_write_tokens.map(Value::from),
                        ),
                    ])
                });
                runner.emit(
                    FINISHED,
                    &object([
                        ("stop_reason", Some(json!(name(&outcome.stop_reason)))),
                        ("usage", usage),
                    ]),
                );
            }
        })
        .await
        .map_err(|error| match unready.take() {
            Some(failure) => failure,
            None if forgotten.get() => Failure::forgotten(error),
            None => Failure::answered(error),
        })?;
    Ok(left)
}

/// Returns the environment that makes what the agent installs go into the
/// session's home, which outlives the harness: npm and pip install under
/// ~/.local, whose bin directory comes first on PATH. pip falls back to
/// ~/.local by itself when it cannot write to the system Python, but Debian
/// allows that outside a virtual environment only with
/// PIP_BREAK_SYSTEM_PACKAGES.
fn installing() -> Result<[(&'static str, OsString); 3], Failure> {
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

/// Returns the names of the MCP servers, separated by spaces.
fn server_names(servers: &[Mcp]) -> String {
    let names: Vec<&str> = servers.iter().map(|server| server.name.as_str()).collect();
    names.join(" ")
}

/// Reports whether the harness supports the transport of the MCP server, as
/// it says in its response to `initialize`.
fn supports(takes: &McpCapabilities, server: &Mcp) -> bool {
    match server.transport.as_str() {
        "http" => takes.http,
        "sse" => takes.sse,
        _ => false,
    }
}

/// Returns the MCP server in its ACP form.
fn given(server: &Mcp) -> McpServer {
    let headers: Vec<HttpHeader> = server
        .headers
        .iter()
        .map(|header| HttpHeader::new(&header.name, &header.value))
        .collect();
    if server.transport == "sse" {
        McpServer::Sse(McpServerSse::new(&server.name, &server.url).headers(headers))
    } else {
        McpServer::Http(McpServerHttp::new(&server.name, &server.url).headers(headers))
    }
}

/// Tells calls of MCP servers' tools from calls of the harness's own tools by
/// their titles. The image gives the title format in `AVIARY_MCP_TOOL_TITLE`,
/// with `{server}` and `{tool}` for the server's and the tool's names, such
/// as `{server}: {tool}`.
#[derive(Default)]
struct McpTitles {
    servers: Vec<McpTitle>,
    /// The title of a call of show, if the image gives the format.
    show: Option<String>,
    /// The calls of show by ID, since their updates may have no title, with
    /// what the harness has reported of each.
    shown: Mutex<HashMap<String, Map<String, Value>>>,
}

/// The title of a call of a server's tool: the text before and after the
/// tool's name.
struct McpTitle {
    id: String,
    name: String,
    before: String,
    after: String,
}

impl McpTitles {
    fn new(form: &str, servers: &[Mcp]) -> Self {
        let Some((before, after)) = form.split_once("{tool}") else {
            return Self::default();
        };
        let ours = |part: &str| part.replace("{server}", mcp::SERVER);
        Self {
            servers: servers
                .iter()
                .map(|server| McpTitle {
                    id: server.id.clone(),
                    name: server.name.clone(),
                    before: before.replace("{server}", &server.name),
                    after: after.replace("{server}", &server.name),
                })
                .collect(),
            show: Some(format!("{}{}{}", ours(before), mcp::SHOW, ours(after))),
            shown: Mutex::default(),
        }
    }

    /// Reports whether the tool call is a call of show.
    fn shows(&self, call: &Value) -> bool {
        let Some(id) = call.get("id").and_then(Value::as_str) else {
            return false;
        };
        let mut shown = self.shown.lock().expect("shown lock poisoned");
        if shown.contains_key(id) {
            return true;
        }
        let title = call.get("title").and_then(Value::as_str);
        let shows = title.is_some() && title == self.show.as_deref();
        if shows {
            shown.insert(id.to_owned(), Map::new());
        }
        shows
    }

    /// Adds what the harness reports of a call of show, and returns the call
    /// once it has failed, with its input and what went wrong, marked as a
    /// call of the `aviary` server's `show` tool.
    fn failed(&self, call: &Value) -> Option<Value> {
        let id = call.get("id").and_then(Value::as_str)?;
        let mut shown = self.shown.lock().expect("shown lock poisoned");
        let told = shown.get_mut(id)?;
        told.extend(call.as_object()?.clone());
        (told.get("status").and_then(Value::as_str) == Some("failed")).then(|| {
            let mut failed = Value::Object(told.clone());
            failed["mcp"] = json!({"server": mcp::SERVER, "slug": mcp::SERVER, "tool": mcp::SHOW});
            failed
        })
    }

    /// Adds `mcp` to a tool call whose title is that of an MCP server's tool:
    /// the server's ID and name, and the tool's name.
    fn mark(&self, call: &mut Value) {
        let Some(title) = call.get("title").and_then(Value::as_str) else {
            return;
        };
        let found = self.servers.iter().find_map(|server| {
            let tool = title
                .strip_prefix(&server.before)?
                .strip_suffix(&server.after)?;
            (!tool.is_empty())
                .then(|| json!({"server": server.id, "slug": server.name, "tool": tool}))
        });
        if let Some(mcp) = found {
            call["mcp"] = mcp;
        }
    }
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

/// Builds a JSON object, leaving out the fields whose value is `None`.
fn object<const N: usize>(fields: [(&str, Option<Value>); N]) -> Value {
    Value::Object(
        fields
            .into_iter()
            .filter_map(|(name, value)| Some((name.to_owned(), value?)))
            .collect(),
    )
}

/// Converts a session update of the harness into the name and data of a turn
/// event. Returns `None` for updates that are not reported.
fn event(update: SessionUpdate, longest: Option<usize>) -> Option<(&'static str, Value)> {
    // Tool input and output can be megabytes, such as a command's output.
    // The events are for people to read; the harness keeps the full text for
    // the model.
    let cut = |json| cut(json, longest);
    match update {
        SessionUpdate::AgentMessageChunk(chunk) => Some(("message.delta", delta(chunk)?)),
        SessionUpdate::AgentThoughtChunk(chunk) => Some(("thought.delta", delta(chunk)?)),
        SessionUpdate::ToolCall(call) => Some((
            "tool.call",
            object([
                ("id", Some(json!(call.tool_call_id.to_string()))),
                ("title", Some(json!(call.title))),
                ("kind", Some(json!(name(&call.kind)))),
                ("status", Some(json!(name(&call.status)))),
                ("input", call.raw_input.map(cut)),
                (
                    "output",
                    call.raw_output
                        .or_else(|| failure(Some(call.status), Some(&call.content)))
                        .map(cut),
                ),
                ("meta", call.meta.map(Value::Object).map(cut)),
            ]),
        )),
        SessionUpdate::ToolCallUpdate(update) => {
            Some(("tool.update", tool_update(update, longest)))
        }
        // The harness may name its session. An update without a title is
        // about something else.
        SessionUpdate::SessionInfoUpdate(info) => {
            let title = info.title.take().filter(|title| !title.trim().is_empty())?;
            Some(("session.update", json!({"title": title})))
        }
        SessionUpdate::Plan(plan) => Some((
            "plan.update",
            json!({
                "entries": plan
                    .entries
                    .into_iter()
                    .map(|entry| json!({
                        "content": entry.content,
                        "priority": name(&entry.priority),
                        "status": name(&entry.status),
                    }))
                    .collect::<Vec<_>>(),
            }),
        )),
        _ => None,
    }
}

/// Returns the data of a tool call update, which also describes the tool call
/// of an approval request. Only the fields that the harness sets are included.
fn tool_update(update: ToolCallUpdate, longest: Option<usize>) -> Value {
    let cut = |json| cut(json, longest);
    object([
        ("id", Some(json!(update.tool_call_id.to_string()))),
        ("title", update.fields.title.map(Value::from)),
        (
            "kind",
            update.fields.kind.as_ref().map(name).map(Value::from),
        ),
        (
            "status",
            update.fields.status.as_ref().map(name).map(Value::from),
        ),
        ("input", update.fields.raw_input.map(cut)),
        (
            "output",
            update
                .fields
                .raw_output
                .or_else(|| failure(update.fields.status, update.fields.content.as_deref()))
                .map(cut),
        ),
        ("meta", update.meta.map(Value::Object).map(cut)),
    ])
}

/// Returns the text content of a failed tool call as its output: a harness
/// may say why a call failed only there.
fn failure(status: Option<ToolCallStatus>, content: Option<&[ToolCallContent]>) -> Option<Value> {
    if status != Some(ToolCallStatus::Failed) {
        return None;
    }
    let text: Vec<&str> = content?
        .iter()
        .filter_map(|piece| match piece {
            ToolCallContent::Content(piece) => match &piece.content {
                ContentBlock::Text(text) => Some(text.text.as_str()),
                _ => None,
            },
            _ => None,
        })
        .collect();
    (!text.is_empty()).then(|| json!(text.join("\n")))
}

/// An approval request that waits for an answer.
struct Asked {
    /// Numbered from 1 within the turn.
    id: String,
    request: RequestPermissionRequest,
    responder: Responder<RequestPermissionResponse, V1>,
}

impl Asked {
    /// Returns the outcome that selects option `id`, or `None` if the request
    /// does not offer it.
    fn option(&self, id: &str) -> Option<RequestPermissionOutcome> {
        let option = self
            .request
            .options
            .iter()
            .find(|option| option.option_id.to_string() == id)?;
        Some(RequestPermissionOutcome::Selected(
            SelectedPermissionOutcome::new(option.option_id.clone()),
        ))
    }
}

/// Returns the outcome that allows what the request asks, if it offers one.
fn allowing(request: &RequestPermissionRequest) -> Option<RequestPermissionOutcome> {
    let option = request.options.iter().find(|option| {
        matches!(
            option.kind,
            PermissionOptionKind::AllowOnce | PermissionOptionKind::AllowAlways
        )
    })?;
    Some(RequestPermissionOutcome::Selected(
        SelectedPermissionOutcome::new(option.option_id.clone()),
    ))
}

/// Returns the data of an approval.requested event.
fn requested(id: &str, request: &RequestPermissionRequest, longest: Option<usize>) -> Value {
    json!({
        "id": id,
        "tool_call": tool_update(request.tool_call.clone(), longest),
        "options": request
            .options
            .iter()
            .map(|option| json!({
                "id": option.option_id.to_string(),
                "kind": name(&option.kind),
                "name": option.name,
            }))
            .collect::<Vec<_>>(),
    })
}

/// Returns the data of an approval.resolved event. The outcome is "selected",
/// with the option that a person chose, or "cancelled" if the turn was
/// cancelled before anyone answered.
fn resolved(id: &str, outcome: &str, option_id: Option<&str>) -> Value {
    object([
        ("id", Some(json!(id))),
        ("outcome", Some(json!(outcome))),
        ("option_id", option_id.map(Value::from)),
    ])
}

/// Returns the data of a message or thought chunk. Only text is reported:
/// other content, such as images, returns `None`.
fn delta(chunk: ContentChunk) -> Option<Value> {
    match chunk.content {
        ContentBlock::Text(content) => Some(object([
            ("text", Some(json!(content.text))),
            (
                "message_id",
                chunk
                    .message_id
                    .map(|message_id| json!(message_id.to_string())),
            ),
        ])),
        _ => None,
    }
}

/// Returns the ACP name of a value, such as "in_progress".
fn name(value: &impl Serialize) -> String {
    match serde_json::to_value(value) {
        Ok(Value::String(name)) => name,
        _ => String::new(),
    }
}

/// Truncates the strings in `json` that are longer than `longest` bytes, and
/// appends to each how many bytes were cut. `None` means no limit.
fn cut(json: Value, longest: Option<usize>) -> Value {
    let Some(longest) = longest else {
        return json;
    };
    match json {
        Value::String(text) if text.len() > longest => {
            let mut end = longest;
            while !text.is_char_boundary(end) {
                end -= 1;
            }
            let cut = text.len() - end;
            Value::String(format!("{}... [{cut} more bytes cut]", &text[..end]))
        }
        Value::Array(values) => Value::Array(
            values
                .into_iter()
                .map(|value| self::cut(value, Some(longest)))
                .collect(),
        ),
        Value::Object(fields) => Value::Object(
            fields
                .into_iter()
                .map(|(name, value)| (name, self::cut(value, Some(longest))))
                .collect(),
        ),
        other => other,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn update(json: Value) -> SessionUpdate {
        serde_json::from_value(json).expect("parse session update")
    }

    #[test]
    fn long_strings_are_cut() {
        assert_eq!(
            cut(json!("0123456789"), Some(4)),
            json!("0123... [6 more bytes cut]")
        );
        assert_eq!(cut(json!("0123"), Some(4)), json!("0123"));
        assert_eq!(cut(json!("0123456789"), None), json!("0123456789"));
        // At a character boundary.
        assert_eq!(
            cut(json!("가나다"), Some(4)),
            json!("가... [6 more bytes cut]")
        );
        assert_eq!(
            cut(
                json!({"a": ["0123456789", 7], "b": {"c": "0123456789"}}),
                Some(4)
            ),
            json!({
                "a": ["0123... [6 more bytes cut]", 7],
                "b": {"c": "0123... [6 more bytes cut]"},
            })
        );
    }

    #[test]
    fn message_and_thought_chunks_are_events() {
        let said = update(json!({
            "sessionUpdate": "agent_message_chunk",
            "content": {"type": "text", "text": "Hello"},
            "messageId": "m1",
        }));
        assert_eq!(
            event(said, None),
            Some((
                "message.delta",
                json!({"text": "Hello", "message_id": "m1"})
            ))
        );
        let thought = update(json!({
            "sessionUpdate": "agent_thought_chunk",
            "content": {"type": "text", "text": "Hm"},
        }));
        assert_eq!(
            event(thought, None),
            Some(("thought.delta", json!({"text": "Hm"})))
        );
    }

    #[test]
    fn unreported_updates_are_dropped() {
        for dropped in [
            json!({
                "sessionUpdate": "agent_message_chunk",
                "content": {"type": "image", "data": "", "mimeType": "image/png"},
            }),
            json!({
                "sessionUpdate": "user_message_chunk",
                "content": {"type": "text", "text": "Hello"},
            }),
            json!({"sessionUpdate": "available_commands_update", "availableCommands": []}),
        ] {
            let made = event(update(dropped.clone()), None);
            assert!(made.is_none(), "event({dropped}) = {made:?}, want None");
        }
    }

    #[test]
    fn tool_calls_are_events_with_their_long_texts_cut() {
        let call = update(json!({
            "sessionUpdate": "tool_call",
            "toolCallId": "t1",
            "title": "cat notes.txt",
            "kind": "execute",
            "status": "in_progress",
            "rawInput": {"command": "cat notes.txt"},
            "_meta": {"terminal": "0123456789"},
        }));
        assert_eq!(
            event(call, Some(15)),
            Some((
                "tool.call",
                json!({
                    "id": "t1", "title": "cat notes.txt", "kind": "execute", "status": "in_progress",
                    "input": {"command": "cat notes.txt"},
                    "meta": {"terminal": "0123456789"},
                })
            ))
        );

        let output = "0123456789".repeat(10);
        let update = update(json!({
            "sessionUpdate": "tool_call_update",
            "toolCallId": "t1",
            "status": "completed",
            "rawOutput": {"output": output, "exit_code": 0},
        }));
        assert_eq!(
            event(update, Some(15)),
            Some((
                "tool.update",
                json!({
                    "id": "t1", "status": "completed",
                    "output": {"output": "012345678901234... [85 more bytes cut]", "exit_code": 0},
                })
            ))
        );
    }

    #[test]
    fn a_failed_tool_call_says_why_in_its_output() {
        let said =
            json!([{"type": "content", "content": {"type": "text", "text": "the server refused"}}]);
        let failed = update(json!({
            "sessionUpdate": "tool_call", "toolCallId": "t1", "title": "start", "kind": "other",
            "status": "failed", "content": said,
        }));
        assert_eq!(
            event(failed, None),
            Some((
                "tool.call",
                json!({
                    "id": "t1", "title": "start", "kind": "other", "status": "failed",
                    "output": "the server refused",
                })
            ))
        );
        let ended = update(json!({
            "sessionUpdate": "tool_call_update", "toolCallId": "t1", "status": "failed", "content": said,
        }));
        assert_eq!(
            event(ended, None),
            Some((
                "tool.update",
                json!({"id": "t1", "status": "failed", "output": "the server refused"})
            ))
        );
        // The content of a call that has not failed, and the content of one
        // with raw output, are not its output.
        for kept in [
            json!({"sessionUpdate": "tool_call_update", "toolCallId": "t1", "status": "in_progress", "content": said}),
            json!({
                "sessionUpdate": "tool_call_update", "toolCallId": "t1", "status": "failed", "content": said,
                "rawOutput": {"exit_code": 1},
            }),
        ] {
            let made = event(update(kept.clone()), None).unwrap().1;
            assert_eq!(made["output"], kept["rawOutput"], "{kept}");
        }
    }

    #[test]
    fn the_plan_is_an_event() {
        let plan = update(json!({
            "sessionUpdate": "plan",
            "entries": [
                {"content": "read the notes", "priority": "high", "status": "completed"},
                {"content": "answer", "priority": "medium", "status": "pending"},
            ],
        }));
        assert_eq!(
            event(plan, None),
            Some((
                "plan.update",
                json!({"entries": [
                    {"content": "read the notes", "priority": "high", "status": "completed"},
                    {"content": "answer", "priority": "medium", "status": "pending"},
                ]})
            ))
        );
    }

    #[test]
    fn approval_events_report_request_and_outcome() {
        let request: RequestPermissionRequest = serde_json::from_value(json!({
            "sessionId": "s1",
            "toolCall": {
                "toolCallId": "t1", "title": "rm -r build", "kind": "execute", "status": "pending",
                "rawInput": {"command": "rm -r build", "note": "x".repeat(200)},
            },
            "options": [
                {"optionId": "a", "name": "Yes, and do not ask again", "kind": "allow_always"},
                {"optionId": "b", "name": "No", "kind": "reject_once"},
                {"optionId": "c", "name": "Never", "kind": "reject_always"},
            ],
        }))
        .expect("parse permission request");
        let note = format!("{}... [100 more bytes cut]", "x".repeat(100));
        assert_eq!(
            requested("3", &request, Some(100)),
            json!({
                "id": "3",
                "tool_call": {
                    "id": "t1", "title": "rm -r build", "kind": "execute", "status": "pending",
                    "input": {"command": "rm -r build", "note": note},
                },
                "options": [
                    {"id": "a", "kind": "allow_always", "name": "Yes, and do not ask again"},
                    {"id": "b", "kind": "reject_once", "name": "No"},
                    {"id": "c", "kind": "reject_always", "name": "Never"},
                ],
            })
        );
        assert_eq!(
            resolved("3", "selected", Some("b")),
            json!({"id": "3", "outcome": "selected", "option_id": "b"})
        );
        assert_eq!(
            resolved("3", "cancelled", None),
            json!({"id": "3", "outcome": "cancelled"})
        );
    }

    #[test]
    fn calls_of_mcp_tools_name_their_server_and_tool() {
        let servers: Vec<Mcp> = serde_json::from_value(json!([
            {"id": "1", "name": "tracker", "transport": "http", "url": "http://proxy/mcp"},
            {"id": "2", "name": "tracker-two", "transport": "sse", "url": "http://proxy/sse"},
        ]))
        .expect("parse servers");
        // Returns the `mcp` that marks a call with the title.
        let marked = |form: &str, title: &str| {
            let mut call = json!({"id": "t1", "title": title});
            McpTitles::new(form, &servers).mark(&mut call);
            call.get("mcp").cloned()
        };
        let mcp = |server: &str, slug: &str, tool: &str| {
            Some(json!({"server": server, "slug": slug, "tool": tool}))
        };
        assert_eq!(
            marked("{server}: {tool}", "tracker: search_issues"),
            mcp("1", "tracker", "search_issues")
        );
        assert_eq!(
            marked("mcp.{server}.{tool}", "mcp.tracker-two.search"),
            mcp("2", "tracker-two", "search")
        );
        assert_eq!(
            marked("{server}_{tool}", "tracker_list_issues"),
            mcp("1", "tracker", "list_issues")
        );
        // A server whose name begins with another server's name.
        assert_eq!(
            marked("{server}_{tool}", "tracker-two_search"),
            mcp("2", "tracker-two", "search")
        );
        // Titles that name no tool of the turn's servers, and an image that
        // gives no format.
        for (form, title) in [
            ("{server}: {tool}", "cat notes.txt"),
            ("{server}: {tool}", "tracker: "),
            ("mcp.{server}.{tool}", "mcp.docs.search"),
            ("{server}", "tracker"),
            ("", "tracker: search"),
        ] {
            assert_eq!(marked(form, title), None, "form {form:?}, title {title:?}");
        }
    }

    #[test]
    fn failure_reports_reason_and_truncated_message() {
        assert_eq!(
            Failure::harness("the model is out of order").to_json(),
            json!({"reason": "harness_error", "message": "the model is out of order"})
        );
        let long = Failure::runner("가".repeat(5000));
        assert_eq!(long.message.chars().count(), 2000);
    }
}
