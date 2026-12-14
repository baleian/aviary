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
use serde_json::{Value, json};
use tokio::sync::watch;

use crate::mcp;
use crate::surfaces::{self, Show};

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
    /// Whether the agent draws surfaces in the turn: the harness gets the
    /// runner's MCP server and the skill that teaches to draw. A harness
    /// keeps what it started with too.
    #[serde(default)]
    pub surfaces: bool,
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
    pub fn start(&self, id: String, start: Start) -> bool {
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

    /// Draws what a call of show draws in the running turn: an event for each
    /// of its A2UI messages. If any of it is wrong, it draws none of it, and
    /// the error says what is wrong. A turn in which the agent does not draw
    /// takes no call, also from a command that finds the runner's socket.
    pub fn show(&self, show: Show) -> Result<(), String> {
        let mut turn = self.turn.lock().expect("turn lock poisoned");
        let Some(turn) = turn.as_mut().filter(|turn| !turn.ended) else {
            return Err("No turn is running.".to_owned());
        };
        if !turn.draws {
            return Err("The agent draws no surfaces in this turn.".to_owned());
        }
        let drawn = surfaces::take(&turn.id, &show)?;
        turn.report();
        for (surface, message) in drawn {
            turn.events.push(Event {
                name: SURFACE_UPDATE,
                data: json!({"id": surface, "message": message}).to_string(),
            });
        }
        self.changed.send_replace(());
        Ok(())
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

/// Returns the first approval request of the events that waits for an answer,
/// if any.
fn waiting(events: &[Event]) -> Option<String> {
    let mut asked: Vec<String> = Vec::new();
    for event in events {
        let id = || {
            let data: Value = serde_json::from_str(&event.data).ok()?;
            data["id"].as_str().map(str::to_owned)
        };
        match event.name {
            REQUESTED => asked.extend(id()),
            RESOLVED => {
                if let Some(id) = id() {
                    asked.retain(|asked| *asked != id);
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
