package driver

import (
	"context"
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
		if err := rec.verified(); err != nil {
			return err
		}
	}
	c.recording = rec
	c.input = c.input || rec.saved.RecordedSeq != 0
	c.runner = runner
	c.confirmed = store.TurnCheckpoint{}
	c.stream = replay(ctx, runner, status, rec.saved)
	c.stallsAt = d.stallsAt(status.Stalled)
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
func (r *turnRecorder) verify(event sandbox.Event) error {
	h := r.repeated
	if event.Seq != h.through+1 {
		return fmt.Errorf("%w: event %d after %d", turnrecord.ErrConflict, event.Seq, h.through)
	}
	h.through, h.digest = event.Seq, h.digest.Extend(event)
	if h.through < r.saved.RecordedSeq {
		return nil
	}
	return r.verified()
}

func (r *turnRecorder) verified() error {
	if r.repeated.digest != r.saved.Digest {
		return fmt.Errorf("%w: different history through event %d", turnrecord.ErrConflict, r.saved.RecordedSeq)
	}
	r.repeated = nil
	return nil
}

func (r *turnRecorder) caughtUp() bool {
	return r.err == nil && r.repeated == nil && r.current.through >= r.target.Through
}

// Keep the advertised range, so that whoever retries reads all of it before
// anything else.
func (r *turnRecorder) beginReplay(ctx context.Context) error {
	c := &r.owner.turn.Clock
	if r.target.Through == r.saved.RecordedSeq || c.Replay == r.target {
		return nil
	}
	next, err := r.db.BeginTurnReplay(ctx, r.saved, r.target)
	if err != nil {
		return err
	}
	r.saved, r.owner.turn.Checkpoint = next, next
	c.Replay = r.target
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
	if b.request != nil {
		clock, err := r.db.TurnClock(ctx, r.execution.Owner.TurnID, r.writer)
		if err != nil {
			return err
		}
		*c = clock
	} else if r.saved.RecordedSeq >= c.Replay.Through {
		c.Replay = store.ReplayTarget{}
	}
	return nil
}
