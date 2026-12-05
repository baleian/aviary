//! The turn that the runner runs, or ran last, and the log of its events.

use std::collections::BTreeMap;
use std::sync::{Arc, Mutex};

use agent_client_protocol::v1::schema::ContentBlock;
use futures::channel::mpsc;
use serde::Deserialize;
use serde_json::Value;
use tokio::sync::watch;

use crate::mcp;

// The events that end a turn.
pub const FINISHED: &str = "finished";
pub const FAILED: &str = "failed";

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
}

/// A started turn, on its way to the harness loop.
pub struct Order {
    pub start: Start,
    pub told: mpsc::UnboundedReceiver<Told>,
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
        let mut turn = self.turn.lock().expect("turn lock poisoned");
        match turn.as_ref() {
            Some(turn) if turn.id == id => return true,
            Some(turn) if !turn.ended => {
                // The Supervisor gives a turn only once the one before it has
                // ended, so this one was left behind, as by a snapshot taken while
                // it ran. Stop it, and refuse the new turn until it has stopped.
                let _ = turn.tell.unbounded_send(Told::Stop);
                return false;
            }
            _ => {}
        }
        let (tell, told) = mpsc::unbounded();
        *turn = Some(Turn {
            id,
            events: Vec::new(),
            ended: false,
            tell,
        });
        let _ = self.orders.unbounded_send(Order { start, told });
        true
    }

    /// Appends an event to the running turn, if there is one.
    pub fn emit(&self, name: &'static str, data: &Value) {
        let mut turn = self.turn.lock().expect("turn lock poisoned");
        if let Some(turn) = turn.as_mut().filter(|turn| !turn.ended) {
            turn.events.push(Event {
                name,
                data: data.to_string(),
            });
            turn.ended = name == FINISHED || name == FAILED;
        }
        drop(turn);
        self.changed.send_replace(());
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
