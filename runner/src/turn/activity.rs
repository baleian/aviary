//! Output that outlives a prompt. One cursor per running session, independent
//! of the per-turn logs. The caller confirms only a durably stored prefix.

use std::collections::{BTreeMap, HashMap};
use std::sync::Arc;

use crate::harness::Peer;
use agent_client_protocol::v1::schema::{
    PermissionOptionId, RequestPermissionOutcome, RequestPermissionResponse,
    SelectedPermissionOutcome, SessionId, StateUpdate, SubagentUpdate, Usage,
};
use agent_client_protocol::v2::schema::{StopReason, TerminalId};
use futures::future::{AbortHandle, AbortRegistration};
use serde::Serialize;
use serde_json::{Value, json};
use tokio::sync::watch;
use uuid::{NonNilUuid, Uuid};

use super::{
    Approval, Event, Log, Origin, Phase, REQUESTED, RESOLVED, Runner, SUBAGENT, Session,
    SessionWriter, cut, generation::Limit, piece,
};
use crate::control::Rejection;
use crate::event;
mod terminals;
use terminals::Terminal;

#[derive(Clone, Copy, Serialize)]
struct Work {
    // The first event distinguishes successive runs of the same child session.
    start: usize,
    #[serde(skip_serializing_if = "Option::is_none")]
    turn_id: Option<NonNilUuid>,
}

// Capabilities belong to the association, even while the child is idle.
struct Child {
    parent: SessionId,
    cancel: bool,
    work: Option<Work>,
    // A permission request can be answered before the first state arrives.
    asked_before_state: bool,
    // The last attempt to stop it that the harness got.
    stopping: Option<u64>,
}

// A response that the harness began without a prompt.
struct Parent {
    session: SessionId,
    work: Work,
    // As for a child, or 0 for the cancellation of a prompt that joined it.
    stopping: Option<u64>,
}

struct Question {
    session: SessionId,
    approval: Approval,
    reserved: usize,
}

pub(super) struct Activity {
    writer: SessionWriter,
    changed: watch::Sender<()>,
    harness_id: NonNilUuid,
    log: Log,
    items: HashMap<SessionId, cut::Items>,
    /// What else counts towards the limit: open work and questions.
    held: usize,
    limit: Limit,
    harness: Option<Peer>,
    parent: Option<Parent>,
    children: HashMap<SessionId, Child>,
    terminals: HashMap<(SessionId, TerminalId), Terminal>,
    questions: BTreeMap<usize, Question>,
    stop: AbortHandle,
}

impl cut::Ahead for Activity {
    fn next(&self) -> usize {
        self.log.through() + 1
    }

    fn append(&mut self, name: &'static str, data: &Value) -> bool {
        let data = data.to_string();
        let fits = !self.stop.is_aborted() && self.fits(name.len() + data.len());
        if fits {
            self.push(name, data);
        }
        fits
    }
}

/// Why work ends that told more than the runner takes.
pub const OUTPUT_LIMIT: &str = "output_limit";

fn identifier() -> NonNilUuid {
    Uuid::new_v4().try_into().expect("non-nil v4 UUID")
}

impl Activity {
    fn new(session_id: NonNilUuid, stop: AbortHandle) -> Self {
        Self {
            writer: SessionWriter {
                session_id,
                stream_id: identifier(),
                control_seq: 0,
            },
            changed: watch::Sender::new(()),
            harness_id: identifier(),
            log: Log::default(),
            items: HashMap::new(),
            held: 0,
            limit: Limit::default(),
            parent: None,
            children: HashMap::new(),
            terminals: HashMap::new(),
            harness: None,
            questions: BTreeMap::new(),
            stop,
        }
    }

    pub(super) fn position(&self) -> Value {
        json!({
            "id": self.writer.stream_id,
            "harness_id": self.harness_id,
            "through": self.log.through(),
        })
    }

    pub(super) fn unsaved(&self) -> usize {
        self.log.room()
    }

    pub(super) fn authorize(&self, writer: SessionWriter) -> Result<(), Rejection> {
        if writer.session_id != self.writer.session_id {
            return Err(Rejection::SessionMismatch);
        }
        if writer.stream_id != self.writer.stream_id {
            return Err(Rejection::ExecutionMismatch);
        }
        if writer.control_seq < self.writer.control_seq {
            return Err(Rejection::StaleControl);
        }
        if writer.control_seq > self.writer.control_seq {
            return Err(Rejection::AdoptRequired);
        }
        Ok(())
    }

    pub(super) fn follow(
        &mut self,
        writer: SessionWriter,
        after: usize,
    ) -> Result<watch::Receiver<()>, Rejection> {
        match self.authorize(writer) {
            Ok(()) | Err(Rejection::AdoptRequired) => {}
            Err(reason) => return Err(reason),
        }
        if after < self.log.after() {
            return Err(Rejection::ReplayGap);
        }
        if after > self.log.through() {
            return Err(Rejection::ReplayAhead);
        }
        if self.writer != writer {
            self.writer = writer;
            self.changed.send_replace(());
        }
        Ok(self.changed.subscribe())
    }

    pub(super) fn confirm(&mut self, through: usize) -> Result<(), Rejection> {
        self.log.confirm(through, |_, _| {})
    }

    pub(super) fn next(&self, after: usize) -> Result<Option<&Event>, Rejection> {
        self.log.next(after)
    }

    fn push(&mut self, name: &'static str, data: String) {
        self.log.push(Event {
            name,
            data: Arc::from(data),
        });
        self.changed.send_replace(());
    }

    pub(super) fn asks(&self) -> bool {
        !self.questions.is_empty()
    }

    pub(super) fn active(&self) -> bool {
        self.parent.is_some()
            || self.asks()
            || self.terminals.values().any(|t| t.work.is_some())
            || self.children.values().any(|c| c.work.is_some())
    }

    /// What was sent is only worth remembering while something goes on.
    fn forget_items(&mut self) {
        if !self.active() {
            self.items.clear();
        }
    }

    fn forget_work(&mut self) {
        self.items.clear();
        self.parent = None;
        for ((session, id), terminal) in self.terminals.drain() {
            self.held -= session.0.len() + id.0.len() + terminal.size();
        }
        for (id, child) in self.children.drain() {
            self.held -= id.0.len() + child.parent.0.len();
        }
    }

    /// Stops the harness, whose events nobody follows any more. The next
    /// one resumes its session on a stream of its own.
    pub(super) fn abandon(self) {
        eprintln!("replacing a harness that the Supervisor lost track of");
        self.stop.abort();
    }

    fn end(&mut self, reason: &str) {
        if self.stop.is_aborted() {
            return;
        }
        self.forget_work();
        for (_, question) in std::mem::take(&mut self.questions) {
            self.held -= question.reserved;
            let _ = question.approval.cancel();
        }
        self.push(
            "harness.ended",
            json!({"harness_id":self.harness_id,"reason":reason}).to_string(),
        );
    }

    /// Sends what is long in the data of an event ahead of it, so before
    /// anything uses the number of the event. Returns how the event names it,
    /// or `None` if the harness was ended for it.
    fn ahead(
        &mut self,
        from: &SessionId,
        name: &'static str,
        data: &mut Value,
    ) -> Option<Vec<cut::Ref>> {
        let mut items = self.items.remove(from).unwrap_or_default();
        let bodies = cut::cut(name, data, &mut items, self);
        if !items.is_empty() {
            self.items.insert(from.clone(), items);
        }
        if bodies.is_none() {
            self.overflow();
        }
        bodies
    }

    fn record(
        &mut self,
        from: &SessionId,
        work: Option<Work>,
        name: &'static str,
        data: Value,
        bodies: Vec<cut::Ref>,
    ) -> bool {
        if self.stop.is_aborted() {
            return false;
        }
        #[derive(Serialize)]
        struct Entry<'a> {
            harness_id: NonNilUuid,
            session_id: &'a SessionId,
            #[serde(skip_serializing_if = "Option::is_none")]
            work: Option<Work>,
            data: Value,
            #[serde(skip_serializing_if = "Vec::is_empty")]
            bodies: Vec<cut::Ref>,
        }

        let body = serde_json::to_string(&Entry {
            harness_id: self.harness_id,
            session_id: from,
            work,
            data,
            bodies,
        })
        .expect("encode session event");
        // Outstanding approvals reserve a resolution even after confirmation.
        // One loss record closes the generation if open work takes too much.
        if !self.fits(name.len() + body.len()) {
            return false;
        }
        self.push(name, body);
        true
    }

    fn overflow(&mut self) {
        self.end(OUTPUT_LIMIT);
        self.stop.abort();
    }

    fn fits(&mut self, extra: usize) -> bool {
        if extra > cut::EVENT
            || self.log.bytes() + self.held + extra + 256 > self.limit.bytes as usize
            || self.log.len()
                + self.terminals.len()
                + self.children.len()
                + self.questions.len()
                + 2
                > self.limit.events
        {
            self.overflow();
            return false;
        }
        true
    }

    fn work_of(&self, session: &SessionId) -> Option<Work> {
        let child = self.children.get(session).and_then(|c| c.work);
        let parent = self.parent.as_ref().filter(|p| p.session == *session);
        child.or_else(|| parent.map(|p| p.work))
    }

    /// Records what a session says and does, with the work that it is of.
    pub(super) fn output(&mut self, from: &SessionId, name: &'static str, data: Value) -> bool {
        self.output_with(from, name, data, Vec::new())
    }

    /// Records an event like output. It also names what was sent before.
    fn output_with(
        &mut self,
        from: &SessionId,
        name: &'static str,
        mut data: Value,
        sent: Vec<cut::Ref>,
    ) -> bool {
        let work = self.work_of(from);
        if let Some((text, message)) = piece(name, &data) {
            if message.is_some_and(cut::too_long) {
                self.overflow();
            }
            return cut::said(text, message)
                .all(|data| self.record(from, work, name, data, Vec::new()));
        }
        let Some(mut bodies) = self.ahead(from, name, &mut data) else {
            return false;
        };
        bodies.extend(sent);
        self.record(from, work, name, data, bodies)
    }

    fn child(
        &mut self,
        from: &SessionId,
        update: SubagentUpdate,
        origin: Option<NonNilUuid>,
    ) -> bool {
        if self.stop.is_aborted() {
            return false;
        }
        let id = &update.session_id;
        if self.children.get(id).is_some_and(|c| c.parent != *from) {
            return true;
        }
        let mut data = json!(update);
        let Some(bodies) = self.ahead(from, "subagent.update", &mut data) else {
            return false;
        };
        let start = self.log.through() + 1;
        let turn_id = origin.or_else(|| self.children.get(from)?.work?.turn_id);
        let child = self.children.entry(id.clone()).or_insert_with(|| {
            self.held += id.0.len() + from.0.len();
            Child {
                parent: from.clone(),
                cancel: false,
                work: None,
                asked_before_state: false,
                stopping: None,
            }
        });
        if let Some(capabilities) = update.capabilities.as_opt_ref() {
            child.cancel = capabilities.is_some_and(|c| c.cancel.is_some());
        }
        let idle = matches!(update.state.value(), Some(StateUpdate::Idle(_)));
        if child.work.is_none()
            && matches!(
                update.state.value(),
                Some(StateUpdate::Running(_) | StateUpdate::RequiresAction(_))
            )
        {
            child.work = Some(Work {
                start,
                turn_id: turn_id.filter(|_| !child.asked_before_state),
            });
        }
        let work = child.work;
        if idle {
            self.cancel_questions(id, 0);
            if let Some(child) = self.children.get_mut(id) {
                child.work = None;
                child.asked_before_state = false;
                child.stopping = None;
            }
            self.forget_items();
        }
        self.record(from, work, "subagent.update", data, bodies)
    }

    fn cancel_questions(&mut self, session: &SessionId, since: usize) {
        let requests: Vec<_> = self
            .questions
            .range(since..)
            .filter(|(_, q)| q.session == *session)
            .map(|(&id, _)| id)
            .collect();
        for id in requests {
            self.resolve(id, None);
        }
    }

    pub(super) fn accepts_requests(&self, from: &SessionId, origin: Origin) -> bool {
        match origin {
            Origin::Parent => !self.parent.as_ref().is_some_and(|p| p.stopping.is_some()),
            Origin::Child => self
                .children
                .get(from)
                .is_some_and(|c| c.stopping.is_none()),
            Origin::Prompt | Origin::Untracked => false,
        }
    }

    // ACP cancels a response together with the prompt that has joined it.
    pub(super) fn response_cancelled(&mut self) {
        let Some(parent) = &mut self.parent else {
            return;
        };
        parent.stopping.get_or_insert(0);
        let (session, start) = (parent.session.clone(), parent.work.start);
        self.cancel_questions(&session, start);
    }

    pub(super) fn cancel(
        &mut self,
        start: usize,
        attempt: u64,
        prompting: bool,
    ) -> Result<(), Rejection> {
        if self.cancel_terminal(start, attempt)? {
            return Ok(());
        }
        if let Some(parent) = self.parent.as_mut().filter(|p| p.work.start == start) {
            // ACP would cancel a prompt that has joined the response with it.
            if prompting {
                return Err(Rejection::CancelUnsupported);
            }
            if parent.stopping != Some(attempt) {
                self.harness
                    .as_ref()
                    .ok_or(Rejection::NotActive)?
                    .cancel(&parent.session)
                    .map_err(|_| Rejection::NotActive)?;
                parent.stopping = Some(attempt);
                self.response_cancelled();
            }
            return Ok(());
        }
        let (id, child) = self
            .children
            .iter_mut()
            .find(|(_, c)| c.work.is_some_and(|w| w.start == start))
            .ok_or(Rejection::NotActive)?;
        if child.stopping == Some(attempt) {
            return Ok(());
        }
        if !child.cancel {
            return Err(Rejection::CancelUnsupported);
        }
        let id = id.clone();
        self.harness
            .as_ref()
            .ok_or(Rejection::NotActive)?
            .cancel(&id)
            .map_err(|_| Rejection::NotActive)?;
        child.stopping = Some(attempt);
        self.cancel_questions(&id, 0);
        Ok(())
    }

    pub(super) fn request(
        &mut self,
        session: SessionId,
        mut data: Value,
        approval: Approval,
    ) -> bool {
        if self.stop.is_aborted() {
            let _ = approval.cancel();
            return false;
        }
        if let Some(child) = self.children.get_mut(&session)
            && child.work.is_none()
        {
            child.asked_before_state = true;
        }
        let Some(bodies) = self.ahead(&session, REQUESTED, &mut data) else {
            let _ = approval.cancel();
            return false;
        };
        let id = self.log.through() + 1;
        data["id"] = json!(id.to_string());
        // Even after confirmation the responder retains its options and
        // needs room for its eventual resolution.
        let reserved = 256
            + serde_json::to_string(&(&session, &approval.options))
                .expect("encode approval choices")
                .len();
        self.held += reserved;
        self.questions.insert(
            id,
            Question {
                session: session.clone(),
                approval,
                reserved,
            },
        );
        let work = self.work_of(&session);
        self.record(&session, work, REQUESTED, data, bodies)
    }

    pub(super) fn withdraw_permissions(&mut self) {
        if let Some((&id, _)) = self.questions.iter().find(|(_, q)| q.approval.withdrawn()) {
            self.resolve(id, None);
        }
    }

    pub(super) fn resolve(&mut self, id: usize, option: Option<&str>) {
        let Some(question) = self.questions.get(&id) else {
            return;
        };
        let option = option.filter(|_| !question.approval.withdrawn());
        let choice = option.map(PermissionOptionId::new);
        if choice
            .as_ref()
            .is_some_and(|c| !question.approval.options.contains(c))
        {
            return;
        }
        let question = self.questions.remove(&id).expect("pending question");
        self.held -= question.reserved;
        let outcome = match choice {
            Some(choice) => {
                RequestPermissionOutcome::Selected(SelectedPermissionOutcome::new(choice))
            }
            None => RequestPermissionOutcome::Cancelled,
        };
        let sent = question
            .approval
            .responder
            .respond(RequestPermissionResponse::new(outcome));
        let data = event::resolved(&id.to_string(), option.filter(|_| sent.is_ok()));
        self.output(&question.session, RESOLVED, data);
    }
}

impl Runner {
    pub fn has_activity(&self) -> bool {
        self.session
            .lock()
            .expect("session lock poisoned")
            .activity
            .as_ref()
            .is_some_and(Activity::active)
    }

    pub fn attach(&self) -> Result<AbortRegistration, crate::harness::Failure> {
        let mut session = self.session.lock().expect("session lock poisoned");
        let id = session
            .current
            .as_ref()
            .expect("activated order")
            .execution
            .owner
            .session_id;
        let (stop, registration) = AbortHandle::new_pair();
        if let Some(activity) = &mut session.activity {
            if activity.stop.is_aborted() && activity.log.len() > 0 {
                return Err(crate::harness::Failure::limit());
            }
            activity.harness_id = identifier();
            activity.stop = stop;
        } else {
            session.activity = Some(Activity::new(id, stop));
        }
        Ok(registration)
    }

    pub fn connected(&self, harness: Peer) {
        let mut session = self.session.lock().expect("session lock poisoned");
        session.activity.as_mut().expect("attached harness").harness = Some(harness);
    }

    /// The harness is gone. The reason says why its work ends.
    pub fn detach(&self, reason: &str) {
        let mut session = self.session.lock().expect("session lock poisoned");
        let Session {
            current, activity, ..
        } = &mut *session;
        if let Some(activity) = activity {
            activity.harness = None;
            activity.leave_terminals(current);
            if activity.active() {
                activity.end(reason);
            } else {
                activity.forget_work();
            }
        }
        self.changed.send_replace(());
    }

    // Only autonomous runs need a separate hold. A prompt joining one
    // must not release it until the parent actually reports idle.
    pub fn parent_running(&self, from: &SessionId) -> bool {
        let mut session = self.session.lock().expect("session lock poisoned");
        let Some(a) = &mut session.activity else {
            return true;
        };
        let work = Work {
            start: a.log.through() + 1,
            turn_id: None,
        };
        a.parent = Some(Parent {
            session: from.clone(),
            work,
            stopping: None,
        });
        let data = json!({"capabilities":{"cancel":{}}});
        a.record(from, Some(work), "parent.running", data, Vec::new())
    }

    /// Ends the response that the parent gives by itself, if it gives one.
    /// usage is what the response alone used, if the harness tells.
    pub fn parent_idle(
        &self,
        from: &SessionId,
        reason: Option<&StopReason>,
        usage: Option<Usage>,
    ) -> bool {
        let mut session = self.session.lock().expect("session lock poisoned");
        let Some(a) = &mut session.activity else {
            return true;
        };
        let Some(parent) = a.parent.take() else {
            return true;
        };
        let mut data = reason.map_or_else(|| json!({}), |reason| json!(reason));
        if let Some(usage) = usage {
            data["usage"] = event::usage(usage);
        }
        let Some(bodies) = a.ahead(from, "parent.idle", &mut data) else {
            return false;
        };
        a.forget_items();
        a.record(from, Some(parent.work), "parent.idle", data, bodies)
    }

    pub fn session_update(&self, from: &SessionId, name: &'static str, data: Value) -> bool {
        let mut session = self.session.lock().expect("session lock poisoned");
        let Some(activity) = session.activity.as_mut() else {
            return true;
        };
        activity.output(from, name, data)
    }

    /// Records what changed of a subagent. The harness tells of no tool call
    /// that gave it work, so the turn has an event where its work began.
    pub fn subagent(&self, from: &SessionId, update: SubagentUpdate, foreground: bool) -> bool {
        let mut session = self.session.lock().expect("session lock poisoned");
        let Session {
            current, activity, ..
        } = &mut *session;
        let turn = current.as_mut().filter(|_| foreground);
        let Some(activity) = activity.as_mut() else {
            return true;
        };
        let origin = turn.as_ref().map(|turn| turn.execution.owner.turn_id);
        let id = update.session_id.clone();
        let work = |activity: &Activity| activity.children.get(&id)?.work;
        let before = work(activity);
        let going = activity.child(from, update, origin);
        let began = before.is_none() && work(activity).is_some_and(|work| work.turn_id.is_some());
        if began
            && let Some(turn) = turn.filter(|turn| turn.phase != Phase::Ended && !turn.exhausted)
        {
            turn.report();
            turn.record(SUBAGENT, json!({"id": id}));
            self.changed.send_replace(());
        }
        going
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::turn::{FAILED, generation::FAILURE_BYTES};

    #[test]
    fn terminal_failure_fits_with_the_largest_cursor() {
        let (stop, _) = AbortHandle::new_pair();
        let mut a = Activity::new(identifier(), stop);
        a.log = Log::from(usize::MAX);
        let mut failure = crate::harness::Failure::limit().to_json();
        failure["session_stream"] = a.position();
        assert!(FAILED.len() + failure.to_string().len() <= FAILURE_BYTES as usize);
    }

    #[test]
    fn a_slow_writer_gets_a_bounded_prefix_and_one_loss_record() {
        let parent = SessionId::new("parent");
        for limit in [
            Limit {
                events: 3,
                bytes: 4096,
            },
            Limit {
                events: 100,
                bytes: 640,
            },
        ] {
            let (stop, _) = AbortHandle::new_pair();
            let mut a = Activity::new(identifier(), stop);
            a.limit = limit;
            assert!(a.output(&parent, "message.delta", json!({"text":"one"})));
            a.confirm(1).unwrap();
            assert_eq!(a.log.bytes() + a.held, 0);
            assert!(a.output(&parent, "message.delta", json!({"text":"two"})));
            assert!(a.output(&parent, "message.delta", json!({"text":"three"})));
            assert!(!a.output(&parent, "message.delta", json!({"text":"four".repeat(100)})));
            assert!(a.stop.is_aborted());
            assert!(!a.output(&parent, "message.delta", json!({})));
            assert_eq!(a.log.through(), 4);
            assert!(a.log.bytes() + a.held <= limit.bytes as usize);
            let last = a.next(3).unwrap().unwrap();
            assert_eq!(last.name, "harness.ended");
            assert_eq!(
                serde_json::from_str::<Value>(&last.data).unwrap()["reason"],
                "output_limit"
            );
            assert_eq!(a.confirm(5), Err(Rejection::ReplayAhead));
            a.confirm(4).unwrap();
            assert_eq!(a.log.bytes() + a.held, 0);
        }
    }
}
