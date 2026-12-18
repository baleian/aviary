package driver

import (
	"context"
	"errors"
	"fmt"
	"time"

	"aviary/supervisor/internal/store"
)

// The clock can pause for a person only after startup. Recovery and
// cancellation run on wall time even during a wait.
func (r *run) limit(config Config) (time.Time, store.Failure) {
	c := r.turn.Clock
	var at time.Time
	var failure store.Failure
	earlier := func(t time.Time, why store.Failure) {
		if at.IsZero() || t.Before(at) {
			at, failure = t, why
		}
	}
	end := c.Dispatched.Add(config.MaxTurn + c.Waited)
	if c.Waiting == nil || !c.Waiting.Before(end) {
		earlier(end, store.Failure{Reason: store.FailureTimedOut, Message: fmt.Sprintf("the turn ran for longer than %s", config.MaxTurn)})
	}
	if !c.Started && config.MaxStartup > 0 {
		why := r.holdup
		if why == "" {
			why = "the harness did not start the turn"
		}
		earlier(c.Dispatched.Add(config.MaxStartup), store.Failure{Reason: store.FailureStartup, Message: why})
	}
	if c.Deadline != nil {
		earlier(*c.Deadline, store.Failure{Reason: store.FailureRunner, Message: "could not recover the runner while a request was open"})
	}
	if c.Cancelled != nil {
		until := c.Cancelled.Add(config.CancelGrace)
		// Reserve part of the original grace for the hard stop, but only
		// after the runner acknowledged that it is stopping.
		if r.stopAcknowledged {
			until = until.Add(-min(time.Second, config.CancelGrace/4))
		}
		earlier(until, store.Failure{Reason: store.FailureRunner, Message: "the turn did not stop after it was cancelled"})
	}
	return at, failure
}

func due(now, at time.Time) bool { return !at.IsZero() && !now.Before(at) }

func sooner(a, b time.Time) time.Time {
	if a.IsZero() || !b.IsZero() && b.Before(a) {
		return b
	}
	return a
}

func (r *run) refresh(ctx context.Context, d *Driver) error {
	read, done := context.WithTimeout(ctx, storeTimeout)
	defer done()
	clock, err := d.store.TurnClock(read, r.turn.ID, r.follower.id)
	if err != nil {
		return err
	}
	if clock.StopControlSeq != 0 {
		return store.ErrChanged
	}
	r.turn.Clock = clock
	return nil
}

// MaxTurn already bounds delivery unless another request pauses it.
// Keep one deadline until the runner has settled every pending answer.
func (d *Driver) startRecovery(ctx context.Context, r *run, since time.Time) error {
	c := r.turn.Clock
	if r.cancelled() || c.Deadline != nil || c.Waiting == nil || r.awaiting == awaitingUser {
		return nil
	}
	until := since.Add(d.config.CancelGrace)
	return d.setRecoveryDeadline(ctx, r, &until)
}

// A new question can pause MaxTurn after an earlier answer was sent.
// Conversely, a confirmation only ends recovery if no other answer is pending.
func (d *Driver) checkAnswers(ctx context.Context, r *run) error {
	if r.turn.Clock.Replay.Through != 0 {
		return nil
	}
	if r.awaiting == awaitingRunner {
		return d.startRecovery(ctx, r, time.Now())
	}
	c := r.turn.Clock
	if r.cancelled() || c.Deadline == nil {
		return nil
	}
	// A missing log cannot account for an open wait.
	if c.Waiting != nil && r.awaiting == noWait {
		return nil
	}
	return d.setRecoveryDeadline(ctx, r, nil)
}

func (d *Driver) setRecoveryDeadline(ctx context.Context, r *run, deadline *time.Time) error {
	write, done := context.WithTimeout(ctx, storeTimeout)
	defer done()
	seen, err := d.store.FollowTurn(write, r.turn.ID)
	if err != nil {
		return err
	}
	if seen.Checkpoint.WriterID != r.follower.id || seen.ExecutionID != r.turn.ExecutionID {
		return store.ErrChanged
	}
	next, err := d.store.SetRecoveryDeadline(write, seen.Checkpoint, deadline)
	if err != nil {
		return err
	}
	r.turn.Checkpoint, r.turn.Clock.Deadline = next, deadline
	return nil
}

var errInterrupted = errors.New("turn command interrupted")

// A single command owns a private copy until it returns. Joining it before
// the next decision also prevents a late resume from racing a stop.
func (d *Driver) command(ctx context.Context, r *run, work func(context.Context, *run) error) error {
	at, _ := r.limit(d.config)
	if r.turn.State == store.TurnRunning {
		at = sooner(at, time.Now().Add(d.config.CancelGrace))
	}
	cmd, cancel := context.WithDeadline(ctx, at)
	defer cancel()
	if cmd.Err() != nil {
		return cmd.Err()
	}
	var stop <-chan struct{}
	if !r.cancelled() {
		stop = r.follower.stop
	}
	state := *r
	result := make(chan error, 1)
	go func() {
		result <- work(cmd, &state)
	}()
	select {
	case <-stop:
		cancel()
		<-result
		return errInterrupted
	case <-cmd.Done():
		<-result
		return cmd.Err()
	case err := <-result:
		if cmd.Err() != nil {
			return cmd.Err()
		}
		*r = state
		return err
	}
}

type action uint8

const (
	waitForInput action = iota
	checkLimit
	endCancelled
	cancelExecution
	readInput
	attachRunner
	applyEvent
	flushRecord
	replayStalled
)

// A queued event never outranks cancellation or a limit. Recheck input
// before waking a sleeping execution, including on the first takeover.
func (c *connection) plan(r *run, config Config, now time.Time) (action, time.Time) {
	at, _ := r.limit(config)
	switch {
	case r.cancelled() && r.turn.State == store.TurnDispatching:
		return endCancelled, at
	case due(now, at):
		return checkLimit, at
	case r.cancelled() && c.runner != nil && !r.stopAcknowledged:
		return cancelExecution, at
	case c.recording != nil && due(now, c.recording.flushAt):
		return flushRecord, at
	case c.next.Seq != 0:
		return applyEvent, at
	case c.runner == nil && !c.parked && now.Before(c.retry):
		return waitForInput, sooner(at, c.retry)
	case c.recording != nil && !c.recording.caughtUp():
		// Keepalives alone cannot satisfy a range the runner already advertised.
		until := c.recording.progressAt.Add(config.CancelGrace)
		if due(now, until) {
			return replayStalled, at
		}
		return waitForInput, sooner(sooner(at, until), c.recording.flushAt)
	case !r.cancelled() && (c.input || c.recording != nil && c.recording.requestsChanged) && r.turn.Clock.Replay.Through == 0:
		return readInput, at
	case c.runner == nil && !c.parked:
		return attachRunner, at
	case !r.cancelled() && c.runner != nil && !r.surface.IsZero():
		sleep := r.surface.Add(config.SurfaceAwake)
		if due(now, sleep) {
			return readInput, at
		}
		at = sooner(at, sleep)
	}
	if c.recording != nil {
		at = sooner(at, c.recording.flushAt)
	}
	return waitForInput, at
}
