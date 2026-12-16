//! The turn that the runner runs, or ran last, and the log of its events.

use std::collections::BTreeMap;
use std::env;
use std::fs;
use std::path::PathBuf;
use std::sync::{Arc, Mutex};
use std::time::Duration;

use agent_client_protocol::v1::schema::ContentBlock;
use futures::channel::mpsc;
use serde::{Deserialize, Serialize};
use serde_json::{Map, Value, json};
use tokio::sync::{oneshot, watch};

use crate::mcp;
use crate::resources;
use crate::show::Reply;
use crate::surfaces::{self, Acted, Show};

// The events that end a turn.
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
    /// The first approval request of the left turn that waited for an answer
    /// then, if any.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub waiting: Option<String>,
}

/// A message from an HTTP handler to the running turn.
pub enum Told {
    Stop,
    Answer { request: String, option_id: String },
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
    ended: bool,
    /// Sends cancellations and answers to approval requests to the harness
    /// loop, in order.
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
    /// The call of show that waits for a person to answer, if any.
    waiting: Option<Waiting>,
}

/// A call of show that waits for a person to answer on a surface.
struct Waiting {
    request: String,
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
        request: String,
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
            Some(turn) if !turn.ended => {
                // The Supervisor gives a turn only once the one before it has
                // ended, so this one was left behind, as by a snapshot taken while
                // it ran. Stop it, and refuse the new turn until it has stopped.
                if turn.left.is_none() {
                    turn.left = Some(Before {
                        turn: turn.id.clone(),
                        left: true,
                        waiting: waiting(&turn.events),
                    });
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
            ended: false,
            tell,
            left: None,
            batch: Duration::from_millis(start.batch_milliseconds),
            gathered: None,
            texts: 0,
            draws: start.surfaces,
            requests: 0,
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
        if let Some(turn) = turn.as_mut().filter(|turn| !turn.ended) {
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
            turn.events.push(Event {
                name,
                data: data.to_string(),
            });
            turn.ended = name == FINISHED || name == FAILED;
            if turn.ended {
                surfaces::end(&turn.id);
                // The call that waits, if any, fails with the turn.
                turn.waiting = None;
            }
            // The points at which the sandbox may sleep.
            if turn.ended || name == REQUESTED || name == RESOLVED {
                keep(&Before {
                    turn: turn.id.clone(),
                    left: !turn.ended,
                    waiting: waiting(&turn.events).filter(|_| !turn.ended),
                });
            }
        }
        drop(turn);
        self.changed.send_replace(());
    }

    /// Returns whether turn `id` runs.
    pub fn runs(&self, id: &str) -> bool {
        let turn = self.turn.lock().expect("turn lock poisoned");
        turn.as_ref()
            .is_some_and(|turn| turn.id == id && !turn.ended)
    }

    /// Returns the number of the running turn's next request for a person.
    pub fn request(&self) -> String {
        let mut turn = self.turn.lock().expect("turn lock poisoned");
        let number = turn.as_mut().map_or(0, |turn| {
            turn.requests += 1;
            turn.requests
        });
        number.to_string()
    }

    /// Draws what a call of show draws in the running turn: an event for each
    /// of its A2UI messages, and one for the request if the call waits for a
    /// person's answer. If any of it is wrong, it draws none of it, and the
    /// error says what is wrong. A turn in which the agent does not draw takes
    /// no call, also from a command that finds the runner's socket.
    pub fn show(&self, show: Show) -> Result<Shown, String> {
        let mut turn = self.turn.lock().expect("turn lock poisoned");
        let Some(turn) = turn.as_mut().filter(|turn| !turn.ended) else {
            return Err("No turn is running.".to_owned());
        };
        if !turn.draws {
            return Err("The agent draws no surfaces in this turn.".to_owned());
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
                let request = turn.requests.to_string();
                turn.events.push(Event {
                    name: SURFACE_WAITING,
                    data: json!({"id": surface, "request": request}).to_string(),
                });
                // The sandbox may sleep while the call waits.
                keep(&Before {
                    turn: turn.id.clone(),
                    left: true,
                    waiting: waiting(&turn.events),
                });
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
    /// `id`. Returns false if it is not the current turn. Answers that are
    /// repeated or late are ignored.
    pub fn answer_surface(&self, id: &str, request: &str, answer: Answered) -> bool {
        let mut turn = self.turn.lock().expect("turn lock poisoned");
        let Some(turn) = turn.as_mut().filter(|turn| turn.id == id) else {
            return false;
        };
        let Some(waited) = turn.waiting.take_if(|waited| waited.request == request) else {
            return true;
        };
        // The agent gets what the person said. The surface's data is for
        // drawing the surface as the person left it.
        let mut told = json!({"text": answer.text});
        let mut answered = json!({
            "id": waited.surface, "request": waited.request, "text": answer.text,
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
        keep(&Before {
            turn: turn.id.clone(),
            left: true,
            waiting: waiting(&turn.events),
        });
        let _ = waited.answer.send(Reply::Text(told.to_string()));
        self.changed.send_replace(());
        true
    }

    /// Ends the call that waits in turn `id`, if any, without an answer: the
    /// call fails with `why`. With `request`, only the call that waits on it.
    pub fn unwait(&self, id: &str, request: Option<&str>, why: &str) {
        let mut turn = self.turn.lock().expect("turn lock poisoned");
        let Some(turn) = turn.as_mut().filter(|turn| turn.id == id && !turn.ended) else {
            return;
        };
        let Some(waited) = turn
            .waiting
            .take_if(|waited| request.is_none_or(|request| waited.request == request))
        else {
            return;
        };
        turn.report();
        turn.events.push(Event {
            name: SURFACE_CANCELLED,
            data: json!({"id": waited.surface, "request": waited.request}).to_string(),
        });
        keep(&Before {
            turn: turn.id.clone(),
            left: true,
            waiting: waiting(&turn.events),
        });
        let _ = waited.answer.send(Reply::Error(why.to_owned()));
        self.changed.send_replace(());
    }

    /// Ends the call that waits in the running turn, if any, as unwait does.
    pub fn stop_waiting(&self, why: &str) {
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
                None if turn.ended => Next::Over,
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

/// Returns the first request of the events that waits for a person's answer,
/// if any: an approval request, or a call of show that waits on a surface.
fn waiting(events: &[Event]) -> Option<String> {
    let mut asked: Vec<String> = Vec::new();
    for event in events {
        let field = |name: &str| {
            let data: Value = serde_json::from_str(&event.data).ok()?;
            data[name].as_str().map(str::to_owned)
        };
        match event.name {
            REQUESTED => asked.extend(field("id")),
            SURFACE_WAITING => asked.extend(field("request")),
            RESOLVED | SURFACE_ANSWERED | SURFACE_CANCELLED => {
                let answered = match event.name {
                    RESOLVED => field("id"),
                    _ => field("request"),
                };
                if let Some(answered) = answered {
                    asked.retain(|asked| *asked != answered);
                }
            }
            _ => {}
        }
    }
    asked.into_iter().next()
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
