//! Supervisor commands for a particular turn and its reserved execution.

use axum::http::StatusCode;
use serde::{Deserialize, Serialize, Serializer};
use serde_json::value::RawValue;
use sha2::{Digest, Sha256};
use uuid::NonNilUuid;

use crate::turn::{Answered, Start, request_number};

#[derive(Clone, Copy, Debug, PartialEq, Eq, Deserialize, Serialize)]
#[serde(deny_unknown_fields)]
pub struct Owner {
    pub session_id: NonNilUuid,
    pub turn_seq: i32,
    pub turn_id: NonNilUuid,
    /// The revision at which this writer took over, fixed for its tenure.
    pub control_seq: i64,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Deserialize, Serialize)]
#[serde(deny_unknown_fields)]
pub struct Execution {
    pub owner: Owner,
    pub execution_id: NonNilUuid,
}

/// Independent of the prompt writer. The stream survives prompt changes,
/// but a new Runner (including a files-only restore) has a different ID.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Deserialize, Serialize)]
#[serde(deny_unknown_fields)]
pub struct SessionWriter {
    pub session_id: NonNilUuid,
    pub stream_id: NonNilUuid,
    pub control_seq: i64,
}

#[derive(Deserialize)]
#[serde(rename_all = "snake_case", deny_unknown_fields)]
pub enum Command {
    SessionEvents {
        writer: SessionWriter,
        after: usize,
    },
    ConfirmSession {
        writer: SessionWriter,
        through: usize,
    },
    StopWork {
        writer: SessionWriter,
        work: usize,
        // Repeated with the command until it is confirmed. Another one means
        // that a person asked again.
        attempt: u64,
    },
    AnswerSessionApproval {
        writer: SessionWriter,
        request: String,
        option_id: String,
    },
    Prepare {
        owner: Owner,
        input: Box<Input>,
        /// The Supervisor follows no stream of the session: what a harness
        /// still does is unknown to it, and must not go on beside the turn.
        #[serde(default)]
        fresh: bool,
    },
    Activate(Execution),
    Inspect(Execution),
    Adopt(Execution),
    /// Tells the harness to stop, and ends it if the turn has not ended by
    /// then.
    Stop {
        execution: Execution,
        kill_after_milliseconds: u64,
    },
    /// Tells that the events through a position are saved.
    Confirm {
        execution: Execution,
        through: i64,
    },
    /// Tells that the turns of the session before `turn_seq` have all ended,
    /// and stops what still runs of them, as when the sandbox comes back from
    /// a snapshot. Any Supervisor may send it: what has ended stays so.
    StopEarlier {
        session_id: NonNilUuid,
        turn_seq: i32,
        kill_after_milliseconds: u64,
    },
    AnswerApproval {
        execution: Execution,
        request: String,
        option_id: String,
    },
    AnswerSurface {
        execution: Execution,
        request: String,
        reply: Answered,
    },
    Events {
        execution: Execution,
        after: i64,
    },
}

impl Command {
    pub fn parse(body: &[u8]) -> Result<Self, Rejection> {
        let command: Self = serde_json::from_slice(body).map_err(|_| Rejection::InvalidRequest)?;
        let owner = match &command {
            Self::AnswerSessionApproval {
                request, option_id, ..
            } if request_number(request).is_none() || option_id.is_empty() => {
                return Err(Rejection::InvalidRequest);
            }
            Self::StopWork { work: 0, .. } | Self::StopWork { attempt: 0, .. } => {
                return Err(Rejection::InvalidRequest);
            }
            Self::StopWork { writer, .. }
            | Self::SessionEvents { writer, .. }
            | Self::ConfirmSession { writer, .. }
            | Self::AnswerSessionApproval { writer, .. } => {
                return if writer.control_seq > 0 {
                    Ok(command)
                } else {
                    Err(Rejection::InvalidRequest)
                };
            }
            Self::StopEarlier { turn_seq, .. } => {
                return if *turn_seq > 0 {
                    Ok(command)
                } else {
                    Err(Rejection::InvalidRequest)
                };
            }
            Self::Prepare { owner, .. } => owner,
            Self::AnswerApproval {
                request, option_id, ..
            } if request_number(request).is_none() || option_id.is_empty() => {
                return Err(Rejection::InvalidRequest);
            }
            Self::AnswerSurface { request, .. } if request_number(request).is_none() => {
                return Err(Rejection::InvalidRequest);
            }
            Self::Events {
                after: position, ..
            }
            | Self::Confirm {
                through: position, ..
            } if *position < 0 => return Err(Rejection::InvalidRequest),
            Self::Activate(target)
            | Self::Inspect(target)
            | Self::Adopt(target)
            | Self::Stop {
                execution: target, ..
            }
            | Self::Confirm {
                execution: target, ..
            }
            | Self::AnswerApproval {
                execution: target, ..
            }
            | Self::AnswerSurface {
                execution: target, ..
            }
            | Self::Events {
                execution: target, ..
            } => &target.owner,
        };
        if owner.turn_seq <= 0 || owner.control_seq <= 0 {
            return Err(Rejection::InvalidRequest);
        }
        Ok(command)
    }
}

pub struct Input {
    pub start: Start,
    pub fingerprint: [u8; 32],
}

impl Input {
    pub fn check_retry(&self, reserved: &[u8; 32]) -> Result<(), Rejection> {
        if self.fingerprint != *reserved {
            return Err(Rejection::InputConflict);
        }
        Ok(())
    }
}

impl<'de> Deserialize<'de> for Input {
    fn deserialize<D: serde::Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        let raw = <&RawValue>::deserialize(deserializer)?.get();
        // Start drops unknown fields. They still count when comparing retries.
        let start: Start = serde_json::from_str(raw).map_err(serde::de::Error::custom)?;
        if !start.output_limit.valid() {
            return Err(serde::de::Error::custom(
                "output limit leaves no room for termination",
            ));
        }
        Ok(Self {
            start,
            fingerprint: Sha256::digest(raw.as_bytes()).into(),
        })
    }
}

#[derive(Serialize)]
#[serde(rename_all = "snake_case")]
pub enum State {
    Prepared,
    Active,
    Stopping,
    Finished,
    Aborted,
}

#[derive(Clone, Copy, Default, Serialize)]
pub struct Rate {
    pub events: u64,
    pub bytes: u64,
}

#[derive(Default, Serialize)]
pub struct Generation {
    pub bytes: u64,
    pub last_second: Rate,
    pub peak: Rate,
}

#[derive(Serialize)]
pub struct Status {
    pub execution: Execution,
    pub state: State,
    /// Events in (after, through] are available for replay.
    pub after: i64,
    /// Tells the history through `after` from another.
    #[serde(serialize_with = "hexadecimal")]
    pub digest: [u8; 32],
    pub through: i64,
    pub generation: Generation,
    /// How long an active turn has gone without progress, not counting the
    /// time that a person was asked or that the sandbox slept.
    pub stalled_milliseconds: u64,
    pub waiting: Vec<String>,
}

fn hexadecimal<S: Serializer>(digest: &[u8; 32], to: S) -> Result<S::Ok, S::Error> {
    let digits: String = digest.iter().map(|byte| format!("{byte:02x}")).collect();
    to.serialize_str(&digits)
}

impl Status {
    pub fn check_replay(&self, after: i64) -> Result<(), Rejection> {
        if after < 0 {
            return Err(Rejection::InvalidRequest);
        }
        if matches!(self.state, State::Prepared | State::Aborted) {
            return Err(Rejection::NotActive);
        }
        if after < self.after {
            return Err(Rejection::ReplayGap);
        }
        if after > self.through {
            return Err(Rejection::ReplayAhead);
        }
        Ok(())
    }
}

#[derive(Debug, PartialEq, Eq, Serialize)]
#[serde(tag = "reason", rename_all = "snake_case")]
pub enum Rejection {
    InvalidRequest,
    ExecutionMissing,
    SessionMismatch,
    StaleTurn,
    TurnConflict,
    StaleControl,
    AdoptRequired,
    ExecutionMismatch,
    InputConflict,
    Busy { current: Execution },
    Aborted,
    NotActive,
    CancelUnsupported,
    ReplayGap,
    ReplayAhead,
}

impl Rejection {
    pub fn status(&self) -> StatusCode {
        match self {
            Self::InvalidRequest => StatusCode::BAD_REQUEST,
            Self::ExecutionMissing => StatusCode::NOT_FOUND,
            _ => StatusCode::CONFLICT,
        }
    }
}

#[cfg(test)]
mod tests;
