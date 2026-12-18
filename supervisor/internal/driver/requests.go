package driver

import (
	"context"
	"errors"
	"time"

	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

type requestWait uint8

const (
	noWait requestWait = iota
	awaitingUser
	awaitingRunner
)

type requests struct {
	pending  []turnrecord.Request
	surface  bool
	waiting  bool
	resolved bool
}

// A person can still be deciding while another answer needs delivery.
// Only the former pauses MaxTurn. The latter takes priority over sleep.
func (d *Driver) requests(ctx context.Context, r *run) (requests, error) {
	var result requests
	wait, err := d.store.Waiting(ctx, r.turn.ID)
	if err != nil {
		return result, err
	}
	if wait.WriterID != r.follower.id {
		return result, store.ErrChanged
	}
	record, after, err := d.events.Record(ctx, r.turn.ID)
	if err != nil {
		return result, err
	}
	r.lastRead = after
	asked := record.Requests()
	result = r.classify(asked)
	if wait.Active && len(asked) > 0 && !result.waiting {
		// Another request may already be waiting in the store but not
		// yet visible in the log.
		lasted, waited, err := d.store.EndWaiting(ctx, wait, asked[len(asked)-1].ID)
		if err != nil {
			return result, err
		}
		if waited {
			d.metrics.Approved(r.turn.Harness, record.LastAnswerKind(), lasted)
		}
	}
	return result, nil
}

func (r *run) classify(asked []turnrecord.Request) requests {
	var result requests
	for _, q := range asked {
		switch {
		case q.Pending():
			result.pending = append(result.pending, q)
		case q.Waiting():
			result.waiting = true
			result.surface = result.surface || q.Surface != ""
		}
	}
	switch {
	case len(result.pending) != 0:
		r.awaiting = awaitingRunner
	case result.waiting:
		r.awaiting = awaitingUser
	default:
		r.awaiting = noWait
		result.resolved = len(asked) != 0
	}
	return result
}

// Keep only the stream position while parked. Sweeps need not rebuild
// days of history when the user has supplied no new input.
func (d *Driver) inputs(ctx context.Context, r *run, parked bool) ([]turnrecord.Request, error) {
	if parked && r.lastRead != "" {
		batch, err := d.events.Read(ctx, r.turn.ID, r.lastRead, 0)
		if err != nil || len(batch) == 0 {
			return nil, err
		}
	}
	asked, err := d.requests(ctx, r)
	if err != nil {
		return nil, err
	}
	if err := r.refresh(ctx, d); err != nil {
		return nil, err
	}
	r.waitOnSurface(asked.surface, parked)
	return asked.pending, nil
}

func (r *run) waitOnSurface(surface, parked bool) {
	if !surface || r.awaiting != awaitingUser {
		r.surface = time.Time{}
	} else if r.surface.IsZero() && !parked && r.turn.Clock.Waiting != nil {
		r.surface = *r.turn.Clock.Waiting
	}
}

func (d *Driver) canCommand(ctx context.Context, r *run) error {
	seen, err := d.actor(ctx, r)
	if err != nil {
		return err
	}
	if seen.State != sandbox.Running {
		return errDisconnected
	}
	if err := d.checkLease(ctx, r.follower); err != nil {
		return err
	}
	return r.refresh(ctx, d)
}

func (d *Driver) deliver(ctx context.Context, r *run, runner *sandbox.Runner, pending []turnrecord.Request) error {
	for _, q := range pending {
		if err := d.canCommand(ctx, r); err != nil {
			return err
		}
		if r.cancelled() {
			return errInterrupted
		}
		var err error
		if q.Surface != "" {
			err = runner.ReplySurface(ctx, r.execution(), q.ID, q.Reply)
		} else {
			err = runner.AnswerApproval(ctx, r.execution(), q.ID, q.OptionID)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (d *Driver) handleInput(ctx context.Context, r *run, c *connection) error {
	read, done := context.WithTimeout(ctx, storeTimeout)
	pending, err := d.inputs(read, r, c.parked)
	done()
	if err != nil {
		return err
	}
	if r.cancelled() {
		c.parked = false
		return nil
	}
	if r.awaiting != awaitingUser {
		c.parked = false
	}
	// Start the clock before waking or sending. HTTP 204 alone cannot
	// confirm that the runner handled an answer.
	if err := d.checkAnswers(ctx, r); err != nil || c.runner == nil {
		return err
	}
	return d.actOnInput(ctx, r, c, pending)
}

func (r *run) sleepDue(config Config) bool {
	return r.awaiting == awaitingUser && !r.surface.IsZero() && due(time.Now(), r.surface.Add(config.SurfaceAwake))
}

func (d *Driver) actOnInput(ctx context.Context, r *run, c *connection, pending []turnrecord.Request) error {
	if len(pending) != 0 {
		return d.command(ctx, r, func(cmd context.Context, state *run) error {
			return d.deliver(cmd, state, c.runner, pending)
		})
	}
	if r.sleepDue(d.config) {
		if c.recording != nil {
			if err := c.recording.flush(ctx); err != nil {
				return err
			}
		}
		err := d.command(ctx, r, func(cmd context.Context, state *run) error {
			if err := d.canCommand(cmd, state); err != nil {
				return err
			}
			if state.cancelled() {
				return errInterrupted
			}
			return d.suspend(cmd, state.turn.SessionID, state.turn.Sandbox, state.turn.SandboxUID)
		})
		if errors.Is(err, errNotIdle) {
			r.surface = time.Now()
			return nil
		}
		if err != nil {
			return err
		}
		c.disconnect()
		c.parked = true
		r.surface = time.Time{}
	}
	return nil
}
