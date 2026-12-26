package driver

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

// A harness may time out a tool call while the sandbox is awake.
const SurfaceAwake = 10 * time.Second

const storeTimeout = 5 * time.Second

var (
	errParked       = errors.New("waiting for input with a sleeping sandbox")
	errDisconnected = errors.New("sandbox is not running")
	errUnreplayed   = errors.New("the runner did not replay its advertised history")
)

func (d *Driver) again() time.Duration { return d.config.Sweep / 10 }

// Only the follower commits changes to this state. Commands receive a copy.
type run struct {
	turn     store.FollowedTurn
	follower *follower
	// holdup is why the last attempt to reach the runner failed, if it did.
	holdup  string
	givenUp *store.Failure
	// answered is when the first of the answers was given that the runner has
	// not confirmed, or zero without any.
	answered         time.Time
	surface          time.Time
	awaiting         requestWait
	stopAcknowledged bool
}

func (r *run) cancelled() bool { return r.turn.Clock.Cancelled != nil }

func (r *run) giveUp(failure store.Failure) {
	if r.givenUp == nil {
		r.givenUp = &failure
	}
}

func (r *run) lose() {
	r.giveUp(store.Failure{Reason: store.FailureSandboxLost, Message: "the session's sandbox is gone"})
}

func (d *Driver) run(ctx context.Context, f *follower) {
	claim, done := context.WithTimeout(ctx, storeTimeout)
	turn, err := d.takeTurn(claim, f)
	done()
	if err != nil {
		if !errors.Is(err, store.ErrTurnEnded) && !errors.Is(err, store.ErrNotFound) && !errors.Is(err, store.ErrChanged) {
			slog.ErrorContext(ctx, "claim turn writer", "turn", f.turnID, "error", err)
		}
		return
	}
	defer d.metrics.Following(turn.Harness)()
	r := &run{turn: turn, follower: f, givenUp: turn.Failure}
	if r.givenUp == nil {
		result, err := d.track(ctx, r)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if !errors.Is(err, store.ErrChanged) {
				slog.WarnContext(ctx, "leave turn for recovery", "turn", f.turnID, "error", err)
			}
			return
		}
		if result != nil {
			d.ended(ctx, *result, f.id)
			return
		}
	}
	if r.givenUp != nil && ctx.Err() == nil {
		d.giveUp(ctx, r, *r.givenUp)
	}
}

type connection struct {
	recording   *turnRecorder
	runner      *sandbox.Runner
	stream      stream
	parked      bool
	sleepExpiry time.Time
	retry       time.Time
	backoff     time.Duration
	// stallsAt is when to ask the runner again for how long the turn has gone
	// without progress, or zero without a limit.
	stallsAt     time.Time
	input        bool
	cancelNotice bool
	next         sandbox.Event
	outputs      []events.Output
	// confirmed is what the runner was last told is saved. A connection
	// begins with nothing, since it does not know.
	confirmed store.TurnCheckpoint
	window    events.Window
}

func (c *connection) disconnect() {
	c.stream.close()
	c.recording = nil
	c.runner = nil
	c.parked = false
	c.sleepExpiry = time.Time{}
	c.stallsAt = time.Time{}
	c.next = sandbox.Event{}
	c.outputs = nil
}

func (c *connection) retryLater(d *Driver) {
	c.retry = time.Now().Add(c.backoff)
	c.backoff = min(max(d.again(), 2*c.backoff), d.config.Sweep)
}

// The same path handles initial dispatch, takeover and a broken stream.
func (d *Driver) connect(ctx context.Context, r *run, c *connection) error {
	var attached *attachment
	err := d.command(ctx, r, d.waking(), func(cmd context.Context, state *run) error {
		var err error
		attached, err = d.attempt(cmd, state)
		return err
	})
	if errors.Is(err, errParked) {
		c.parked = true
		r.surface = time.Time{}
		return nil
	}
	if err != nil || r.givenUp != nil {
		return err
	}
	if attached == nil {
		return store.ErrChanged
	}
	return c.openRecord(ctx, d, r, attached.runner, attached.status, d.events.Retention())
}

// Re-read authorization after interrupting a command. Grant may have
// committed even though the preparation worker never received its reply.
func (d *Driver) reconcile(ctx context.Context, r *run) error {
	read, done := context.WithTimeout(ctx, storeTimeout)
	defer done()
	turn, err := d.store.FollowTurn(read, r.turn.ID)
	if err != nil {
		return err
	}
	if turn.Checkpoint.WriterID != r.follower.id {
		return store.ErrChanged
	}
	r.turn = turn
	r.givenUp = turn.Failure
	return nil
}

func (d *Driver) track(ctx context.Context, r *run) (*store.Turn, error) {
	var c connection
	defer c.disconnect()
	timer := time.NewTimer(0)
	defer timer.Stop()
	c.input = r.turn.State == store.TurnRunning
	for ctx.Err() == nil && r.givenUp == nil {
		// Handle cancellation and a due deadline even on a saturated stream.
		select {
		case <-r.follower.stop:
			c.cancelNotice = true
		default:
		}
		if c.cancelNotice {
			c.cancelNotice = false
			if !r.cancelled() {
				if err := r.refresh(ctx, d); err != nil {
					return nil, err
				}
				c.parked = false
				c.retry = time.Time{}
			}
		}
		attempted := time.Now()
		action, wake := c.plan(r, d.config, attempted)
		var err error
		switch action {
		case endCancelled:
			r.giveUp(store.Failure{})
		case checkLimit:
			if err := r.refresh(ctx, d); err != nil {
				return nil, err
			}
			deadline, failure := r.limit(d.config)
			switch {
			case !due(time.Now(), deadline):
			case r.turn.State == store.TurnRunning && !r.cancelled() && failure.Reason != store.FailureRunner:
				if err := d.stopAtLimit(ctx, r, failure); err != nil {
					return nil, err
				}
				c.parked = false
				c.retry = time.Time{}
			default:
				r.giveUp(failure)
			}
			continue
		case cancelExecution:
			err = d.command(ctx, r, d.config.CancelGrace, func(cmd context.Context, state *run) error {
				if err := d.canCommand(cmd, state); err != nil {
					return err
				}
				status, err := c.runner.Stop(cmd, state.execution(), d.killAfter(state.turn.Clock.Cancelled.Add(d.config.CancelGrace)))
				if err == nil {
					state.stopAcknowledged = status.State == sandbox.Stopping || status.State == sandbox.Finished
				}
				return err
			})
		case applyEvent:
			read, done := context.WithDeadline(ctx, sooner(wake, time.Now().Add(storeTimeout)))
			var result *store.Turn
			result, err = d.apply(read, &c)
			done()
			if errors.Is(err, store.ErrSessionLost) {
				r.giveUp(store.Failure{Reason: store.FailureSandboxLost, Message: err.Error()})
				continue
			}
			if result != nil {
				return result, nil
			}
			if err == nil {
				c.backoff = 0
				continue
			}
		case readInput:
			c.input = false
			err = d.handleInput(ctx, r, &c)
		case attachRunner:
			err = d.connect(ctx, r, &c)
			if err == nil && c.runner != nil {
				c.retry = time.Time{}
				c.input = true
				r.holdup = ""
			}
		case replayStalled:
			err = errUnreplayed
		case checkProgress:
			err = d.checkProgress(ctx, r, &c)
		case flushRecord:
			err = c.recording.flush(ctx)
		case waitForInput:
			err = c.wait(ctx, r.follower, timer, wake)
			if err != nil {
				attempted = time.Now()
			}
		}
		if err == nil || r.givenUp != nil {
			continue
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, store.ErrChanged) {
			return nil, err
		}
		if flushErr := c.flush(ctx); flushErr != nil {
			err = errors.Join(err, flushErr)
		}
		// A failed save can have committed. A fresh claim must read
		// the durable position before consuming any further events.
		if c.recording != nil && c.recording.err != nil && !errors.Is(err, turnrecord.ErrConflict) {
			return nil, err
		}
		c.disconnect()
		if errors.Is(err, errInterrupted) || errors.Is(err, context.DeadlineExceeded) {
			if err := d.reconcile(ctx, r); err != nil {
				return nil, err
			}
		}
		if err := disconnected(r, err); err != nil {
			return nil, err
		}
		if errors.Is(err, sandbox.ErrNoWorker) && r.cancelled() && d.onlyWaits(ctx, r) {
			// Its harness has nothing to stop, and hears of it once it wakes.
			r.giveUp(store.Failure{Reason: store.FailureRunner, Message: "the turn was cancelled while no worker had room to wake its sandbox"})
		}
		if r.givenUp != nil {
			break
		}
		// A deadline can interrupt the last retry. Keep the failure that
		// prompted it for the report.
		if !errors.Is(err, context.DeadlineExceeded) {
			r.holdup = err.Error()
		}
		if err := d.startRecovery(ctx, r, attempted); err != nil {
			return nil, err
		}
		c.retryLater(d)
		c.input = r.turn.State == store.TurnRunning
	}
	if ctx.Err() == nil {
		if err := c.flush(ctx); err != nil {
			slog.WarnContext(ctx, "flush turn before stop", "turn", r.turn.ID, "error", err)
		}
	}
	return nil, ctx.Err()
}

func (c *connection) flush(ctx context.Context) error {
	if c.recording != nil && c.recording.err == nil {
		return c.recording.flush(ctx)
	}
	return nil
}

func (c *connection) wait(ctx context.Context, f *follower, timer *time.Timer, wake time.Time) error {
	// Check a pending answer before starting another batch on a busy stream.
	if !c.input {
		select {
		case <-f.answers:
			c.input = true
			return nil
		default:
		}
	}
	var tick <-chan time.Time
	if !wake.IsZero() {
		timer.Reset(time.Until(wake))
		tick = timer.C
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-tick:
	case <-f.stop:
		c.cancelNotice = true
	case <-f.answers:
		c.input = true
	case event, ok := <-c.stream.events:
		if ok {
			c.next = event
		} else {
			err := c.stream.close()
			if err == nil {
				return errDisconnected
			}
			if c.recording != nil && errors.Is(err, sandbox.ErrInvalidEvent) {
				c.recording.err = errors.Join(turnrecord.ErrConflict, err)
				return c.recording.err
			}
			return err
		}
	}
	return nil
}
