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

// A parked follower needs only the open requests to decide whether to wake.
// A connected one must first verify the history on its own stream.
func (d *Driver) handleInput(ctx context.Context, r *run, c *connection) error {
	rec := c.recording
	if r.givenUp != nil || r.turn.Checkpoint.WriterID != r.follower.id {
		return store.ErrChanged
	}
	if c.runner != nil && (rec == nil || !rec.caughtUp() || rec.execution != r.execution()) {
		return store.ErrChanged
	}
	read, done := context.WithTimeout(ctx, storeTimeout)
	defer done()
	readAt := time.Now()
	input, err := d.store.ReadTurnInput(read, r.turn.Checkpoint, r.turn.ExecutionID)
	if err != nil {
		return err
	}
	r.turn.Clock, r.turn.Checkpoint = input.Clock, input.Checkpoint
	c.sleepExpiry = time.Time{}
	if r.cancelled() {
		c.parked = false
		return nil
	}
	if input.Clock.Replay.Through != 0 {
		return store.ErrChanged
	}
	if rec != nil {
		if _, err := rec.current.record.MergeAnswers(input.Requests); err != nil {
			return err
		}
		rec.saved = input.Checkpoint
		rec.requestsChanged = false
		if rec.stopping {
			return d.boundRunnerWait(read, r, c)
		}
	}
	asked := r.classify(input.Requests)
	r.waitOnSurface(asked.surface, c.parked)
	if r.awaiting != awaitingUser {
		c.parked = false
	}
	// MaxTurn can be paused by a different question. Start the absolute
	// confirmation deadline before even attempting to wake the sandbox.
	if r.awaiting == awaitingRunner {
		if err := d.boundRunnerWait(read, r, c); err != nil {
			return err
		}
		// Release signals an input check. If the reserving Supervisor
		// disappears, recheck at expiry even when the stream stays open.
		if input.SleepRemaining > 0 {
			c.sleepExpiry = readAt.Add(input.SleepRemaining)
			c.parked = c.runner == nil
			return nil
		}
	}
	if c.runner == nil || len(asked.pending) == 0 && !r.sleepDue(d.config) {
		return nil
	}
	// A lost control reply does not invalidate the event stream. Check
	// for a queued resolution before one prompt retry, then let the sweep
	// pick up any answer still unconfirmed.
	for range 2 {
		ready, err := d.checkRequests(ctx, r, c, input.Requests)
		if err == nil && ready {
			err = d.actOnInput(ctx, r, c, asked.pending)
		}
		if !errors.Is(err, sandbox.ErrControlUnavailable) {
			return err
		}
		if len(asked.pending) == 0 {
			// Defer the failed pre-sleep inspection until the next check.
			r.surface = time.Now()
			break
		}
	}
	return nil
}

func (d *Driver) boundRunnerWait(ctx context.Context, r *run, c *connection) error {
	r.surface = time.Time{}
	r.awaiting = awaitingRunner
	if r.turn.Clock.Waiting == nil || r.turn.Clock.Deadline != nil {
		return nil
	}
	until := time.Now().Add(d.config.CancelGrace).Truncate(time.Microsecond)
	write, done := context.WithTimeout(ctx, storeTimeout)
	defer done()
	next, err := d.store.SetRecoveryDeadline(write, r.turn.Checkpoint, &until)
	if err != nil {
		return err
	}
	r.turn.Checkpoint, r.turn.Clock.Deadline = next, &until
	if c.recording != nil {
		c.recording.saved = next
	}
	return nil
}

// A resolution can already be queued on SSE. If Inspect sees a newer
// position, verify it before delivering an answer or suspending the actor.
func (d *Driver) checkRequests(ctx context.Context, r *run, c *connection, open []turnrecord.Request) (bool, error) {
	var status sandbox.ExecutionStatus
	err := d.command(ctx, r, func(cmd context.Context, state *run) error {
		var err error
		status, err = c.runner.Inspect(cmd, state.execution())
		return err
	})
	if err != nil {
		return false, err
	}
	rec := c.recording
	if err := status.CheckReplay(int64(rec.current.through)); err != nil {
		return false, err
	}
	rec.observe(status)
	if rec.target.Through > rec.current.through {
		rec.progressAt = time.Now()
		c.input = true
		write, done := context.WithTimeout(ctx, storeTimeout)
		defer done()
		return false, rec.beginReplay(write)
	}
	if rec.stopping {
		// The Runner can exhaust its output before publishing the cancellations.
		return false, d.boundRunnerWait(ctx, r, c)
	}
	if status.State != sandbox.Active || len(status.Waiting) != len(open) {
		return false, fmt.Errorf("%w: inconsistent runner requests at event %d", turnrecord.ErrConflict, status.Through)
	}
	for i, q := range open {
		if status.Waiting[i] != q.ID {
			return false, fmt.Errorf("%w: runner no longer awaits request %q", turnrecord.ErrConflict, q.ID)
		}
	}
	return true, nil
}
