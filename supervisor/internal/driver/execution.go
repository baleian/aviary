package driver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

func (r *run) owner() sandbox.Owner {
	return sandbox.Owner{SessionID: r.turn.SessionID, TurnSeq: int32(r.turn.Seq), TurnID: r.turn.ID, ControlSeq: r.follower.controlSeq}
}

func (r *run) execution() sandbox.Execution {
	return sandbox.Execution{Owner: r.owner(), ExecutionID: r.turn.ExecutionID}
}

func (d *Driver) startupLimit() time.Duration {
	limit := d.config.MaxTurn
	if d.config.MaxStartup > 0 {
		limit = min(limit, d.config.MaxStartup)
	}
	return limit
}

var errActorChanged = errors.New("the session's actor has changed")

func (d *Driver) actor(ctx context.Context, r *run) (sandbox.Sandbox, error) {
	return d.lookupActor(ctx, r.sandboxID(), r.turn.SandboxUID)
}

func (d *Driver) lookupActor(ctx context.Context, name, uid string) (sandbox.Sandbox, error) {
	seen, err := d.sandboxes.Sandbox(ctx, name)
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
func (d *Driver) prepare(ctx context.Context, r *run, runner *sandbox.Runner, generation int32, input sandbox.Turn) (*sandbox.Runner, error) {
	for !r.stopped() && ctx.Err() == nil {
		if err := d.samePreparation(ctx, r, generation); err != nil {
			return nil, err
		}
		s, err := runner.Prepare(ctx, r.owner(), input)
		if err == nil {
			if s.State != sandbox.Prepared {
				r.giveUp(store.Failure{Reason: store.FailureRunner, Message: "unexpected execution before grant"})
				return nil, nil
			}
			grant := store.Grant{SessionID: r.turn.SessionID, ExecutionID: s.Execution.ExecutionID, Sandbox: r.sandboxID(), SandboxUID: r.turn.SandboxUID}
			if err := d.samePreparation(ctx, r, generation); err != nil || r.stopped() {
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
				if err := d.clearEarlier(ctx, r, runner, *refusal.Current); err != nil {
					return nil, err
				}
			case sandbox.StaleTurn, sandbox.StaleControl:
				return nil, nil
			default:
				r.giveUp(store.Failure{Reason: store.FailureRunner, Message: err.Error()})
				return nil, nil
			}
		}
		r.hold(err.Error())
		select {
		case <-ctx.Done():
		case <-r.asked:
		case <-time.After(d.again()):
		}
	}
	return nil, store.ErrChanged
}

// A grant response can be lost on either side of COMMIT. Require its exact
// successor in the database even when the response arrived.
func (d *Driver) activate(ctx context.Context, r *run, runner *sandbox.Runner, generation int32, grant store.Grant) (*sandbox.Runner, error) {
	if r.turn.State != store.TurnDispatching {
		return nil, store.ErrChanged
	}
	if err := d.samePreparation(ctx, r, generation); err != nil {
		return nil, nil
	}
	ok, err := d.store.CanActivate(ctx, r.turn.Checkpoint, grant, d.startupLimit())
	if err != nil || !ok || r.stopped() {
		return nil, nil
	}
	r.turn.ExecutionID, r.turn.State = grant.ExecutionID, store.TurnRunning
	if _, err := runner.Activate(ctx, r.execution()); err != nil {
		slog.WarnContext(ctx, "activation unconfirmed", "turn", r.turn.ID, "error", err)
		return nil, err
	}
	return runner, nil
}

// Busy identifies a possible remnant, never permission to stop it. A turn
// ended before grant can only have an unused reservation.
func (d *Driver) clearEarlier(ctx context.Context, r *run, runner *sandbox.Runner, previous sandbox.Execution) error {
	if previous.Owner.SessionID != r.turn.SessionID || int(previous.Owner.TurnSeq) >= r.turn.Seq {
		return store.ErrChanged
	}
	status, err := runner.Inspect(ctx, previous)
	if err != nil {
		return err
	}
	ended, err := d.store.EndedExecution(ctx, r.turn.SessionID, previous.Owner.TurnID, previous.Owner.TurnSeq, previous.ExecutionID, status.State == sandbox.Prepared)
	if err != nil {
		return err
	}
	if !ended {
		return errors.New("the runner is busy with an unverified execution")
	}
	if _, err := d.actor(ctx, r); err != nil {
		return err
	}
	if err := d.checkLease(ctx, r.follower); err != nil {
		return err
	}
	_, err = runner.Stop(ctx, previous)
	return err
}

func refused(err error, reason sandbox.Rejection) bool {
	var e *sandbox.ControlError
	return errors.As(err, &e) && e.Reason == reason
}

// Adopt also fences a late activation of a reservation that returned after
// a restore. A successor never has evidence that activation was not tried.
func (d *Driver) adopt(ctx context.Context, r *run, runner *sandbox.Runner) (*sandbox.Runner, error) {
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
		// A snapshot can be older than the event log. Do not deliver
		// answers to an execution that cannot replay from our cursor.
		after, err := d.events.Received(ctx, r.turn.ID)
		if err != nil {
			return nil, err
		}
		if err := s.CheckReplay(int64(after)); err != nil {
			r.giveUp(store.Failure{Reason: store.FailureRunner, Message: err.Error()})
			return nil, nil
		}
		return runner, nil
	}
	return nil, nil
}

// A failure after grant retains the session slot until the execution can
// no longer run. A bare HTTP error does not establish that the actor is gone.
func (d *Driver) stopExecution(ctx context.Context, r *run, failure store.Failure) error {
	turn, err := d.store.FollowTurn(ctx, r.turn.ID)
	if err != nil {
		return err
	}
	if turn.Checkpoint.WriterID != r.follower.id || turn.ExecutionID != r.turn.ExecutionID || turn.SandboxUID != r.turn.SandboxUID {
		return store.ErrChanged
	}
	if err := d.checkLease(ctx, r.follower); err != nil {
		return err
	}
	if turn.Failure == nil {
		if _, err := d.store.RequestStop(ctx, turn.Checkpoint, failure); err != nil {
			return err
		}
	}
	id := turn.Sandbox
	seen, err := d.actor(ctx, r)
	switch {
	case errors.Is(err, sandbox.ErrNotFound):
		return d.store.SetSandboxState(ctx, turn.SessionID, turn.SandboxUID, store.SandboxLost)
	case err != nil:
		return err
	case seen.State == sandbox.Lost:
		return d.store.SetSandboxState(ctx, turn.SessionID, turn.SandboxUID, store.SandboxLost)
	case seen.State == sandbox.Crashed:
		return d.halt(ctx, turn.SessionID, id, turn.SandboxUID)
	case seen.State != sandbox.Running:
		return fmt.Errorf("cannot verify execution on %s actor", seen.State)
	}
	runner := d.sandboxes.Runner(id)
	s, err := runner.Adopt(ctx, r.execution())
	if err == nil {
		if s.State == sandbox.Aborted || s.State == sandbox.Finished {
			return nil
		}
		if err := d.checkLease(ctx, r.follower); err != nil {
			return err
		}
		s, err = runner.Stop(ctx, r.execution())
		if err == nil && (s.State == sandbox.Aborted || s.State == sandbox.Finished) {
			return nil
		}
	}
	if err != nil && !refused(err, sandbox.ExecutionMissing) {
		return err
	}
	// A missing execution is a report from the process. Confirm a hard
	// stop through Substrate, as for a cancellation past its grace period.
	if err := d.checkLease(ctx, r.follower); err != nil {
		return err
	}
	if _, err := d.actor(ctx, r); err != nil {
		return err
	}
	return d.halt(ctx, turn.SessionID, id, turn.SandboxUID)
}
