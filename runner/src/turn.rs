//! The turn that the runner runs, or ran last, and the log of its events.

use std::collections::BTreeMap;
use std::collections::btree_map::Entry;
use std::env;
use std::fmt::Write;
use std::fs;
use std::path::PathBuf;
use std::sync::{Arc, Mutex};
use std::task::{Context, Poll};
use std::time::Duration;

use agent_client_protocol::v1::schema::{
    ContentBlock, PermissionOptionId, RequestPermissionOutcome, RequestPermissionResponse,
    SelectedPermissionOutcome,
};
use agent_client_protocol::{Error as AcpError, Responder, V1};
use futures::channel::mpsc;
use futures::task::AtomicWaker;
use serde::{Deserialize, Serialize};
use serde_json::{Map, Value, json};
use sha2::{Digest, Sha256};
use time::OffsetDateTime;
use time::format_description::well_known::Rfc3339;
use tokio::sync::{oneshot, watch};
use uuid::NonNilUuid;

use crate::control::{Execution, Input, Rejection, SessionWriter};
use crate::event;
use crate::mcp;
use crate::resources;
use crate::show::Reply;
use crate::surfaces::{self, Acted, Show};

mod activity;
pub use activity::OUTPUT_LIMIT;
mod cut;
mod execution;
mod generation;
mod log;
pub use execution::Outcome;
use execution::{Blocked, Reservation};
use log::Log;

/// How much of what the harness said may wait for the Supervisor to save it.
/// Past that the runner reads nothing more from the harness, which then waits.
const UNSAVED: usize = 8 << 20;

// The events that start and end a turn.
pub const STARTED: &str = "started";
pub const FINISHED: &str = "finished";
pub const FAILED: &str = "failed";

// The events of an approval request.
pub const REQUESTED: &str = "approval.requested";
pub const RESOLVED: &str = "approval.resolved";

// The events of a piece of what the agent says or thinks.
pub const SAID: &str = "message.delta";
pub const THOUGHT: &str = "thought.delta";

/// An A2UI message that draws on a surface, from a call of show.
pub const SURFACE_UPDATE: &str = "surface.update";
/// A call of show waits on a surface for a person's answer, a request that
/// is numbered with the turn's approval requests.
pub const SURFACE_WAITING: &str = "surface.waiting";
pub const SURFACE_ANSWERED: &str = "surface.answered";
/// A call that waited on a surface ended without an answer: the turn was
/// stopped or ended, or the harness cancelled the call.
pub const SURFACE_CANCELLED: &str = "surface.cancelled";

/// What the agent's plan says, all of it again with each change.
pub const PLAN: &str = "plan.update";
/// A subagent of the turn got work, of which its own events tell.
const SUBAGENT: &str = "subagent.started";

/// The input reserved by prepare. Unknown fields still count for retries.
#[derive(Deserialize)]
pub struct Start {
    /// The user's message: what the harness is given, in order.
    pub prompt: Vec<ContentBlock>,
    /// The Supervisor is ready to consume the session stream.
    #[serde(default)]
    pub session_events: bool,
    #[serde(default)]
    pub(crate) output_limit: generation::Limit,
    /// The agent's instructions, written to the instructions file before
    /// every turn.
    #[serde(default)]
    pub instructions: String,
    /// Variables added to the runner's environment for the harness, such as
    /// the agent's model. A harness keeps those that it started with, so a
    /// turn that has others gets a new harness.
    #[serde(default)]
    pub environment: BTreeMap<String, String>,
    /// The MCP servers that the harness can use. A harness keeps those that
    /// it started with too.
    #[serde(default)]
    pub mcp_servers: Vec<mcp::Server>,
    /// How long text that the agent says or thinks is gathered before it is
    /// reported as one event, in milliseconds: a harness sends it a piece
    /// at a time, as its model does. With 0, each piece is an event.
    #[serde(default)]
    pub batch_milliseconds: u64,
    /// How often a sample is taken while the turn runs, in milliseconds: it
    /// reports how much of the sandbox's CPU and memory is in use, and counts
    /// how long the turn goes without progress. With 0, there are none.
    #[serde(default)]
    pub sample_milliseconds: u64,
    /// Whether the agent draws surfaces in the turn: the harness gets the
    /// runner's MCP server and the skill that teaches to draw. A harness
    /// keeps what it started with too.
    #[serde(default)]
    pub surfaces: bool,
    /// What a person did on a surface of an earlier turn, if the message
    /// reports that: a button's action, which the agent is told after the
    /// message's text.
    #[serde(default)]
    pub action: Option<Acted>,
}

/// A started turn, on its way to the harness loop.
pub struct Order {
    pub start: Start,
    pub told: mpsc::UnboundedReceiver<Told>,
    /// The turn that the runner ran before, which the turn's started event
    /// tells.
    pub before: Option<Before>,
}

/// The turn that the runner ran before the current one, which the current
/// turn's started event tells, so that the Supervisor learns what the
/// harness remembers of the session. The runner keeps it in memory and in
/// the home, beside the harness session, so that a sandbox that goes back to
/// a snapshot, or comes back with only its files, has it as the harness has
/// its conversation.
#[derive(Clone, Serialize, Deserialize)]
pub struct Before {
    pub turn: String,
    /// The harness remembers only part of this turn, as when the sandbox
    /// came back with just the files of a turn that was still running.
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub left: bool,
    /// The oldest unanswered approval or surface request then, if any.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub waiting: Option<String>,
}

/// Why the runner ends the harness of a turn that has not ended.
#[derive(Clone, Copy)]
pub enum Cut {
    OutputLimit,
    /// It was told to stop, and did not in time.
    Unstopped,
}

/// A message from an HTTP handler to the running turn.
pub enum Told {
    End(Cut),
    Stop,
    Approval { request: String, option_id: String },
    Surface { request: String, answer: Answered },
}

#[derive(Clone)]
pub struct Event {
    pub name: &'static str,
    /// Readers share the serialized JSON with the replay log.
    pub data: Arc<str>,
}

impl Event {
    fn size(&self) -> usize {
        self.name.len() + self.data.len()
    }

    /// Returns the digest of a history through this event, its number `seq`,
    /// from the digest before it. The Supervisor computes the same.
    fn extend(&self, digest: &[u8; 32], seq: usize) -> [u8; 32] {
        Sha256::new()
            .chain_update(digest)
            .chain_update((seq as u64).to_be_bytes())
            .chain_update((self.name.len() as u64).to_be_bytes())
            .chain_update(self.name)
            .chain_update(self.data.as_bytes())
            .finalize()
            .into()
    }
}

/// The state shared by the HTTP handlers and the harness loop.
pub struct Runner {
    session: Mutex<Session>,
    /// Notifies event readers that the turn has changed.
    changed: watch::Sender<()>,
    /// Sends started turns to the harness loop.
    orders: mpsc::UnboundedSender<Order>,
    /// Who reads the harness, while there is no room for more.
    reader: AtomicWaker,
}

#[derive(Default)]
struct Session {
    current: Option<Turn>,
    activity: Option<activity::Activity>,
    // A reservation leaves the previous execution available for replay.
    pending: Option<Reservation>,
    blocked: Option<Blocked>,
}

struct Turn {
    id: String,
    execution: Execution,
    fingerprint: [u8; 32],
    log: Log,
    /// The digest of the events that the log has dropped.
    digest: [u8; 32],
    items: cut::Items,
    generated: generation::Meter,
    limit: generation::Limit,
    exhausted: bool,
    scratch: String,
    phase: Phase,
    /// Sends cancellations and answers to the harness loop in order.
    tell: mpsc::UnboundedSender<Told>,
    /// Where a restored turn was interrupted, before cleanup closes its requests.
    left: Option<Before>,
    /// How long text is gathered before it is reported, if at all.
    batch: Duration,
    /// The text that is gathered, until it is reported.
    gathered: Option<Gathered>,
    /// How many texts the turn has gathered.
    texts: u64,
    /// Whether the agent draws surfaces in the turn.
    draws: bool,
    session_events: bool,
    shown: mcp::ShowCalls,
    /// How many requests for a person the turn has made: its approval
    /// requests and the calls of show that wait on a surface.
    requests: u64,
    approvals: BTreeMap<u64, Approval>,
    /// The call of show that waits for a person to answer, if any.
    waiting: Option<Waiting>,
    /// How long the harness has told of no work, though it could have.
    stalled: Duration,
}

#[derive(PartialEq)]
enum Phase {
    Starting,
    Running,
    Stopping,
    Ended,
}

#[derive(Clone, Copy, PartialEq)]
pub enum Origin {
    Prompt,
    Parent,
    Child,
    Untracked,
}

pub enum ReplyTo {
    V1(Responder<RequestPermissionResponse, V1>),
    V2(
        agent_client_protocol::v2::Responder<
            agent_client_protocol::v2::schema::RequestPermissionResponse,
        >,
    ),
}

impl ReplyTo {
    fn respond(self, reply: RequestPermissionResponse) -> Result<(), AcpError> {
        use agent_client_protocol::v2::schema as v2;
        match self {
            Self::V1(to) => to.respond(reply),
            Self::V2(to) => {
                let outcome = match reply.outcome {
                    RequestPermissionOutcome::Selected(choice) => {
                        v2::RequestPermissionOutcome::Selected(v2::SelectedPermissionOutcome::new(
                            choice.option_id.0,
                        ))
                    }
                    _ => v2::RequestPermissionOutcome::Cancelled(
                        v2::CancelledPermissionOutcome::new(),
                    ),
                };
                to.respond(v2::RequestPermissionResponse::new(outcome))
            }
        }
    }
}

struct Approval {
    options: Vec<PermissionOptionId>,
    responder: ReplyTo,
}

impl Approval {
    fn withdrawn(&self) -> bool {
        matches!(&self.responder, ReplyTo::V2(to) if to.cancellation().is_cancelled())
    }

    fn cancel(self) -> Result<(), AcpError> {
        self.responder.respond(RequestPermissionResponse::new(
            RequestPermissionOutcome::Cancelled,
        ))
    }
}

/// A call of show that waits for a person to answer on a surface.
struct Waiting {
    request: u64,
    surface: String,
    cancel_bytes: u64,
    answer: oneshot::Sender<Reply>,
}

/// What a call of show does once it has drawn.
pub enum Shown {
    /// Returns.
    Now,
    /// Waits for the answer to request `request` of turn `turn`, or for the
    /// reason that it has none.
    Waiting {
        turn: String,
        request: u64,
        answered: oneshot::Receiver<Reply>,
    },
}

/// The request body that answers the surface on which a call of show waits:
/// what the person said, with a button or in words, and the surface's data
/// if the person changed it.
#[derive(Deserialize)]
pub struct Answered {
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

/// Text that the agent said or thought, from pieces that the harness sent
/// one after another.
struct Gathered {
    name: &'static str,
    text: String,
    /// The message that the pieces are of, if the harness tells.
    message: Option<Value>,
    /// Its number among the texts that the turn gathered.
    nth: u64,
}

impl Session {
    /// Whether there is room for more of what the harness says. A turn that
    /// has ended says no more, so it takes none.
    fn has_room(&self) -> bool {
        let turn = self.current.as_ref().filter(|t| t.phase != Phase::Ended);
        let unsaved = turn.map_or(0, |turn| turn.log.room())
            + self.activity.as_ref().map_or(0, |a| a.unsaved());
        unsaved < UNSAVED
    }

    fn progressed(&mut self) {
        if let Some(turn) = &mut self.current {
            turn.stalled = Duration::ZERO;
        }
    }
}

impl cut::Ahead for Turn {
    fn next(&self) -> usize {
        self.log.through() + 1
    }

    fn append(&mut self, name: &'static str, data: &Value) -> bool {
        self.push(name, data)
    }
}

impl Turn {
    // Keep one cancellation per open request and a final failure in
    // reserve. Closing a request releases its reservation before writing.
    fn stage(&mut self, name: &'static str, data: &Value) -> bool {
        if self.exhausted {
            return false;
        }
        self.encode(data);
        let pending = self.approvals.len() + usize::from(self.waiting.is_some());
        let reserved = 128 * self.approvals.len() as u64
            + self.waiting.as_ref().map_or(0, |call| call.cancel_bytes);
        let running = self.phase != Phase::Ended;
        let tail = if running {
            generation::FAILURE_BYTES
        } else {
            0
        };
        let bytes = (name.len() + self.scratch.len()) as u64;
        if self.scratch.len() > cut::EVENT
            || self.log.through() + 1 + pending + usize::from(running) > self.limit.events
            || self.generated.bytes + bytes + reserved + tail > self.limit.bytes
        {
            self.exhaust();
            return false;
        }
        true
    }

    fn exhaust(&mut self) {
        if self.exhausted {
            return;
        }
        self.exhausted = true;
        self.scratch = String::new();
        if self.phase != Phase::Ended {
            self.phase = Phase::Stopping;
            let _ = self.tell.unbounded_send(Told::End(Cut::OutputLimit));
        }
    }

    fn push(&mut self, name: &'static str, data: &Value) -> bool {
        if !self.stage(name, data) {
            return false;
        }
        self.publish(name);
        true
    }

    /// Appends an event of what the agent says and does, after what is long
    /// in it.
    fn record(&mut self, name: &'static str, data: Value) -> bool {
        self.record_with(name, data, Vec::new())
    }

    /// Appends an event like record. It also names what was sent before.
    fn record_with(&mut self, name: &'static str, mut data: Value, sent: Vec<cut::Ref>) -> bool {
        if let Some((text, message)) = piece(name, &data) {
            return self.say(name, text, message);
        }
        let mut items = std::mem::take(&mut self.items);
        let bodies = cut::cut(name, &mut data, &mut items, self);
        self.items = items;
        let Some(mut bodies) = bodies else {
            self.exhaust();
            return false;
        };
        bodies.extend(sent);
        if !bodies.is_empty() {
            data["bodies"] = json!(bodies);
        }
        self.push(name, &data)
    }

    /// Appends what the agent says or thinks, in as many events as it takes.
    fn say(&mut self, name: &'static str, text: &str, message: Option<&Value>) -> bool {
        if message.is_some_and(cut::too_long) {
            self.exhaust();
        }
        cut::said(text, message).all(|data| self.push(name, &data))
    }

    fn settle(&mut self, name: &'static str, data: &Value) {
        self.encode(data);
        self.publish(name);
    }

    fn encode(&mut self, data: &Value) {
        self.scratch.clear();
        write!(self.scratch, "{data}").expect("write JSON to a string");
    }

    fn publish(&mut self, name: &'static str) {
        // Keep the serializer's spare capacity once per turn. A large event
        // can grow the buffer, but must not pin it for the rest of the turn.
        const MAX_REUSE: usize = 64 * 1024;
        self.generated.add(name.len() + self.scratch.len());
        debug_assert!(
            self.generated.bytes <= self.limit.bytes && self.log.through() < self.limit.events
        );
        self.log.push(Event {
            name,
            data: Arc::from(self.scratch.as_str()),
        });
        if self.scratch.capacity() > MAX_REUSE || self.phase == Phase::Ended {
            self.scratch = String::new();
        }
    }

    fn confirm(&mut self, through: usize) -> Result<(), Rejection> {
        let digest = &mut self.digest;
        self.log.confirm(through, |seq, event| {
            *digest = event.extend(digest, seq);
        })
    }

    fn tell(&mut self, told: Told) {
        match self.phase {
            Phase::Stopping | Phase::Ended => return,
            Phase::Starting | Phase::Running => {}
        }
        match &told {
            Told::End(_) | Told::Stop => self.phase = Phase::Stopping,
            Told::Approval { request, .. } => {
                if !request_number(request).is_some_and(|id| self.approvals.contains_key(&id)) {
                    return;
                }
            }
            Told::Surface { request, .. } => {
                if self
                    .waiting
                    .as_ref()
                    .is_none_or(|call| Some(call.request) != request_number(request))
                {
                    return;
                }
            }
        }
        let _ = self.tell.unbounded_send(told);
    }

    /// Appends the text that is gathered, if any, as one event. Returns
    /// whether there was any.
    fn report(&mut self) -> bool {
        let Some(gathered) = self.gathered.take() else {
            return false;
        };
        self.say(gathered.name, &gathered.text, gathered.message.as_ref());
        true
    }

    fn before(&self) -> Before {
        if let Some(left) = &self.left {
            return left.clone();
        }
        let approval = self.approvals.keys().next().copied();
        let surface = self.waiting.as_ref().map(|call| call.request);
        Before {
            turn: self.id.clone(),
            left: self.phase != Phase::Ended,
            waiting: approval
                .into_iter()
                .chain(surface)
                .min()
                .map(|id| id.to_string()),
        }
    }

    fn cancel_approval(&mut self, id: u64) {
        self.settle(RESOLVED, &event::resolved(&id.to_string(), None));
    }

    fn cancel_surface(&mut self, why: &str) {
        if let Some(waited) = self.waiting.take() {
            self.settle(
                SURFACE_CANCELLED,
                &json!({"id": waited.surface, "request": waited.request.to_string()}),
            );
            let _ = waited.answer.send(Reply::Error(why.to_owned()));
        }
    }

    /// Close every published request even if the harness can no longer take replies.
    fn cancel_pending(&mut self, why: &str) -> Result<(), AcpError> {
        self.cancel_surface(why);
        let mut result = Ok(());
        for (id, approval) in std::mem::take(&mut self.approvals) {
            let sent = approval.cancel();
            self.cancel_approval(id);
            result = result.and(sent);
        }
        result
    }
}

impl Runner {
    /// Returns the state, and the started turns for the harness loop.
    pub fn new() -> (Arc<Self>, mpsc::UnboundedReceiver<Order>) {
        let (orders, ordered) = mpsc::unbounded();
        let runner = Self {
            session: Mutex::new(Session::default()),
            changed: watch::Sender::new(()),
            orders,
            reader: AtomicWaker::new(),
        };
        (Arc::new(runner), ordered)
    }

    fn begin<'a>(
        self: &Arc<Self>,
        session: &'a mut Session,
        execution: Execution,
        input: Input,
    ) -> &'a Turn {
        let id = execution.owner.turn_id.to_string();
        let before = match session.current.take() {
            Some(turn) => Some(turn.before()),
            None => kept(),
        };
        let Input {
            mut start,
            fingerprint,
        } = input;
        start.session_events &=
            crate::harness::uses_v2() || env::var("AVIARY_ACP_SUBAGENTS").as_deref() == Ok("1");
        keep(&Before {
            turn: id.clone(),
            left: true,
            waiting: None,
        });
        if start.sample_milliseconds > 0 {
            let every = Duration::from_millis(start.sample_milliseconds);
            tokio::spawn(resources::sample(Arc::clone(self), id.clone(), every));
        }
        let (tell, told) = mpsc::unbounded();
        let turn = session.current.insert(Turn {
            id,
            execution,
            fingerprint,
            log: Log::default(),
            digest: [0; 32],
            items: cut::Items::new(),
            generated: generation::Meter::new(),
            limit: start.output_limit,
            exhausted: false,
            scratch: String::new(),
            phase: Phase::Starting,
            tell,
            left: None,
            batch: Duration::from_millis(start.batch_milliseconds),
            gathered: None,
            texts: 0,
            draws: start.surfaces,
            session_events: start.session_events,
            shown: mcp::ShowCalls::default(),
            requests: 0,
            approvals: BTreeMap::new(),
            waiting: None,
            stalled: Duration::ZERO,
        });
        let _ = self.orders.unbounded_send(Order {
            start,
            told,
            before,
        });
        self.changed.send_replace(());
        turn
    }

    /// The harness told of what the agent, or something that it started, does.
    pub fn progressed(&self) {
        self.session
            .lock()
            .expect("session lock poisoned")
            .progressed();
    }

    /// Appends what the harness tells of a tool call to the running turn, with
    /// when it told that the call began and that it ended. ACP has no times.
    pub fn tool(&self, titles: &mcp::Titles, name: &'static str, mut call: Value) {
        if name == "tool.call" {
            call["started_at"] = now();
        }
        if matches!(call["status"].as_str(), Some("completed" | "failed")) {
            call["ended_at"] = now();
        }
        let mut session = self.session.lock().expect("session lock poisoned");
        let Some(turn) = session
            .current
            .as_mut()
            .filter(|turn| turn.phase != Phase::Ended && !turn.exhausted)
        else {
            return;
        };
        if let Some((name, data)) = turn.shown.report(titles, name, call) {
            turn.report();
            turn.record(name, data);
            self.changed.send_replace(());
        } else if !turn.shown.fits(turn.limit.events, turn.limit.bytes) {
            // Unfinished show calls are held outside the replay log.
            turn.report();
            if !turn.exhausted {
                turn.exhaust();
            }
        }
    }

    /// Appends an event to the running turn, if there is one. Where the turn
    /// has a batch, a piece of text that the agent says or thinks is gathered
    /// with those that follow it, and they are one event once the batch has
    /// passed since the first of them, or once anything else happens.
    pub fn emit(self: &Arc<Self>, name: &'static str, mut data: Value) {
        let mut session = self.session.lock().expect("session lock poisoned");
        let Session {
            current, activity, ..
        } = &mut *session;
        if let Some(turn) = current.as_mut().filter(|turn| turn.phase != Phase::Ended) {
            if turn.exhausted && !matches!(name, FINISHED | FAILED) {
                return;
            }
            if turn.session_events
                && matches!(name, STARTED | FINISHED | FAILED)
                && let Some(activity) = activity
            {
                data["session_stream"] = activity.position();
            }
            if let Some((text, message)) = piece(name, &data).filter(|_| !turn.batch.is_zero()) {
                if let Some(gathered) = turn.gathered.as_mut().filter(|gathered| {
                    gathered.name == name
                        && gathered.message.as_ref() == message
                        && gathered.text.len() + text.len() <= cut::SAID
                }) {
                    gathered.text.push_str(text);
                    return;
                }
                let reported = turn.report();
                turn.texts += 1;
                turn.gathered = Some(Gathered {
                    name,
                    text: text.to_owned(),
                    message: message.cloned(),
                    nth: turn.texts,
                });
                let (runner, id, nth, batch) =
                    (Arc::clone(self), turn.id.clone(), turn.texts, turn.batch);
                tokio::spawn(async move {
                    tokio::time::sleep(batch).await;
                    runner.report(&id, nth);
                });
                if reported {
                    self.changed.send_replace(());
                }
                return;
            }
            turn.report();
            match name {
                STARTED if turn.phase == Phase::Starting => turn.phase = Phase::Running,
                FINISHED | FAILED => {
                    let _ = turn.cancel_pending("The turn has ended.");
                    surfaces::end(&turn.id);
                    turn.shown = mcp::ShowCalls::default();
                    turn.phase = Phase::Ended;
                    keep(&turn.before());
                    self.reader.wake();
                }
                _ => {}
            }
            if matches!(name, SAID | THOUGHT | PLAN) {
                turn.record(name, data);
            } else if !turn.push(name, &data) && turn.phase == Phase::Ended {
                let mut failure = crate::harness::Failure::limit().to_json();
                if let Some(position) = data.get_mut("session_stream") {
                    failure["session_stream"] = position.take();
                }
                turn.settle(FAILED, &failure);
            }
        }
        drop(session);
        self.changed.send_replace(());
    }

    /// Counts the time since the last sample as time without progress, unless
    /// a person is asked or the harness is not read. Whoever samples tells how
    /// often it does, so that the time that the sandbox slept is left out.
    ///
    /// Sampling must not exhaust a turn while its clock waits for a person.
    /// Check the turn and publish under one lock so a late sample cannot
    /// spend the next turn's allowance.
    pub fn sample(&self, id: &str, since: Duration, resources: Option<Value>) -> bool {
        let mut session = self.session.lock().expect("session lock poisoned");
        let read = session.has_room();
        let Session {
            current, activity, ..
        } = &mut *session;
        let Some(turn) = current.as_mut().filter(|turn| {
            turn.id == id
                && matches!(turn.phase, Phase::Starting | Phase::Running)
                && !turn.exhausted
        }) else {
            return false;
        };
        let asks = !turn.approvals.is_empty() || turn.waiting.is_some();
        turn.stalled = match asks || activity.as_ref().is_some_and(|a| a.asks()) || !read {
            true => Duration::ZERO,
            false => turn.stalled + since,
        };
        if let Some(data) = resources
            && !asks
        {
            turn.report();
            turn.push(resources::UPDATE, &data);
            self.changed.send_replace(());
        }
        true
    }

    /// Publish the request and retain its responder under the same lock.
    pub fn request_approval(
        &self,
        request: event::Permission,
        responder: ReplyTo,
        titles: &mcp::Titles,
        origin: Origin,
    ) -> Result<bool, AcpError> {
        let mut session = self.session.lock().expect("session lock poisoned");
        session.progressed();
        let mut data = event::requested("", &request);
        titles.mark(&mut data["tool_call"]);
        let options = request
            .options
            .into_iter()
            .map(|option| option.option_id)
            .collect();
        let approval = Approval { options, responder };
        if origin != Origin::Prompt {
            let Some(activity) = session
                .activity
                .as_mut()
                .filter(|a| a.accepts_requests(&request.session_id, origin))
            else {
                return approval.cancel().map(|_| true);
            };
            return Ok(activity.request(request.session_id, data, approval));
        }
        let Some(turn) = session
            .current
            .as_mut()
            .filter(|turn| turn.phase == Phase::Running)
        else {
            return approval.cancel().map(|_| true);
        };
        turn.requests += 1;
        let id = turn.requests;
        data["id"] = json!(id.to_string());
        turn.report();
        turn.approvals.insert(id, approval);
        if !turn.record(REQUESTED, data) {
            let approval = turn.approvals.remove(&id).unwrap();
            return approval.cancel().map(|_| true);
        }
        keep(&turn.before());
        self.changed.send_replace(());
        Ok(true)
    }

    // The SDK marks the matching responder before dispatching $/cancel_request.
    // Settle under the same lock as answers. Idle alone does not withdraw a request.
    pub fn withdraw_permissions(&self) {
        let mut session = self.session.lock().expect("session lock poisoned");
        if let Some(activity) = &mut session.activity {
            activity.withdraw_permissions();
        }
        if let Some(turn) = &mut session.current
            && let Some((&id, _)) = turn.approvals.iter().find(|(_, a)| a.withdrawn())
        {
            turn.report();
            let _ = turn.approvals.remove(&id).unwrap().cancel();
            turn.cancel_approval(id);
            keep(&turn.before());
            self.changed.send_replace(());
        }
    }

    /// Ignore unknown requests, repeated answers and choices the harness did not offer.
    pub fn answer_approval(&self, request: &str, option: &str) -> Result<(), AcpError> {
        let mut session = self.session.lock().expect("session lock poisoned");
        let Some(turn) = session
            .current
            .as_mut()
            .filter(|turn| turn.phase != Phase::Ended)
        else {
            return Ok(());
        };
        let Some(id) = request_number(request) else {
            return Ok(());
        };
        turn.report();
        let Entry::Occupied(entry) = turn.approvals.entry(id) else {
            return Ok(());
        };
        let choice = PermissionOptionId::new(option);
        if !entry.get().options.contains(&choice) {
            return Ok(());
        }
        let approval = entry.remove();
        let selected =
            !approval.withdrawn() && turn.stage(RESOLVED, &event::resolved(request, Some(option)));
        let outcome = if selected {
            RequestPermissionOutcome::Selected(SelectedPermissionOutcome::new(choice))
        } else {
            RequestPermissionOutcome::Cancelled
        };
        let sent = approval
            .responder
            .respond(RequestPermissionResponse::new(outcome));
        if selected && sent.is_ok() {
            turn.publish(RESOLVED);
        } else {
            turn.cancel_approval(id);
        }
        keep(&turn.before());
        self.changed.send_replace(());
        sent
    }

    /// Draws what a call of show draws in the running turn: an event for each
    /// of its A2UI messages, and one for the request if the call waits for a
    /// person's answer. If any of it is wrong, it draws none of it, and the
    /// error says what is wrong. A turn in which the agent does not draw takes
    /// no call, also from a command that finds the runner's socket.
    pub fn show(&self, show: Show) -> Result<Shown, String> {
        let mut session = self.session.lock().expect("session lock poisoned");
        // The shared MCP socket carries no ACP session ID.
        if session
            .activity
            .as_ref()
            .is_some_and(activity::Activity::active)
        {
            return Err(
                "Cannot identify the caller of show while background work is active.".to_owned(),
            );
        }
        let Some(turn) = session
            .current
            .as_mut()
            .filter(|turn| turn.phase != Phase::Ended)
        else {
            return Err("No turn is running.".to_owned());
        };
        if turn.exhausted {
            return Err("The turn exceeded its output limit.".to_owned());
        }
        if !turn.draws {
            return Err("The agent draws no surfaces in this turn.".to_owned());
        }
        if show.waits.is_some() && turn.phase != Phase::Running {
            return Err("The turn is not taking requests.".to_owned());
        }
        if let (Some(_), Some(waiting)) = (&show.waits, &turn.waiting) {
            return Err(format!(
                "A call already waits on surface {:?}: a turn waits on one surface at a time.",
                waiting.surface
            ));
        }
        let drawn = surfaces::take(&turn.id, &show)?;
        turn.report();
        // Publish the complete drawing and its wait together, or neither.
        let before = turn.generated.clone();
        let start = turn.log.through();
        for (surface, message) in drawn {
            if !turn.push(SURFACE_UPDATE, &json!({"id": surface, "message": message})) {
                turn.generated = before;
                turn.log.truncate(start);
                return Err("The turn exceeded its output limit.".to_owned());
            }
        }
        let shown = match show.waits {
            None => Shown::Now,
            Some(surface) => {
                turn.requests += 1;
                let request = turn.requests;
                let data = json!({"id": surface, "request": request.to_string()});
                let (answer, answered) = oneshot::channel();
                turn.waiting = Some(Waiting {
                    request,
                    surface,
                    cancel_bytes: (SURFACE_CANCELLED.len() + data.to_string().len()) as u64,
                    answer,
                });
                if !turn.push(SURFACE_WAITING, &data) {
                    turn.waiting = None;
                    turn.generated = before;
                    turn.log.truncate(start);
                    return Err("The turn exceeded its output limit.".to_owned());
                }
                keep(&turn.before());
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

    /// Only the first answer to the waiting call counts.
    pub fn answer_surface(&self, request: &str, answer: Answered) {
        let mut session = self.session.lock().expect("session lock poisoned");
        let Some(turn) = session
            .current
            .as_mut()
            .filter(|turn| turn.phase != Phase::Ended)
        else {
            return;
        };
        turn.report();
        let Some(waited) = turn
            .waiting
            .take_if(|call| Some(call.request) == request_number(request))
        else {
            return;
        };
        // The agent gets what the person said. The surface's data is for
        // drawing the surface as the person left it.
        let mut told = json!({"text": answer.text});
        let mut answered = json!({
            "id": waited.surface, "request": request, "text": answer.text,
        });
        if let Some(action) = answer.action {
            told["action"] = json!(action);
            answered["action"] = json!(action);
        }
        if let Some(data) = answer.data {
            answered["data"] = Value::Object(data);
        }
        if turn.push(SURFACE_ANSWERED, &answered) {
            let _ = waited.answer.send(Reply::Text(told.to_string()));
        } else {
            turn.waiting = Some(waited);
            turn.cancel_surface("The turn exceeded its output limit.");
        }
        keep(&turn.before());
        self.changed.send_replace(());
    }

    /// The connection of this call of show closed without an answer.
    pub fn unwait(&self, id: &str, request: u64) {
        let mut session = self.session.lock().expect("session lock poisoned");
        let Some(turn) = session.current.as_mut().filter(|turn| turn.id == id) else {
            return;
        };
        if turn
            .waiting
            .as_ref()
            .is_none_or(|call| call.request != request)
        {
            return;
        }
        turn.report();
        turn.cancel_surface("The call was cancelled.");
        keep(&turn.before());
        self.changed.send_replace(());
    }

    /// Ends the harness if the execution is still stopping after a while.
    /// Only its processes end: the sandbox keeps the agent's files. Repeating
    /// a stop can bring that forward, never put it off.
    fn end_unless_stopped(self: &Arc<Self>, execution: NonNilUuid, after: Duration) {
        let runner = Arc::clone(self);
        tokio::spawn(async move {
            tokio::time::sleep(after).await;
            let session = runner.session.lock().expect("session lock poisoned");
            if let Some(turn) = session.current.as_ref().filter(|turn| {
                turn.execution.execution_id == execution && turn.phase == Phase::Stopping
            }) {
                let _ = turn.tell.unbounded_send(Told::End(Cut::Unstopped));
            }
        });
    }

    /// Tell the harness to stop before releasing its calls so that it can
    /// report the turn as cancelled.
    pub fn stop_waiting(
        &self,
        notify: impl FnOnce() -> Result<(), AcpError>,
    ) -> Result<(), AcpError> {
        let mut session = self.session.lock().expect("session lock poisoned");
        let Session {
            current, activity, ..
        } = &mut *session;
        let Some(turn) = current
            .as_mut()
            .filter(|turn| turn.phase == Phase::Stopping)
        else {
            return Ok(());
        };
        notify()?;
        if let Some(activity) = activity {
            activity.response_cancelled();
        }
        turn.report();
        let sent = turn.cancel_pending("The turn was stopped.");
        keep(&turn.before());
        self.changed.send_replace(());
        sent
    }

    /// Reports the text that turn `id` gathers, if it is still its text
    /// number `nth`.
    fn report(&self, id: &str, nth: u64) {
        let mut session = self.session.lock().expect("session lock poisoned");
        let reported = session
            .current
            .as_mut()
            .filter(|turn| turn.id == id)
            .filter(|turn| turn.gathered.as_ref().is_some_and(|text| text.nth == nth))
            .is_some_and(Turn::report);
        drop(session);
        if reported {
            self.changed.send_replace(());
        }
    }

    /// Is ready while there is room for more of what the harness says.
    pub fn poll_room(&self, cx: &Context<'_>) -> Poll<()> {
        self.reader.register(cx.waker());
        let session = self.session.lock().expect("session lock poisoned");
        match session.has_room() {
            true => Poll::Ready(()),
            false => Poll::Pending,
        }
    }

    fn stream(self: &Arc<Self>, turn: &Turn, after: usize) -> Events {
        Events {
            runner: Arc::clone(self),
            source: Source::Turn(turn.execution),
            changed: self.changed.subscribe(),
            after,
        }
    }
}

enum Source {
    Turn(Execution),
    Session(SessionWriter),
}

/// A subscription belongs to the writer that opened it. Adoption wakes even
/// an idle reader so it can observe that its authority has ended.
pub struct Events {
    runner: Arc<Runner>,
    source: Source,
    changed: watch::Receiver<()>,
    after: usize,
}

impl Events {
    pub async fn next(&mut self) -> Option<(usize, Event)> {
        loop {
            self.changed.borrow_and_update();
            {
                let session = self.runner.session.lock().expect("session lock poisoned");
                let event = match self.source {
                    Source::Turn(execution) => {
                        let turn = session
                            .current
                            .as_ref()
                            .filter(|turn| turn.execution == execution)?;
                        let next = turn.log.next(self.after).ok()?;
                        if next.is_none() && turn.phase == Phase::Ended {
                            return None;
                        }
                        next
                    }
                    Source::Session(writer) => {
                        let activity = session.activity.as_ref()?;
                        activity.authorize(writer).ok()?;
                        activity.next(self.after).ok()?
                    }
                };
                if let Some(event) = event {
                    self.after += 1;
                    return Some((self.after, event.clone()));
                }
            }
            self.changed.changed().await.ok()?;
        }
    }
}

/// Match the exact ID on the wire, so e.g. "01" cannot answer request "1".
pub(crate) fn request_number(request: &str) -> Option<u64> {
    let id = request.parse::<u64>().ok()?;
    (id != 0 && id.to_string() == request).then_some(id)
}

/// Returns the text of an event that tells only a piece of what the agent
/// says or thinks, and the message that the piece is of, if the harness tells.
fn piece<'a>(name: &str, data: &'a Value) -> Option<(&'a str, Option<&'a Value>)> {
    if name != SAID && name != THOUGHT {
        return None;
    }
    let fields = data.as_object()?;
    if fields
        .keys()
        .any(|field| field != "text" && field != "message_id")
    {
        return None;
    }
    Some((fields.get("text")?.as_str()?, fields.get("message_id")))
}

/// The time now, to the millisecond.
fn now() -> Value {
    let now = OffsetDateTime::now_utc().truncate_to_millisecond();
    json!(now.format(&Rfc3339).expect("format the time"))
}

/// Returns the file in the home that keeps the runner's last turn.
fn turn_file() -> Option<PathBuf> {
    Some(PathBuf::from(env::var_os("HOME")?).join(".aviary/turn"))
}

/// Returns the runner's last turn as the home keeps it, if it does.
fn kept() -> Option<Before> {
    serde_json::from_str(&fs::read_to_string(turn_file()?).ok()?).ok()
}

/// Keeps the runner's last turn in the home, atomically, by writing a
/// temporary file and renaming it. A failure is logged: the Supervisor may
/// then take the agent to have forgotten what it remembers.
fn keep(last: &Before) {
    let Some(file) = turn_file() else {
        return;
    };
    let written = file.with_extension("new");
    let kept = file
        .parent()
        .map_or(Ok(()), fs::create_dir_all)
        .and_then(|()| fs::write(&written, json!(last).to_string()))
        .and_then(|()| fs::rename(&written, &file));
    if let Err(error) = kept {
        eprintln!("keep the last turn: {error}");
    }
}

#[test]
fn a_history_has_the_digest_that_the_supervisor_computes() {
    let examples: Value =
        serde_json::from_str(include_str!("../../test/turn-control/examples.json")).unwrap();
    let mut digest = [0; 32];
    for (n, example) in examples["history"].as_array().unwrap().iter().enumerate() {
        let event = Event {
            name: example["name"].as_str().unwrap().to_owned().leak(),
            data: Arc::from(example["data"].as_str().unwrap()),
        };
        digest = event.extend(&digest, n + 1);
        let digits: String = digest.iter().map(|byte| format!("{byte:02x}")).collect();
        assert_eq!(digits, example["digest"], "through event {}", n + 1);
    }
}
