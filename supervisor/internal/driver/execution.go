package driver

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

func (r *run) owner() sandbox.Owner {
	return sandbox.Owner{SessionID: r.turn.SessionID, TurnSeq: int32(r.turn.Seq), TurnID: r.turn.ID, ControlSeq: r.follower.controlSeq}
}

func (r *run) execution() sandbox.Execution {
	return sandbox.Execution{Owner: r.owner(), ExecutionID: r.turn.ExecutionID}
}

// startupLimit returns how long a turn may take to start, or zero for any time.
func (d *Driver) startupLimit() time.Duration {
	limit := d.config.MaxStartup
	if d.config.MaxTurn > 0 && (limit == 0 || d.config.MaxTurn < limit) {
		limit = d.config.MaxTurn
	}
	return limit
}

// waking returns how long a sandbox may take to wake up, whatever needs it: as
// long as a turn may take to start, but no less than a command has. A restore
// that is cut short begins again.
func (d *Driver) waking() time.Duration {
	limit := d.startupLimit()
	if limit == 0 {
		limit = d.config.Recovery
	}
	return max(limit, d.config.CancelGrace)
}

var (
	errActorChanged = errors.New("the session's actor has changed")
	errNotAwake     = errors.New("the session's sandbox is not running yet")
)

func (d *Driver) actor(ctx context.Context, r *run) (sandbox.Sandbox, error) {
	return d.lookupActor(ctx, r.turn.Sandbox, r.turn.SandboxUID)
}

func (d *Driver) lookupActor(ctx context.Context, name, uid string) (sandbox.Sandbox, error) {
	read, done := context.WithTimeout(ctx, storeTimeout)
	defer done()
	seen, err := d.sandboxes.Sandbox(read, name)
	if err != nil {
		return sandbox.Sandbox{}, err
	}
	if seen.UID == "" || seen.UID != uid {
		return sandbox.Sandbox{}, errActorChanged
	}
	return seen, nil
}

func (d *Driver) samePreparation(ctx context.Context, r *run, generation int32) error {
	seen, err := d.actor(ctx, r)
	if err != nil {
		return err
	}
	if seen.State != sandbox.Running || seen.LastAssignedGeneration != generation {
		return errors.New("the sandbox slept during preparation")
	}
	return d.checkLease(ctx, r.follower)
}

// Keep the input stable across a lost Prepare reply. After a grant attempt
// only this stack frame knows that Activate has not yet been sent.
func (d *Driver) prepare(ctx context.Context, r *run, runner *sandbox.Runner, generation int32, input sandbox.Turn) (*attachment, error) {
	for !r.cancelled() && ctx.Err() == nil {
		if err := d.samePreparation(ctx, r, generation); err != nil {
			return nil, err
		}
		s, err := runner.Prepare(ctx, r.owner(), input)
		if err == nil {
			if s.State != sandbox.Prepared {
				r.giveUp(store.Failure{Reason: store.FailureRunner, Message: "unexpected execution before grant"})
				return nil, nil
			}
			grant := store.Grant{SessionID: r.turn.SessionID, ExecutionID: s.Execution.ExecutionID, Sandbox: r.turn.Sandbox, SandboxUID: r.turn.SandboxUID}
			if err := d.samePreparation(ctx, r, generation); err != nil || r.cancelled() {
				return nil, store.ErrChanged
			}
			_, err = d.store.GrantTurn(ctx, r.follower.id, r.turn.Checkpoint, grant, d.startupLimit())
			if errors.Is(err, store.ErrChanged) || ctx.Err() != nil {
				return nil, nil
			}
			if err != nil {
				slog.WarnContext(ctx, "check unconfirmed execution grant", "turn", r.turn.ID, "error", err)
			}
			return d.activate(ctx, r, runner, generation, grant)
		}
		var refusal *sandbox.ControlError
		if errors.As(err, &refusal) {
			switch refusal.Reason {
			case sandbox.Busy:
				if err := d.endEarlier(ctx, r.turn.SessionID, r.turn.Sandbox); err != nil {
					return nil, err
				}
			case sandbox.StaleTurn, sandbox.StaleControl:
				return nil, nil
			default:
				r.giveUp(store.Failure{Reason: store.FailureRunner, Message: err.Error()})
				return nil, nil
			}
		}
		if ctx.Err() != nil {
			break
		}
		r.holdup = err.Error()
		select {
		case <-ctx.Done():
		case <-time.After(d.again()):
		}
	}
	return nil, store.ErrChanged
}

// A grant response can be lost on either side of COMMIT. Require its exact
// successor in the database even when the response arrived.
func (d *Driver) activate(ctx context.Context, r *run, runner *sandbox.Runner, generation int32, grant store.Grant) (*attachment, error) {
	if r.turn.State != store.TurnDispatching {
		return nil, store.ErrChanged
	}
	if err := d.samePreparation(ctx, r, generation); err != nil {
		return nil, nil
	}
	ok, err := d.store.CanActivate(ctx, r.turn.Checkpoint, grant, d.startupLimit())
	if err != nil || !ok || r.cancelled() || ctx.Err() != nil {
		return nil, nil
	}
	r.turn.ExecutionID, r.turn.State = grant.ExecutionID, store.TurnRunning
	status, err := runner.Activate(ctx, r.execution())
	if err != nil {
		slog.WarnContext(ctx, "activation unconfirmed", "turn", r.turn.ID, "error", err)
		return nil, err
	}
	return &attachment{runner: runner, status: status}, nil
}

// endEarlier has the runner stop what it still runs of the session's turns that
// have ended: see awaken. The harness then has as long to stop as for any stop.
func (d *Driver) endEarlier(ctx context.Context, sessionID uuid.UUID, name string) error {
	next, err := d.store.FirstUnfinished(ctx, sessionID)
	if err != nil {
		return err
	}
	return d.sandboxes.Runner(name).StopEarlier(ctx, sessionID, next, d.config.CancelGrace/2)
}

func refused(err error, reason sandbox.Rejection) bool {
	var e *sandbox.ControlError
	return errors.As(err, &e) && e.Reason == reason
}

// Adopt also fences a late activation of a reservation that returned after
// a restore. A successor never has evidence that activation was not tried.
func (d *Driver) adopt(ctx context.Context, r *run, runner *sandbox.Runner) (*attachment, error) {
	if err := d.checkLease(ctx, r.follower); err != nil {
		return nil, err
	}
	s, err := runner.Adopt(ctx, r.execution())
	switch {
	case refused(err, sandbox.ExecutionMissing):
		r.giveUp(store.Failure{Reason: store.FailureRunner, Message: "the session's runner no longer has the turn"})
	case refused(err, sandbox.StaleTurn), refused(err, sandbox.StaleControl):
		return nil, nil
	case refused(err, sandbox.ExecutionMismatch), refused(err, sandbox.SessionMismatch):
		r.giveUp(store.Failure{Reason: store.FailureRunner, Message: err.Error()})
	case err != nil:
		return nil, err
	case s.State == sandbox.Prepared || s.State == sandbox.Aborted:
		r.giveUp(store.Failure{Reason: store.FailureRunner, Message: "activation cannot be confirmed after recovery"})
	default:
		return &attachment{runner: runner, status: s}, nil
	}
	return nil, nil
}
