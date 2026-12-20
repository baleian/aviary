//! Each session has one Runner. The Supervisor reserves a turn over
//! `/control` and activates it after committing the execution ID. The Runner
//! drives the harness over the Agent Client Protocol (ACP) and keeps the
//! current execution's numbered events for replay until the next activation.
//!
//! Requests from the sandbox itself cannot control the Runner. Retrying a
//! control command requires its original identity. A new `/exec` connection
//! starts another command.
//!
//! The harness session ID survives in the home directory. A new harness can
//! resume the conversation even when only the files survived. The `started`
//! event reports the previous turn and, if interrupted, its oldest open
//! request so the Supervisor can reconcile the harness with saved history.

use std::convert::Infallible;
use std::env;
use std::error::Error;
use std::fs;
use std::path::PathBuf;
use std::sync::Arc;

use axum::body::Bytes;
use axum::extract::connect_info::Connected;
use axum::extract::{ConnectInfo, DefaultBodyLimit, Request, State};
use axum::http::StatusCode;
use axum::middleware;
use axum::response::sse::{self, KeepAlive, Sse};
use axum::response::{IntoResponse, Response};
use axum::routing::{get, post, put};
use axum::serve::IncomingStream;
use axum::{Json, Router};
use futures::Stream;
use tokio::net::TcpListener;
use tokio::signal::unix::{SignalKind, signal};

use crate::control::{Command, Rejection};
use crate::turn::{Events, Outcome, Runner};

mod a2ui;
mod confine;
mod control;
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
        .route("/control", post(control).layer(DefaultBodyLimit::disable()))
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

async fn control(State(runner): State<Arc<Runner>>, body: Bytes) -> Result<Response, Rejection> {
    Ok(match runner.control(Command::parse(&body)?)? {
        Outcome::Status(status) => Json(status).into_response(),
        Outcome::Accepted => StatusCode::NO_CONTENT.into_response(),
        Outcome::Events(events) => stream(events).into_response(),
    })
}

impl IntoResponse for Rejection {
    fn into_response(self) -> Response {
        (self.status(), Json(self)).into_response()
    }
}

fn stream(events: Events) -> Sse<impl Stream<Item = Result<sse::Event, Infallible>>> {
    let stream = futures::stream::unfold(events, |mut events| async move {
        let (seq, event) = events.next().await?;
        let sent = sse::Event::default()
            .id(seq.to_string())
            .event(event.name)
            .data(event.data);
        Some((Ok(sent), events))
    });
    Sse::new(stream).keep_alive(KeepAlive::default())
}
