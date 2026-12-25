//! Numbered events that wait for the Supervisor to save them.

use std::collections::VecDeque;

use super::Event;
use crate::control::Rejection;

/// What an event takes beside its name and data, about. With it, a limit on
/// the room of the events also limits how many there are.
const EVENT: usize = 256;

#[derive(Default)]
pub(super) struct Log {
    /// How many events the Supervisor has confirmed, which are dropped.
    after: usize,
    events: VecDeque<Event>,
    bytes: usize,
}

impl Log {
    pub fn after(&self) -> usize {
        self.after
    }

    pub fn through(&self) -> usize {
        self.after + self.events.len()
    }

    pub fn len(&self) -> usize {
        self.events.len()
    }

    /// The names and the data of the events.
    pub fn bytes(&self) -> usize {
        self.bytes
    }

    /// How much room the events take.
    pub fn room(&self) -> usize {
        self.bytes + EVENT * self.events.len()
    }

    pub fn push(&mut self, event: Event) {
        self.bytes += event.size();
        self.events.push_back(event);
    }

    /// The event that follows the position, if there is one yet.
    pub fn next(&self, after: usize) -> Result<Option<&Event>, Rejection> {
        let index = after.checked_sub(self.after).ok_or(Rejection::ReplayGap)?;
        Ok(self.events.get(index))
    }

    /// Takes back the events after a position, which nobody has read.
    pub fn truncate(&mut self, through: usize) {
        while self.through() > through {
            self.bytes -= self.events.pop_back().expect("a later event").size();
        }
    }

    /// Drops the events through a position, which are saved. Each goes to
    /// `dropped` with its number.
    pub fn confirm(
        &mut self,
        through: usize,
        mut dropped: impl FnMut(usize, &Event),
    ) -> Result<(), Rejection> {
        if through > self.through() {
            return Err(Rejection::ReplayAhead);
        }
        while self.after < through {
            let event = self.events.pop_front().expect("confirmed event");
            self.bytes -= event.size();
            self.after += 1;
            dropped(self.after, &event);
        }
        Ok(())
    }
}

#[cfg(test)]
impl From<usize> for Log {
    /// An empty log that goes on after a position.
    fn from(after: usize) -> Self {
        Self {
            after,
            ..Self::default()
        }
    }
}
