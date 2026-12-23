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

use super::{Activity, NonNilUuid, Peer, Rejection, Runner, SessionId, TerminalId, Work};
use crate::mcp::Titles;

#[derive(Default)]
pub(super) struct Terminal {
    origin: Option<NonNilUuid>,
    tool: Option<ToolCallId>,
    command: Option<String>,
    output: Vec<u8>,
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
}

impl Activity {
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
            a.bytes += tool.0.len();
        }
        a.fits(0)
    }

    pub fn terminal(
        &self,
        session: &SessionId,
        update: TerminalUpdate,
        append: bool,
        titles: &Titles,
        foreground: bool,
    ) -> bool {
        let mut state = self.session.lock().unwrap();
        let turn = state
            .current
            .as_ref()
            .filter(|_| foreground)
            .map(|t| t.execution.owner.turn_id);
        let Some(a) = &mut state.activity else {
            return true;
        };
        let key = (session.clone(), update.terminal_id.clone());
        let keys = session.0.len() + key.1.0.len();
        let mut t = a
            .terminals
            .remove(&key)
            .inspect(|t| {
                a.bytes -= keys + t.size();
            })
            .unwrap_or_else(|| Terminal {
                origin: turn.or_else(|| a.children.get(session)?.work?.turn_id),
                ..Terminal::default()
            });
        if let Some(caps) = update.capabilities.as_opt_ref() {
            t.cancel = caps.is_some_and(|c| c.cancel.is_some());
        }
        let exited = update.exit_status.is_value();
        if let Some(work) = t.work {
            let (name, data) = if append {
                (
                    "terminal.output",
                    json!({"terminalId":key.1,"data":update.output.take().unwrap().data}),
                )
            } else {
                ("terminal.update", json!(update))
            };
            if !a.record(session, Some(work), name, data) {
                return false;
            }
        } else {
            if !update.command.is_undefined() {
                t.command = update.command.take();
            }
            if !update.output.is_undefined() {
                if !append {
                    t.output = Vec::new();
                }
                if let Some(output) = update.output.take() {
                    let before = t.output.len();
                    if STANDARD.decode_vec(output.data, &mut t.output).is_err() {
                        t.output.truncate(before);
                    }
                }
            }
            if exited
                && !t.output.is_empty()
                && let Some(id) = t.tool
            {
                let data = json!({"id":id, "content":[{"type":"text","text":String::from_utf8_lossy(&t.output)}]});
                if !foreground {
                    return a.output(session, "tool.update", data);
                }
                drop(state);
                self.tool(titles, "tool.update", data);
                return true;
            }
        }
        if !exited {
            a.bytes += keys + t.size();
            a.terminals.insert(key, t);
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
        let Some(a) = &mut session.activity else {
            return true;
        };
        let mut starts = Vec::new();
        let next = a.through() + 1;
        a.terminals.retain(|(owner, id), t| {
            if owner != from || t.work.is_some() {
                return true;
            }
            if !list.as_ref().map_or(idle, |items| {
                items.iter().any(
                    |item| matches!(item, BackgroundWork::Terminal(bg) if bg.terminal_id == *id),
                )
            }) {
                // An explicit inventory at idle discards only unpromoted
                // foreground state. Open work still needs its own exit.
                if idle {
                    a.bytes -= owner.0.len() + id.0.len() + t.size();
                }
                return !idle;
            }
            let work = Work {
                start: next + starts.len(),
                turn_id: t.origin,
            };
            t.work = Some(work);
            let mut data = json!({"terminalId":id, "command":t.command, "toolCallId":t.tool});
            if t.cancel {
                data["capabilities"] = json!({"cancel":{}});
            }
            if !t.output.is_empty() {
                data["output"] = json!({"data":STANDARD.encode(&t.output)});
            }
            starts.push((work, data));
            a.bytes -= t.size();
            t.command = None;
            t.tool = None;
            t.output = Vec::new();
            true
        });
        for (work, data) in starts {
            if !a.record(from, Some(work), "terminal.update", data) {
                return false;
            }
        }
        true
    }
}
