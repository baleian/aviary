package driver

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/turnrecord"
)

// Answer records an already validated choice. Only the commit that
// closes the shared wait observes its duration, including across retries.
func (d *Driver) Answer(ctx context.Context, turn uuid.UUID, harness string, request turnrecord.Request, answer turnrecord.Answer) error {
	_, waited, err := d.store.AnswerTurnRequest(ctx, turn, request.ID, answer)
	if err == nil && waited > 0 {
		d.metrics.Approved(harness, request.AnswerKind(answer.OptionID), waited)
	}
	return err
}

type requestWait uint8

const (
	noWait requestWait = iota
	awaitingUser
	awaitingRunner
)

type requests struct {
	pending []turnrecord.Request
	surface bool
	waiting bool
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
	}
	return result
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

func (r *run) sleepDue(config Config) bool {
	return r.awaiting == awaitingUser && !r.surface.IsZero() && due(time.Now(), r.surface.Add(config.SurfaceAwake))
}

func (d *Driver) actOnInput(ctx context.Context, r *run, c *connection, pending []turnrecord.Request) error {
	if len(pending) != 0 {
		return d.command(ctx, r, d.config.CancelGrace, func(cmd context.Context, state *run) error {
			return d.deliver(cmd, state, c.runner, pending)
		})
	}
	if !r.sleepDue(d.config) {
		return nil
	}
	if c.recording != nil {
		if err := c.recording.flush(ctx); err != nil {
			return err
		}
	}
	err := d.command(ctx, r, d.config.CancelGrace, func(cmd context.Context, state *run) error {
		if err := d.canCommand(cmd, state); err != nil {
			return err
		}
		if state.cancelled() {
			return errInterrupted
		}
		err := d.suspend(cmd, state.turn.SessionID, state.turn.Sandbox, state.turn.SandboxUID)
		if errors.Is(err, sandbox.ErrOperating) {
			// A conflict can also occur after suspension has started.
			if seen, check := d.actor(cmd, state); check == nil && seen.State == sandbox.Running {
				return errNotIdle
			}
		}
		return err
	})
	if err != nil {
		// Defer the next sleep attempt across release notices and reconnects.
		r.surface = time.Now()
		if errors.Is(err, errNotIdle) {
			return nil
		}
		return err
	}
	c.disconnect()
	c.parked = true
	r.surface = time.Time{}
	return nil
}
