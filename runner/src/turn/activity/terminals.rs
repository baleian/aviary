//! Ordinary shell calls stay on the tool. Track a separate job only
//! when the terminal outlives its prompt or the agent lists it explicitly.

use std::sync::{
    Arc,
    atomic::{AtomicBool, Ordering},
};

use agent_client_protocol::v2::schema::{
    BackgroundWork, CancelTerminalRequest, StateUpdate, TerminalUpdate, ToolCallId,
};
use base64::{Engine, engine::general_purpose::STANDARD};
use serde_json::json;

use super::{
    Activity, NonNilUuid, Peer, Phase, Rejection, Runner, Session, SessionId, TerminalId, Work, cut,
};
use crate::turn::Turn;

/// How much a command prints before it is sent, and let go of.
const PRINTED: usize = 1 << 20;

type Key = (SessionId, TerminalId);

/// A command. What it prints goes to its tool until it is work of its own.
#[derive(Default)]
pub(super) struct Terminal {
    /// The turn that has the tool. It is in the session's stream if none.
    turn: Option<NonNilUuid>,
    origin: Option<NonNilUuid>,
    tool: Option<ToolCallId>,
    command: Option<String>,
    /// What it printed, after what was sent.
    output: Vec<u8>,
    sent: Option<cut::Growing>,
    cancel: bool,
    // The last attempt to stop it, unless the harness refused that.
    stopping: Option<(u64, Arc<AtomicBool>)>,
    pub(super) work: Option<Work>,
}

impl Terminal {
    pub(super) fn size(&self) -> usize {
        self.command.as_ref().map_or(0, String::len)
            + self.tool.as_ref().map_or(0, |id| id.0.len())
            + self.output.len()
    }

    /// Returns the turn that has the tool, unless it has ended.
    fn turn_in<'a>(&self, current: &'a mut Option<Turn>) -> Option<&'a mut Turn> {
        current
            .as_mut()
            .filter(|t| self.turn == Some(t.execution.owner.turn_id) && t.phase != Phase::Ended)
    }
}

/// Takes the text out of the bytes, but for a character that is not whole yet.
fn text(output: &mut Vec<u8>) -> String {
    let begun = output.utf8_chunks().last().map_or(0, |c| c.invalid().len());
    let rest = output.split_off(output.len() - begun);
    String::from_utf8_lossy(&std::mem::replace(output, rest)).into_owned()
}

impl Activity {
    /// Sends what the command printed ahead of the event that will name it.
    /// Returns false if the harness was ended for it.
    fn send_printed(&mut self, current: &mut Option<Turn>, t: &mut Terminal) -> bool {
        let text = text(&mut t.output);
        if t.turn.is_none() {
            let sent = t.sent.get_or_insert_with(|| cut::Growing::new(self));
            return sent.add(&text, self);
        }
        // A turn that has no room for it ends by itself.
        if let Some(turn) = t.turn_in(current) {
            turn.report();
            let sent = t.sent.get_or_insert_with(|| cut::Growing::new(turn));
            sent.add(&text, turn);
        }
        true
    }

    /// Puts what the command printed on its tool, where no more will come.
    /// Returns false if the harness was ended for it.
    fn leave(&mut self, current: &mut Option<Turn>, from: &SessionId, mut t: Terminal) -> bool {
        let mut text = String::from_utf8_lossy(&t.output).into_owned();
        if t.sent.is_some() {
            t.output = std::mem::take(&mut text).into_bytes();
            if !self.send_printed(current, &mut t) {
                return false;
            }
        }
        let mut bodies = Vec::new();
        let turn = t.turn_in(current);
        if let Some(sent) = t.sent {
            let (head, body) = sent.name("/content/0/text");
            text = head;
            bodies.push(body);
        }
        let Some(tool) = t.tool.filter(|_| !text.is_empty()) else {
            return true;
        };
        let data = json!({"id":tool, "content":[{"type":"text","text":text}]});
        if t.turn.is_none() {
            return self.output_with(from, "tool.update", data, bodies);
        }
        if let Some(turn) = turn {
            turn.report();
            turn.record_with("tool.update", data, bodies);
        }
        true
    }

    /// The commands whose output goes to their tools.
    fn open_terminals(&self) -> Vec<Key> {
        let open = self.terminals.iter().filter(|(_, t)| t.work.is_none());
        open.map(|(key, _)| key.clone()).collect()
    }

    /// The harness is gone, and with it the commands.
    pub(super) fn leave_terminals(&mut self, current: &mut Option<Turn>) {
        for key in self.open_terminals() {
            let t = self.take(&key).expect("an open terminal");
            self.leave(current, &key.0, t);
        }
    }

    /// Takes a terminal out, with what it counts towards the limit.
    fn take(&mut self, key: &Key) -> Option<Terminal> {
        let t = self.terminals.remove(key)?;
        self.held -= key.0.0.len() + key.1.0.len() + t.size();
        Some(t)
    }

    fn put(&mut self, key: Key, t: Terminal) {
        self.held += key.0.0.len() + key.1.0.len() + t.size();
        self.terminals.insert(key, t);
    }

    pub(super) fn cancel_terminal(
        &mut self,
        start: usize,
        attempt: u64,
    ) -> Result<bool, Rejection> {
        let Some(((session, id), terminal)) = self
            .terminals
            .iter_mut()
            .find(|(_, t)| t.work.is_some_and(|w| w.start == start))
        else {
            return Ok(false);
        };
        if terminal
            .stopping
            .as_ref()
            .is_some_and(|(last, sent)| *last == attempt && sent.load(Ordering::Relaxed))
        {
            return Ok(true);
        }
        if !terminal.cancel {
            return Err(Rejection::CancelUnsupported);
        }
        let Some(Peer::V2(peer)) = &self.harness else {
            return Err(Rejection::NotActive);
        };
        // The request result is not exit confirmation. Only exitStatus ends work.
        // Bind the reply to this attempt, even if the terminal has since exited.
        let stopping = Arc::new(AtomicBool::new(true));
        let pending = stopping.clone();
        peer.prepare_request(CancelTerminalRequest::new(session.0.clone(), id.clone()))
            .on_receiving_result(async move |result| {
                if let Err(error) = result {
                    pending.store(false, Ordering::Relaxed);
                    eprintln!("cancel terminal: {error}");
                }
                Ok(())
            })
            .map_err(|_| Rejection::NotActive)?;
        terminal.stopping = Some((attempt, stopping));
        Ok(true)
    }
}

impl Runner {
    pub fn link_terminal(&self, session: &SessionId, id: &TerminalId, tool: &ToolCallId) -> bool {
        let mut state = self.session.lock().unwrap();
        let Some(a) = &mut state.activity else {
            return true;
        };
        if let Some(t) = a.terminals.get_mut(&(session.clone(), id.clone()))
            && t.tool.is_none()
        {
            t.tool = Some(tool.clone());
            a.held += tool.0.len();
        }
        a.fits(0)
    }

    pub fn terminal(
        &self,
        session: &SessionId,
        update: TerminalUpdate,
        append: bool,
        foreground: bool,
    ) -> bool {
        let mut state = self.session.lock().unwrap();
        let Session {
            current, activity, ..
        } = &mut *state;
        let Some(a) = activity else {
            return true;
        };
        let key = (session.clone(), update.terminal_id.clone());
        let mut t = a.take(&key).unwrap_or_else(|| {
            let turn = current.as_ref().filter(|_| foreground);
            let turn = turn.map(|turn| turn.execution.owner.turn_id);
            Terminal {
                turn,
                origin: turn.or_else(|| a.children.get(session)?.work?.turn_id),
                ..Terminal::default()
            }
        });
        if let Some(caps) = update.capabilities.as_opt_ref() {
            t.cancel = caps.is_some_and(|c| c.cancel.is_some());
        }
        let exited = update.exit_status.is_value();
        if let Some(work) = t.work {
            if !a.work_printed(session, work, update, append) {
                return false;
            }
        } else {
            if !update.command.is_undefined() {
                t.command = update.command.take();
            }
            if !update.output.is_undefined() {
                if !append {
                    t.output = Vec::new();
                    t.sent = None;
                }
                if let Some(output) = update.output.take() {
                    let before = t.output.len();
                    if STANDARD.decode_vec(output.data, &mut t.output).is_err() {
                        t.output.truncate(before);
                    }
                }
            }
            // An output that came as a whole can come so again, in place of
            // this one. It waits for the end.
            let going = if exited {
                a.leave(current, session, std::mem::take(&mut t))
            } else {
                !append || t.output.len() < PRINTED || a.send_printed(current, &mut t)
            };
            self.changed.send_replace(());
            if !going {
                return false;
            }
        }
        if !exited {
            a.put(key, t);
        }
        a.fits(0)
    }

    pub fn background(&self, from: &SessionId, state: &StateUpdate) -> bool {
        let list = match state {
            StateUpdate::Running(s) => &s.background,
            StateUpdate::RequiresAction(s) => &s.background,
            StateUpdate::Idle(s) => &s.background,
            StateUpdate::Unknown(s) => &s.background,
            _ => return true,
        };
        let idle = matches!(state, StateUpdate::Idle(_));
        let mut session = self.session.lock().unwrap();
        let Session {
            current, activity, ..
        } = &mut *session;
        let Some(a) = activity else {
            return true;
        };
        for key in a.open_terminals() {
            let listed = list.as_ref().map_or(idle, |items| {
                items.iter().any(
                    |item| matches!(item, BackgroundWork::Terminal(bg) if bg.terminal_id == key.1),
                )
            });
            // An explicit inventory at idle ends what it leaves out. Open work
            // still needs its own exit.
            if key.0 != *from || !listed && !idle {
                continue;
            }
            let mut t = a.take(&key).expect("an open terminal");
            let going = if listed {
                a.promote(current, &key, &mut t)
            } else {
                a.leave(current, from, std::mem::take(&mut t))
            };
            self.changed.send_replace(());
            if !going {
                return false;
            }
            if listed {
                a.put(key, t);
            }
        }
        true
    }
}

impl Activity {
    /// Records what is told of a command that is work.
    fn work_printed(
        &mut self,
        from: &SessionId,
        work: Work,
        update: TerminalUpdate,
        append: bool,
    ) -> bool {
        if append {
            let id = update.terminal_id;
            let printed = update.output.take().unwrap().data;
            return cut::parts(&printed, cut::SAID).all(|printed| {
                let data = json!({"terminalId":id, "data":printed});
                self.record(from, Some(work), "terminal.output", data, Vec::new())
            });
        }
        let mut data = json!(update);
        let Some(bodies) = self.ahead(from, "terminal.update", &mut data) else {
            return false;
        };
        self.record(from, Some(work), "terminal.update", data, bodies)
    }

    /// Makes the command work of its own. What was sent stays on the tool, and
    /// the rest is the beginning of the work's output.
    fn promote(&mut self, current: &mut Option<Turn>, key: &Key, t: &mut Terminal) -> bool {
        let mut data = json!({"terminalId":key.1, "command":t.command.take(), "toolCallId":t.tool});
        if t.cancel {
            data["capabilities"] = json!({"cancel":{}});
        }
        let output = std::mem::take(&mut t.output);
        if !output.is_empty() {
            data["output"] = json!({"data":STANDARD.encode(&output)});
        }
        let printed = Terminal {
            turn: t.turn,
            tool: t.tool.take(),
            sent: t.sent.take(),
            ..Terminal::default()
        };
        if !self.leave(current, &key.0, printed) {
            return false;
        }
        let Some(bodies) = self.ahead(&key.0, "terminal.update", &mut data) else {
            return false;
        };
        let work = Work {
            start: self.log.through() + 1,
            turn_id: t.origin,
        };
        t.work = Some(work);
        self.record(&key.0, Some(work), "terminal.update", data, bodies)
    }
}
