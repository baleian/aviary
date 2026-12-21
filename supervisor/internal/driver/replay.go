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
// rewind. Check the prefix on the very stream that supplies the suffix.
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
	if err := status.CheckReplay(0); err != nil {
		return err
	}
	rec.observe(status)
	// The runner appends its terminal event and changes state under one lock.
	if rec.target != previous && (previous.Finished || rec.target.Through == previous.Through) {
		return fmt.Errorf("%w: terminal status changed at event %d", turnrecord.ErrConflict, previous.Through)
	}
	if rec.saved.RecordedSeq != 0 {
		rec.prefix = &assembly{record: rec.current.record.Replay()}
	}
	if err := rec.beginReplay(read); err != nil {
		return err
	}
	c.recording = rec
	c.input = c.input || rec.saved.RecordedSeq != 0
	c.runner = runner
	c.stream = replay(ctx, runner, status.Execution)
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
	a := r.prefix
	if _, err := a.add(event); err != nil {
		return fmt.Errorf("%w: replay event %d: %w", turnrecord.ErrConflict, event.Seq, err)
	}
	if a.through < r.saved.RecordedSeq {
		return nil
	}
	if a.digest != r.saved.Digest || a.generatedBytes != r.saved.GeneratedBytes ||
		a.output != r.saved.LastOutputSeq || a.started != r.current.started {
		return fmt.Errorf("%w: different history through event %d", turnrecord.ErrConflict, a.through)
	}
	if err := r.current.record.CheckReplay(a.record); err != nil {
		return err
	}
	r.current.record.ReleaseSavedText()
	r.prefix = nil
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
	return r.err == nil && r.prefix == nil && r.current.through >= r.target.Through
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
