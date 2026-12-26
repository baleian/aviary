//! A reservation and the execution it starts share the session lock with
//! command delivery, event publication and ownership changes.

use std::cmp::Ordering;
use std::sync::Arc;
use std::time::Duration;

use uuid::{NonNilUuid, Uuid};

use super::{Events, Phase, Runner, Session, Source, Start, Told, Turn, request_number};
use crate::control::{Command, Execution, Input, Owner, Rejection, State, Status};

pub enum Outcome {
    Status(Status),
    Accepted,
    Events(Events),
}

pub(super) struct Reservation {
    execution: Execution,
    fingerprint: [u8; 32],
    // Revocation drops the input but keeps the identity until a later turn.
    start: Option<Box<Start>>,
}

/// A later turn can encounter a restored execution. Keep the highest
/// prepare across its cleanup, without retaining a second input.
pub(super) struct Blocked {
    owner: Owner,
    fingerprint: [u8; 32],
}

impl Reservation {
    fn status(&self) -> Status {
        Status {
            execution: self.execution,
            state: if self.start.is_some() {
                State::Prepared
            } else {
                State::Aborted
            },
            after: 0,
            digest: [0; 32],
            through: 0,
            generation: Default::default(),
            stalled_milliseconds: 0,
            waiting: Vec::new(),
        }
    }
}

impl Turn {
    fn progress(&self) -> Status {
        let state = match self.phase {
            Phase::Starting | Phase::Running => State::Active,
            Phase::Stopping => State::Stopping,
            Phase::Ended => State::Finished,
        };
        let stalled = match state {
            State::Active => self.stalled.as_millis() as u64,
            _ => 0,
        };
        Status {
            execution: self.execution,
            state,
            after: self.log.after() as i64,
            digest: self.digest,
            through: self.log.through() as i64,
            generation: self.generated.read(self.phase == Phase::Ended),
            stalled_milliseconds: stalled,
            waiting: Vec::new(),
        }
    }

    fn status(&self) -> Status {
        let mut status = self.progress();
        if self.phase == Phase::Running {
            let mut waiting: Vec<_> = self.approvals.keys().copied().collect();
            if let Some(call) = &self.waiting {
                let at = waiting.partition_point(|id| *id < call.request);
                waiting.insert(at, call.request);
            }
            status.waiting = waiting.into_iter().map(|id| id.to_string()).collect();
        }
        status
    }
}

enum Preparation {
    Retry,
    NewWriter,
    LaterTurn,
}

impl Owner {
    fn precedes(self, session_id: NonNilUuid, turn_seq: i32) -> Result<bool, Rejection> {
        if self.session_id != session_id {
            return Err(Rejection::SessionMismatch);
        }
        Ok(self.turn_seq < turn_seq)
    }

    fn compare_turn(self, current: Owner) -> Result<Ordering, Rejection> {
        if self.session_id != current.session_id {
            return Err(Rejection::SessionMismatch);
        }
        if (self.turn_seq == current.turn_seq) != (self.turn_id == current.turn_id) {
            return Err(Rejection::TurnConflict);
        }
        Ok(self.turn_seq.cmp(&current.turn_seq))
    }

    fn preparation(
        self,
        previous: Owner,
        input: &Input,
        fingerprint: &[u8; 32],
    ) -> Result<Preparation, Rejection> {
        match self.compare_turn(previous)? {
            Ordering::Less => return Err(Rejection::StaleTurn),
            Ordering::Greater => return Ok(Preparation::LaterTurn),
            Ordering::Equal => {}
        }
        match self.control_seq.cmp(&previous.control_seq) {
            Ordering::Less => Err(Rejection::StaleControl),
            Ordering::Greater => Ok(Preparation::NewWriter),
            Ordering::Equal => {
                input.check_retry(fingerprint)?;
                Ok(Preparation::Retry)
            }
        }
    }
}

enum Target<'a> {
    Pending(&'a mut Reservation),
    Current(&'a mut Turn),
}

impl Target<'_> {
    fn status(&self) -> Status {
        match self {
            Self::Pending(reservation) => reservation.status(),
            Self::Current(turn) => turn.status(),
        }
    }

    fn answer(self, told: Told) -> Result<Outcome, Rejection> {
        let Self::Current(turn) = self else {
            return Err(Rejection::NotActive);
        };
        turn.tell(told);
        Ok(Outcome::Accepted)
    }
}

impl Session {
    fn prepare(&mut self, owner: Owner, input: Input) -> Result<Status, Rejection> {
        if let Some(blocked) = &self.blocked {
            owner.preparation(blocked.owner, &input, &blocked.fingerprint)?;
        }
        let mut busy = None;
        if let Some(pending) = &self.pending {
            let current = pending.execution;
            match owner.preparation(current.owner, &input, &pending.fingerprint)? {
                Preparation::Retry => return Ok(pending.status()),
                Preparation::NewWriter if pending.start.is_none() => {
                    return Err(Rejection::Aborted);
                }
                Preparation::LaterTurn if pending.start.is_some() => busy = Some(current),
                _ => {}
            }
        }
        if let Some(turn) = &self.current {
            let current = turn.execution;
            match owner.preparation(current.owner, &input, &turn.fingerprint)? {
                Preparation::Retry => return Ok(turn.status()),
                Preparation::NewWriter => return Err(Rejection::AdoptRequired),
                Preparation::LaterTurn if turn.phase != Phase::Ended => busy = Some(current),
                Preparation::LaterTurn => {}
            }
        }
        let Input { start, fingerprint } = input;
        if let Some(current) = busy {
            self.blocked = Some(Blocked { owner, fingerprint });
            return Err(Rejection::Busy { current });
        }
        self.blocked = None;
        let execution = Execution {
            owner,
            execution_id: Uuid::new_v4().try_into().expect("non-nil v4 UUID"),
        };
        Ok(self
            .pending
            .insert(Reservation {
                execution,
                fingerprint,
                start: Some(Box::new(start)),
            })
            .status())
    }

    /// The previous turn remains readable while its successor is prepared.
    fn target(&mut self, asked: Execution, adopt: bool) -> Result<Target<'_>, Rejection> {
        let mut missing = Rejection::ExecutionMissing;
        if let Some(pending) = &mut self.pending {
            match asked.owner.compare_turn(pending.execution.owner)? {
                Ordering::Equal => {
                    pending.execution.authorize(asked, adopt)?;
                    return Ok(Target::Pending(pending));
                }
                Ordering::Greater => return Err(Rejection::ExecutionMissing),
                Ordering::Less if adopt => return Err(Rejection::StaleTurn),
                Ordering::Less => missing = Rejection::StaleTurn,
            }
        }
        let Some(turn) = self.current.as_mut() else {
            return Err(missing);
        };
        let current = &mut turn.execution;
        match asked.owner.compare_turn(current.owner)? {
            Ordering::Less => return Err(Rejection::StaleTurn),
            Ordering::Greater => return Err(missing),
            Ordering::Equal => {}
        }
        current.authorize(asked, adopt)?;
        Ok(Target::Current(turn))
    }
}

impl Execution {
    fn check_writer(self, owner: Owner) -> Result<(), Rejection> {
        match owner.control_seq.cmp(&self.owner.control_seq) {
            Ordering::Less => Err(Rejection::StaleControl),
            Ordering::Greater => Err(Rejection::AdoptRequired),
            Ordering::Equal => Ok(()),
        }
    }

    fn authorize(&mut self, asked: Execution, adopt: bool) -> Result<(), Rejection> {
        if self.execution_id != asked.execution_id {
            return Err(Rejection::ExecutionMismatch);
        }
        if adopt && asked.owner.control_seq > self.owner.control_seq {
            self.owner.control_seq = asked.owner.control_seq;
        }
        self.check_writer(asked.owner)
    }
}

impl Runner {
    fn stop(self: &Arc<Self>, turn: &mut Turn, kill_after_milliseconds: u64) {
        turn.tell(Told::Stop);
        if turn.phase == Phase::Stopping {
            let after = Duration::from_millis(kill_after_milliseconds);
            self.end_unless_stopped(turn.execution.execution_id, after);
        }
    }

    pub fn control(self: &Arc<Self>, command: Command) -> Result<Outcome, Rejection> {
        let mut session = self.session.lock().expect("session lock poisoned");
        // Whatever is confirmed or replaced can make room. The reader looks
        // once this has the lock no more.
        self.reader.wake();
        let blocked = session.blocked.is_some();
        let status = match command {
            Command::SessionEvents { writer, after } => {
                let activity = session
                    .activity
                    .as_mut()
                    .ok_or(Rejection::ExecutionMissing)?;
                let changed = activity.follow(writer, after)?;
                return Ok(Outcome::Events(Events {
                    runner: Arc::clone(self),
                    source: Source::Session(writer),
                    changed,
                    after,
                }));
            }
            Command::ConfirmSession { writer, through } => {
                let activity = session
                    .activity
                    .as_mut()
                    .ok_or(Rejection::ExecutionMissing)?;
                activity.authorize(writer)?;
                activity.confirm(through)?;
                return Ok(Outcome::Accepted);
            }
            Command::StopWork {
                writer,
                work,
                attempt,
            } => {
                let prompting = session
                    .current
                    .as_ref()
                    .is_some_and(|turn| turn.phase != Phase::Ended);
                let activity = session
                    .activity
                    .as_mut()
                    .ok_or(Rejection::ExecutionMissing)?;
                activity.authorize(writer)?;
                activity.cancel(work, attempt, prompting)?;
                return Ok(Outcome::Accepted);
            }
            Command::AnswerSessionApproval {
                writer,
                request,
                option_id,
            } => {
                let activity = session
                    .activity
                    .as_mut()
                    .ok_or(Rejection::ExecutionMissing)?;
                activity.authorize(writer)?;
                let id = request_number(&request)
                    .and_then(|n| usize::try_from(n).ok())
                    .ok_or(Rejection::InvalidRequest)?;
                activity.resolve(id, Some(&option_id));
                return Ok(Outcome::Accepted);
            }
            Command::Prepare {
                owner,
                input,
                fresh,
            } => {
                let status = session.prepare(owner, *input)?;
                if fresh
                    && matches!(status.state, State::Prepared)
                    && let Some(activity) = session.activity.take()
                {
                    activity.abandon();
                }
                status
            }
            Command::Activate(execution) => match session.target(execution, false)? {
                Target::Current(turn) => turn.status(),
                Target::Pending(pending) if blocked && pending.start.is_some() => {
                    return Err(Rejection::StaleTurn);
                }
                Target::Pending(pending) => {
                    let start = pending.start.take().ok_or(Rejection::Aborted)?;
                    let input = Input {
                        start: *start,
                        fingerprint: pending.fingerprint,
                    };
                    session.pending = None;
                    self.begin(&mut session, execution, input).status()
                }
            },
            Command::Inspect(execution) => session.target(execution, false)?.status(),
            Command::Adopt(execution) => {
                let status = session.target(execution, true)?.status();
                self.changed.send_replace(());
                status
            }
            Command::Stop {
                execution,
                kill_after_milliseconds,
            } => {
                let mut target = session.target(execution, false)?;
                match &mut target {
                    Target::Pending(pending) => pending.start = None,
                    Target::Current(turn) => self.stop(turn, kill_after_milliseconds),
                }
                target.status()
            }
            Command::Confirm { execution, through } => {
                let Target::Current(turn) = session.target(execution, false)? else {
                    return Err(Rejection::NotActive);
                };
                turn.confirm(through as usize)?;
                return Ok(Outcome::Accepted);
            }
            Command::StopEarlier {
                session_id,
                turn_seq,
                kill_after_milliseconds,
            } => {
                if let Some(pending) = &mut session.pending
                    && pending.execution.owner.precedes(session_id, turn_seq)?
                {
                    pending.start = None;
                }
                if let Some(turn) = &mut session.current
                    && turn.execution.owner.precedes(session_id, turn_seq)?
                {
                    // Nobody records the rest, so the next turn tells how far
                    // the harness had this one.
                    if matches!(turn.phase, Phase::Starting | Phase::Running) {
                        turn.left = Some(turn.before());
                    }
                    self.stop(turn, kill_after_milliseconds);
                }
                return Ok(Outcome::Accepted);
            }
            Command::AnswerApproval {
                execution,
                request,
                option_id,
            } => {
                return session
                    .target(execution, false)?
                    .answer(Told::Approval { request, option_id });
            }
            Command::AnswerSurface {
                execution,
                request,
                reply,
            } => {
                return session.target(execution, false)?.answer(Told::Surface {
                    request,
                    answer: reply,
                });
            }
            Command::Events { execution, after } => {
                let Target::Current(turn) = session.target(execution, false)? else {
                    return Err(Rejection::NotActive);
                };
                turn.progress().check_replay(after)?;
                return Ok(Outcome::Events(self.stream(turn, after as usize)));
            }
        };
        Ok(Outcome::Status(status))
    }
}
