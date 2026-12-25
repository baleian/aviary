package driver

import (
	"context"
	"errors"
	"fmt"
	"time"

	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

// An execution and its control sequence can both survive a snapshot
// rewind. Check what the runner still has of the saved history on the very
// stream that goes on from it.
func (c *connection) openRecord(ctx context.Context, d *Driver, r *run, runner *sandbox.Runner, status sandbox.ExecutionStatus, ttl time.Duration) error {
	if status.Execution != r.execution() {
		return fmt.Errorf("%w: different execution", turnrecord.ErrConflict)
	}
	rec := &turnRecorder{
		owner: r, db: d.store, writer: r.follower.id, execution: status.Execution,
		grace: d.config.CancelGrace, interval: checkpointInterval, progressAt: time.Now(),
	}
	if ttl > 0 {
		rec.interval = min(rec.interval, ttl/4)
	}
	read, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	if err := rec.restore(read); err != nil {
		return err
	}
	previous := r.turn.Clock.Replay
	previous.Through = max(previous.Through, rec.saved.RecordedSeq)
	if err := status.CheckReplay(int64(previous.Through)); err != nil {
		return err
	}
	if err := status.CheckReplay(int64(rec.saved.RecordedSeq)); err != nil {
		return err
	}
	rec.observe(status)
	// The runner appends its terminal event and changes state under one lock.
	if rec.target != previous && (previous.Finished || rec.target.Through == previous.Through) {
		return fmt.Errorf("%w: terminal status changed at event %d", turnrecord.ErrConflict, previous.Through)
	}
	rec.repeated = &history{uint64(status.After), status.Digest}
	if err := rec.beginReplay(read); err != nil {
		return err
	}
	if rec.repeated.through == rec.saved.RecordedSeq {
		if err := rec.verified(read); err != nil {
			return err
		}
	}
	c.recording = rec
	c.input = c.input || rec.saved.RecordedSeq != 0
	c.runner = runner
	c.confirmed = store.TurnCheckpoint{}
	c.stream = replay(ctx, runner, status, rec.saved)
	return nil
}

const (
	// confirmBytes is how much of what is saved a runner keeps, so that not
	// every save costs another request.
	confirmBytes = 1 << 20
	// eventBytes is what an event counts beside its name and data. The runner
	// counts the same to hold its harness back.
	eventBytes = 256
)

// confirm has the runner drop what is saved. A runner that cannot be told
// holds its harness back in the end, so it counts as disconnected.
func (c *connection) confirm(ctx context.Context) error {
	rec := c.recording
	saved, told := rec.saved, c.confirmed
	kept := saved.GeneratedBytes - told.GeneratedBytes + eventBytes*int64(saved.RecordedSeq-told.RecordedSeq)
	if rec.repeated != nil || kept < confirmBytes {
		return nil
	}
	if err := c.runner.Confirm(ctx, rec.execution, int64(saved.RecordedSeq)); err != nil {
		return err
	}
	c.confirmed = saved
	return nil
}

// A stopping Runner still owes a terminal event after replay catches up.
func (r *turnRecorder) observe(status sandbox.ExecutionStatus) {
	r.target = store.ReplayTarget{Through: uint64(status.Through), Finished: status.State == sandbox.Finished}
	r.stopping = status.State == sandbox.Stopping
}

// Don't republish replayed events. Continue from the database copy, which
// also contains answers accepted independently of runner events.
func (r *turnRecorder) verify(ctx context.Context, event sandbox.Event) error {
	h := r.repeated
	if event.Seq != h.through+1 {
		return fmt.Errorf("%w: event %d after %d", turnrecord.ErrConflict, event.Seq, h.through)
	}
	h.through, h.digest = event.Seq, h.digest.Extend(event)
	if h.through < r.saved.RecordedSeq {
		return nil
	}
	return r.verified(ctx)
}

func (r *turnRecorder) verified(ctx context.Context) error {
	if r.repeated.digest != r.saved.Digest {
		return fmt.Errorf("%w: different history through event %d", turnrecord.ErrConflict, r.saved.RecordedSeq)
	}
	r.repeated = nil
	// When there is no suffix, no new checkpoint can release the deadline.
	if r.saved.RecordedSeq == r.target.Through && r.owner.turn.Clock.Replay.Through != 0 {
		write, cancel := context.WithTimeout(ctx, storeTimeout)
		defer cancel()
		return r.completeReplay(write)
	}
	return nil
}

// Completing an already saved prefix has no event batch to rebase. Reuse
// its verification once if new answers explain the entire revision change.
func (r *turnRecorder) completeReplay(ctx context.Context) error {
	err := r.completeVerified(ctx, r.saved)
	if !errors.Is(err, store.ErrChanged) {
		return err
	}
	input, err := r.db.ReadTurnInput(ctx, r.saved, r.execution.ExecutionID)
	if err != nil {
		return err
	}
	clock := input.Clock
	previous := r.owner.turn.Clock
	if clock.Cancelled != nil || clock.StopControlSeq != 0 || clock.Replay != r.target ||
		clock.Deadline == nil || previous.Deadline == nil || !clock.Deadline.Equal(*previous.Deadline) ||
		due(time.Now(), *clock.Deadline) {
		return store.ErrChanged
	}
	if err := r.mergeNewAnswers(input); err != nil {
		return err
	}
	r.owner.turn.Clock = clock
	return r.completeVerified(ctx, input.Checkpoint)
}

func (r *turnRecorder) completeVerified(ctx context.Context, from store.TurnCheckpoint) error {
	next, deadline, err := r.db.CompleteTurnReplay(ctx, from, r.stopping)
	if err != nil {
		return err
	}
	r.saved, r.owner.turn.Checkpoint = next, next
	r.owner.turn.Clock.Replay, r.owner.turn.Clock.Deadline = store.ReplayTarget{}, deadline
	return nil
}

func (r *turnRecorder) caughtUp() bool {
	return r.err == nil && r.repeated == nil && r.current.through >= r.target.Through
}

// Recovery covers the whole advertised range, including verification of an
// already stored prefix. Retrying the same range doesn't move its deadline.
func (r *turnRecorder) beginReplay(ctx context.Context) error {
	c := &r.owner.turn.Clock
	if r.target.Through == r.saved.RecordedSeq && c.Waiting == nil {
		return nil
	}
	var deadline *time.Time
	if c.Waiting != nil && c.Cancelled == nil && c.Deadline == nil {
		until := r.progressAt.Add(r.grace).Truncate(time.Microsecond)
		deadline = &until
	}
	if c.Replay == r.target && deadline == nil {
		return nil
	}
	next, err := r.db.BeginTurnReplay(ctx, r.saved, r.target, deadline)
	if err != nil {
		return err
	}
	r.saved, r.owner.turn.Checkpoint = next, next
	c.Replay = r.target
	if deadline != nil {
		c.Deadline = deadline
	}
	return nil
}

func (r *turnRecorder) afterSave(ctx context.Context, b boundary) error {
	r.owner.turn.Checkpoint = r.saved
	if b.request != nil {
		r.requestsChanged = true
	}
	c := &r.owner.turn.Clock
	if b.start {
		c.Started = true
	}
	completed := c.Replay.Through != 0 && r.saved.RecordedSeq >= c.Replay.Through
	if b.request != nil || completed && c.Deadline != nil {
		clock, err := r.db.TurnClock(ctx, r.execution.Owner.TurnID, r.writer)
		if err != nil {
			return err
		}
		*c = clock
	} else if completed {
		c.Replay = store.ReplayTarget{}
	}
	return nil
}
