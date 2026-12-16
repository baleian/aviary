//! The runner of a session. It runs in the session's sandbox, takes turns
//! over HTTP one at a time, drives the harness over the Agent Client Protocol
//! (ACP), and records what the agent does as the numbered events of each turn.
//!
//!   PUT  /turns/{turn}                       starts a turn
//!   GET  /turns/{turn}/events                streams the turn's events
//!   POST /turns/{turn}/cancel                cancels the turn
//!   PUT  /turns/{turn}/approvals/{request}   answers an approval request
//!   PUT  /turns/{turn}/surfaces/{request}    answers the surface that a call waits on
//!   PUT  /files/{path}                       writes a file of a message
//!   …    /workspace…                         reads and changes the workspace
//!   GET  /exec                               runs a command over a WebSocket
//!   GET  /healthz                            answers once the runner serves
//!
//! A turn's prompt is the content blocks of its message, which the harness is
//! given as they are. The files that the message names are written into the
//! home before the turn, and its prompt links them.
//!
//! A request can be retried by a caller that does not know its outcome:
//! all are idempotent but those that move a workspace entry or write a file
//! on a condition, which are refused the second time. Requests from the
//! runner's own sandbox are refused, so that the agent cannot start or cancel
//! turns, or answer its own approval requests.
//!
//! A permission request from the harness becomes an approval request of the
//! turn, which waits until a person answers it or the turn is cancelled or
//! ends.
//!
//! A turn's started event tells the turn that the runner ran before it, in
//! `before`, so that the Supervisor learns what the harness remembers of the
//! session. A turn that had not ended when the next one came, as after the
//! sandbox went back to a snapshot taken while it ran, is told as left, with
//! the approval request that it waited for then.
//!
//! The harness is started for the first turn and kept for later turns. A turn
//! gets a new harness if the last one exited or failed, or if the turn has a
//! different environment, instructions or set of MCP servers, or draws
//! surfaces where the last did not or the other way. The runner
//! stores the harness session ID in the home, which outlives the sandbox's
//! processes, so a new harness, or a new runner in a sandbox that kept only
//! its files, resumes the same session.
//!
//! A harness that draws surfaces also gets the runner's own MCP server,
//! `aviary`, which it starts as `aviary-runner mcp`: the server's tool `show`
//! draws surfaces in the conversation, and the runner checks what each call
//! draws and reports it as events of the turn (see crate::surfaces). A call
//! may wait on one of the surfaces until a person answers there: the wait is
//! a request of the turn, numbered with its approval requests, and the answer
//! is the call's result. A message that reports a button's action on a
//! surface of an earlier turn tells the agent of it after the message's text.
//!
//! While a turn runs, `resources.update` events report how much of the
//! sandbox's CPU and memory is in use, as often as the turn's start says.
//!
//! A harness reaches its MCP servers by itself: those over HTTP at their
//! URLs, with each server's headers, and those over stdio by starting their
//! commands. A server whose transport the harness does not support is left
//! out, and every turn of that harness names it in an `mcp.unsupported`
//! event. Calls of a server's tools name the server and the tool in `mcp`, if
//! the image says how the harness titles them.

use std::convert::Infallible;
use std::env;
use std::error::Error;
use std::fs;
use std::path::PathBuf;
use std::sync::Arc;

use axum::extract::connect_info::Connected;
use axum::extract::{ConnectInfo, DefaultBodyLimit, Path as Named, Request, State};
use axum::http::{HeaderMap, StatusCode, header};
use axum::middleware;
use axum::response::sse::{self, KeepAlive, Sse};
use axum::response::{IntoResponse, Response};
use axum::routing::{get, post, put};
use axum::serve::IncomingStream;
use axum::{Json, Router};
use futures::Stream;
use serde::Deserialize;
use tokio::net::TcpListener;
use tokio::signal::unix::{SignalKind, signal};

use crate::turn::{Answered, Next, Runner, Start, Told};

mod a2ui;
mod confine;
mod event;
mod exec;
mod files;
mod harness;
mod mcp;
mod proxy;
mod resources;
mod show;
mod surfaces;
mod turn;
mod workspace;

const ADDRESS: &str = "AVIARY_RUNNER_ADDRESS";

/// The listen address if `AVIARY_RUNNER_ADDRESS` is not set.
const LISTENS: &str = "0.0.0.0:8700";

fn main() -> Result<(), Box<dyn Error>> {
    // Not the current-thread runtime: on it, waiting for the harness process
    // busy-polls and keeps a CPU busy for as long as the harness runs.
    let runtime = tokio::runtime::Builder::new_multi_thread()
        .worker_threads(1)
        .enable_all()
        .build()?;
    // The harness starts the runner's MCP server with the path of the
    // runner's socket and of the skill that teaches to draw.
    let mut arguments = env::args_os().skip(1);
    if arguments.next().is_some_and(|command| command == "mcp") {
        let usage = "usage: aviary-runner mcp <socket> <skill>";
        let socket = arguments.next().ok_or(usage)?;
        let skill = arguments.next().ok_or(usage)?;
        return runtime.block_on(show::serve(socket.into(), skill.into()));
    }
    runtime.block_on(serve())
}

/// Serves the HTTP API and runs turns until the process is killed.
async fn serve() -> Result<(), Box<dyn Error>> {
    // The harness works in the home's workspace, which a new session does
    // not have yet.
    let workspace = PathBuf::from(env::var("HOME")?).join("workspace");
    fs::create_dir_all(&workspace)?;
    env::set_current_dir(&workspace)?;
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
    let (runner, orders) = Runner::new();
    // The runner's MCP server passes calls of show to the runner.
    surfaces::listen(runner.clone()).await?;
    let mut routes = Router::new()
        // No limit here: the Supervisor limits a message before it passes
        // the message on, and the same text is longer as JSON.
        .route(
            "/turns/{turn}",
            put(start).layer(DefaultBodyLimit::disable()),
        )
        .route("/turns/{turn}/events", get(events))
        .route("/turns/{turn}/cancel", post(cancel))
        .route("/turns/{turn}/approvals/{request}", put(answer))
        .route("/turns/{turn}/surfaces/{request}", put(answer_surface))
        // No limit here: the Supervisor limits a file before it passes the
        // file on.
        .route(
            "/files/{*path}",
            put(files::receive).layer(DefaultBodyLimit::disable()),
        )
        .route("/workspace", get(workspace::list).delete(workspace::delete))
        // No limit here: whoever passes a file on limits its size.
        .route(
            "/workspace/content",
            get(workspace::read)
                .put(workspace::write)
                .layer(DefaultBodyLimit::disable()),
        )
        .route("/workspace/directory", put(workspace::make))
        .route("/workspace/move", post(workspace::rename))
        .route("/workspace/search", get(workspace::search))
        .route("/workspace/archive", get(workspace::archive))
        .route("/exec", get(exec::exec))
        .route("/healthz", get(healthy))
        .with_state(runner.clone());
    // On a loopback address, as in the tests, every caller is local.
    if !listens.ip().is_loopback() {
        routes = routes.layer(middleware::from_fn(from_elsewhere));
    }
    let served = routes.into_make_service_with_connect_info::<Ours>();
    tokio::spawn(async move { axum::serve(listener, served).await });
    harness::run_turns(&runner, orders).await;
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

/// Starts the turn, or does nothing if it is the current turn already. A
/// turn that comes while another still runs is refused with 409.
async fn start(
    State(runner): State<Arc<Runner>>,
    Named(id): Named<String>,
    Json(start): Json<Start>,
) -> StatusCode {
    if runner.start(id, start) {
        StatusCode::NO_CONTENT
    } else {
        StatusCode::CONFLICT
    }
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
    let changed = runner.follow(&id).ok_or(StatusCode::NOT_FOUND)?;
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
    told(&runner, &id, Told::Stop)
}

/// The request body that answers an approval request.
#[derive(Deserialize)]
struct Answer {
    option_id: String,
}

async fn answer(
    State(runner): State<Arc<Runner>>,
    Named((id, request)): Named<(String, String)>,
    Json(answer): Json<Answer>,
) -> StatusCode {
    let option_id = answer.option_id;
    told(&runner, &id, Told::Answer { request, option_id })
}

/// Gives the answer to the call of show that waits on the request, or returns
/// 404 if the turn is not the current turn.
async fn answer_surface(
    State(runner): State<Arc<Runner>>,
    Named((id, request)): Named<(String, String)>,
    Json(answer): Json<Answered>,
) -> StatusCode {
    if runner.answer_surface(&id, &request, answer) {
        StatusCode::NO_CONTENT
    } else {
        StatusCode::NOT_FOUND
    }
}

/// Sends `told` to turn `id`, or returns 404 if it is not the current turn.
fn told(runner: &Runner, id: &str, told: Told) -> StatusCode {
    if runner.tell(id, told) {
        StatusCode::NO_CONTENT
    } else {
        StatusCode::NOT_FOUND
    }
}
