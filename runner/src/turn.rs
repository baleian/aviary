//! The turn that the runner runs, or ran last, and the log of its events.

use std::collections::BTreeMap;
use std::collections::btree_map::Entry;
use std::env;
use std::fs;
use std::path::PathBuf;
use std::sync::{Arc, Mutex};
use std::time::Duration;

use agent_client_protocol::v1::schema::{
    ContentBlock, PermissionOptionId, RequestPermissionOutcome, RequestPermissionRequest,
    RequestPermissionResponse, SelectedPermissionOutcome,
};
use agent_client_protocol::{Error as AcpError, Responder, V1};
use futures::channel::mpsc;
use serde::{Deserialize, Serialize};
use serde_json::{Map, Value, json};
use tokio::sync::{oneshot, watch};

use crate::event;
use crate::mcp;
use crate::resources;
use crate::show::Reply;
use crate::surfaces::{self, Acted, Show};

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

/// The request body that starts a turn. Fields that the runner does not know
/// are ignored: whoever sends the turn may be newer than the runner.
#[derive(Deserialize)]
pub struct Start {
    /// The user's message: what the harness is given, in order.
    pub prompt: Vec<ContentBlock>,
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
    /// How often the turn reports how much of the sandbox's CPU and memory
    /// is in use, in milliseconds. With 0, it reports none.
    #[serde(default)]
    pub resources_milliseconds: u64,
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
    /// Set if the turn had not ended when the next one came, as when the
    /// sandbox went back to a snapshot taken while it ran, so that the
    /// runner stopped it: the harness has the turn up to there.
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub left: bool,
    /// The oldest unanswered approval or surface request then, if any.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub waiting: Option<String>,
}

/// A message from an HTTP handler to the running turn.
pub enum Told {
    Stop,
    Approval { request: String, option_id: String },
    Surface { request: String, answer: Answered },
}

#[derive(Clone)]
pub struct Event {
    pub name: &'static str,
    /// Serialized JSON.
    pub data: String,
}

pub enum Next {
    Event(Event),
    /// No new event yet, and the turn has not ended.
    Later,
    Over,
}

/// The state shared by the HTTP handlers and the harness loop.
pub struct Runner {
    /// The running turn, or the last one.
    turn: Mutex<Option<Turn>>,
    /// Notifies event readers that the turn has changed.
    changed: watch::Sender<()>,
    /// Sends started turns to the harness loop.
    orders: mpsc::UnboundedSender<Order>,
}

struct Turn {
    id: String,
    /// An event's number is its index plus one.
    events: Vec<Event>,
    phase: Phase,
    /// Sends cancellations and answers to the harness loop in order.
    tell: mpsc::UnboundedSender<Told>,
    /// Set once the turn is found left behind.
    left: Option<Before>,
    /// How long text is gathered before it is reported, if at all.
    batch: Duration,
    /// The text that is gathered, until it is reported.
    gathered: Option<Gathered>,
    /// How many texts the turn has gathered.
    texts: u64,
    /// Whether the agent draws surfaces in the turn.
    draws: bool,
    /// How many requests for a person the turn has made: its approval
    /// requests and the calls of show that wait on a surface.
    requests: u64,
    approvals: BTreeMap<u64, Approval>,
    /// The call of show that waits for a person to answer, if any.
    waiting: Option<Waiting>,
}

#[derive(PartialEq)]
enum Phase {
    Starting,
    Running,
    Stopping,
    Ended,
}

struct Approval {
    options: Vec<PermissionOptionId>,
    responder: Responder<RequestPermissionResponse, V1>,
}

/// A call of show that waits for a person to answer on a surface.
struct Waiting {
    request: u64,
    surface: String,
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

impl Turn {
    /// Appends the text that is gathered, if any, as one event. Returns
    /// whether there was any.
    fn report(&mut self) -> bool {
        let Some(gathered) = self.gathered.take() else {
            return false;
        };
        let mut data = json!({"text": gathered.text});
        if let Some(message) = gathered.message {
            data["message_id"] = message;
        }
        self.events.push(Event {
            name: gathered.name,
            data: data.to_string(),
        });
        true
    }

    fn before(&self) -> Before {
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

    fn resolve(&mut self, id: u64, option: Option<&str>) {
        self.events.push(Event {
            name: RESOLVED,
            data: event::resolved(&id.to_string(), option).to_string(),
        });
    }

    fn cancel_surface(&mut self, why: &str) {
        if let Some(waited) = self.waiting.take() {
            self.events.push(Event {
                name: SURFACE_CANCELLED,
                data: json!({"id": waited.surface, "request": waited.request.to_string()})
                    .to_string(),
            });
            let _ = waited.answer.send(Reply::Error(why.to_owned()));
        }
    }

    /// Close every published request even if the harness can no longer take replies.
    fn cancel_pending(&mut self, why: &str) -> Result<(), AcpError> {
        self.cancel_surface(why);
        let mut result = Ok(());
        for (id, approval) in std::mem::take(&mut self.approvals) {
            let sent = approval.responder.respond(RequestPermissionResponse::new(
                RequestPermissionOutcome::Cancelled,
            ));
            self.resolve(id, None);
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
            turn: Mutex::new(None),
            changed: watch::Sender::new(()),
            orders,
        };
        (Arc::new(runner), ordered)
    }

    /// Makes `id` the current turn and passes it to the harness loop, unless
    /// it is the current turn already. Returns false if another turn still
    /// runs.
    pub fn start(self: &Arc<Self>, id: String, start: Start) -> bool {
        let mut current = self.turn.lock().expect("turn lock poisoned");
        match current.as_mut() {
            Some(turn) if turn.id == id => return true,
            Some(turn) if turn.phase != Phase::Ended => {
                // The Supervisor gives a turn only once the one before it has
                // ended, so this one was left behind, as by a snapshot taken while
                // it ran. Stop it, and refuse the new turn until it has stopped.
                if turn.left.is_none() {
                    turn.left = Some(turn.before());
                }
                let _ = turn.tell.unbounded_send(Told::Stop);
                return false;
            }
            _ => {}
        }
        let before = match current.take() {
            Some(turn) => Some(turn.left.unwrap_or(Before {
                turn: turn.id,
                left: false,
                waiting: None,
            })),
            // A new runner, in a new sandbox or in one that came back with
            // only its files.
            None => kept(),
        };
        keep(&Before {
            turn: id.clone(),
            left: true,
            waiting: None,
        });
        if start.resources_milliseconds > 0 {
            let every = Duration::from_millis(start.resources_milliseconds);
            tokio::spawn(resources::report(Arc::clone(self), id.clone(), every));
        }
        let (tell, told) = mpsc::unbounded();
        *current = Some(Turn {
            id,
            events: Vec::new(),
            phase: Phase::Starting,
            tell,
            left: None,
            batch: Duration::from_millis(start.batch_milliseconds),
            gathered: None,
            texts: 0,
            draws: start.surfaces,
            requests: 0,
            approvals: BTreeMap::new(),
            waiting: None,
        });
        let _ = self.orders.unbounded_send(Order {
            start,
            told,
            before,
        });
        true
    }

    /// Appends an event to the running turn, if there is one. Where the turn
    /// has a batch, a piece of text that the agent says or thinks is gathered
    /// with those that follow it, and they are one event once the batch has
    /// passed since the first of them, or once anything else happens.
    pub fn emit(self: &Arc<Self>, name: &'static str, data: &Value) {
        let mut turn = self.turn.lock().expect("turn lock poisoned");
        if let Some(turn) = turn.as_mut().filter(|turn| turn.phase != Phase::Ended) {
            if let Some((text, message)) = piece(name, data).filter(|_| !turn.batch.is_zero()) {
                if let Some(gathered) = turn.gathered.as_mut().filter(|gathered| {
                    gathered.name == name && gathered.message.as_ref() == message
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
                STARTED => turn.phase = Phase::Running,
                FINISHED | FAILED => {
                    let _ = turn.cancel_pending("The turn has ended.");
                    surfaces::end(&turn.id);
                    turn.phase = Phase::Ended;
                    keep(&turn.before());
                }
                _ => {}
            }
            turn.events.push(Event {
                name,
                data: data.to_string(),
            });
        }
        drop(turn);
        self.changed.send_replace(());
    }

    /// Returns whether turn `id` runs.
    pub fn runs(&self, id: &str) -> bool {
        let turn = self.turn.lock().expect("turn lock poisoned");
        turn.as_ref()
            .is_some_and(|turn| turn.id == id && turn.phase != Phase::Ended)
    }

    /// Publish the request and retain its responder together, only while a
    /// prompt can still take an answer.
    pub fn request_approval(
        &self,
        request: RequestPermissionRequest,
        responder: Responder<RequestPermissionResponse, V1>,
        titles: &mcp::Titles,
    ) -> Result<(), AcpError> {
        let mut turn = self.turn.lock().expect("turn lock poisoned");
        let Some(turn) = turn.as_mut().filter(|turn| turn.phase == Phase::Running) else {
            return responder.respond(RequestPermissionResponse::new(
                RequestPermissionOutcome::Cancelled,
            ));
        };
        turn.requests += 1;
        let id = turn.requests;
        let mut data = event::requested(&id.to_string(), &request);
        titles.mark(&mut data["tool_call"]);
        let options = request
            .options
            .into_iter()
            .map(|option| option.option_id)
            .collect();
        turn.approvals.insert(id, Approval { options, responder });
        turn.report();
        turn.events.push(Event {
            name: REQUESTED,
            data: data.to_string(),
        });
        keep(&turn.before());
        self.changed.send_replace(());
        Ok(())
    }

    /// Ignore unknown requests, repeated answers and choices the harness did not offer.
    pub fn answer_approval(&self, request: &str, option: &str) -> Result<(), AcpError> {
        let mut turn = self.turn.lock().expect("turn lock poisoned");
        let Some(turn) = turn.as_mut().filter(|turn| turn.phase == Phase::Running) else {
            return Ok(());
        };
        let Some(id) = request_number(request) else {
            return Ok(());
        };
        let Entry::Occupied(entry) = turn.approvals.entry(id) else {
            return Ok(());
        };
        let choice = PermissionOptionId::new(option);
        if !entry.get().options.contains(&choice) {
            return Ok(());
        }
        let approval = entry.remove();
        let sent = approval.responder.respond(RequestPermissionResponse::new(
            RequestPermissionOutcome::Selected(SelectedPermissionOutcome::new(choice)),
        ));
        turn.report();
        turn.resolve(id, sent.is_ok().then_some(option));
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
        let mut turn = self.turn.lock().expect("turn lock poisoned");
        let Some(turn) = turn.as_mut().filter(|turn| turn.phase != Phase::Ended) else {
            return Err("No turn is running.".to_owned());
        };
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
        for (surface, message) in drawn {
            turn.events.push(Event {
                name: SURFACE_UPDATE,
                data: json!({"id": surface, "message": message}).to_string(),
            });
        }
        let shown = match show.waits {
            None => Shown::Now,
            Some(surface) => {
                turn.requests += 1;
                let request = turn.requests;
                turn.events.push(Event {
                    name: SURFACE_WAITING,
                    data: json!({"id": surface, "request": request.to_string()}).to_string(),
                });
                let (answer, answered) = oneshot::channel();
                turn.waiting = Some(Waiting {
                    request,
                    surface,
                    answer,
                });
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
        let mut turn = self.turn.lock().expect("turn lock poisoned");
        let Some(turn) = turn.as_mut().filter(|turn| turn.phase == Phase::Running) else {
            return;
        };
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
        turn.report();
        turn.events.push(Event {
            name: SURFACE_ANSWERED,
            data: answered.to_string(),
        });
        keep(&turn.before());
        let _ = waited.answer.send(Reply::Text(told.to_string()));
        self.changed.send_replace(());
    }

    /// The connection of this call of show closed without an answer.
    pub fn unwait(&self, id: &str, request: u64) {
        let mut turn = self.turn.lock().expect("turn lock poisoned");
        let Some(turn) = turn.as_mut().filter(|turn| turn.id == id) else {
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

    /// Tell the harness to stop before releasing its calls so that it can
    /// report the turn as cancelled.
    pub fn stop_waiting(
        &self,
        notify: impl FnOnce() -> Result<(), AcpError>,
    ) -> Result<(), AcpError> {
        let mut turn = self.turn.lock().expect("turn lock poisoned");
        let Some(turn) = turn.as_mut().filter(|turn| turn.phase == Phase::Running) else {
            return Ok(());
        };
        notify()?;
        turn.phase = Phase::Stopping;
        turn.report();
        let sent = turn.cancel_pending("The turn was stopped.");
        keep(&turn.before());
        self.changed.send_replace(());
        sent
    }

    /// Reports the text that turn `id` gathers, if it is still its text
    /// number `nth`.
    fn report(&self, id: &str, nth: u64) {
        let mut turn = self.turn.lock().expect("turn lock poisoned");
        let reported = turn
            .as_mut()
            .filter(|turn| turn.id == id)
            .filter(|turn| turn.gathered.as_ref().is_some_and(|text| text.nth == nth))
            .is_some_and(Turn::report);
        drop(turn);
        if reported {
            self.changed.send_replace(());
        }
    }

    /// Returns a receiver that is notified of each change of turn `id`, or
    /// `None` if it is not the current turn.
    pub fn follow(&self, id: &str) -> Option<watch::Receiver<()>> {
        let turn = self.turn.lock().expect("turn lock poisoned");
        let current = turn.as_ref().is_some_and(|turn| turn.id == id);
        current.then(|| self.changed.subscribe())
    }

    /// Returns the event of turn `id` that follows event number `after`.
    pub fn next(&self, id: &str, after: usize) -> Next {
        let turn = self.turn.lock().expect("turn lock poisoned");
        match turn.as_ref().filter(|turn| turn.id == id) {
            // The runner has moved on to another turn.
            None => Next::Over,
            Some(turn) => match turn.events.get(after) {
                Some(event) => Next::Event(event.clone()),
                None if turn.phase == Phase::Ended => Next::Over,
                None => Next::Later,
            },
        }
    }

    /// Sends `told` to turn `id`. Returns false if it is not the current turn.
    pub fn tell(&self, id: &str, told: Told) -> bool {
        let turn = self.turn.lock().expect("turn lock poisoned");
        match turn.as_ref().filter(|turn| turn.id == id) {
            None => false,
            Some(turn) => {
                // Fails only if the turn has ended, which is not an error.
                let _ = turn.tell.unbounded_send(told);
                true
            }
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
