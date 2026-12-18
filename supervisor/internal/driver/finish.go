package driver

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

func (d *Driver) giveUp(ctx context.Context, r *run, failure store.Failure) {
	read, done := context.WithTimeout(ctx, storeTimeout)
	turn, err := d.store.FollowTurn(read, r.turn.ID)
	done()
	if err != nil || turn.Checkpoint.WriterID != r.follower.id || turn.ExecutionID != r.turn.ExecutionID || turn.SandboxUID != r.turn.SandboxUID {
		// A grant may have committed while preparation was being cancelled.
		return
	}
	r.turn = turn
	outcome := store.Outcome{Failure: failure}
	if turn.State == store.TurnRunning {
		if turn.Failure == nil {
			if err := d.decideStop(ctx, r, failure); err != nil {
				slog.WarnContext(ctx, "could not persist stop decision", "turn", turn.ID, "error", err)
				return
			}
		} else {
			outcome.Failure = *turn.Failure
		}
		if !d.confirmStop(ctx, r) {
			return
		}
		outcome.Unknown, outcome.Incomplete = true, true
	}
	if d.end(ctx, r, outcome) && failure.Reason == store.FailureSessionExpired {
		d.expireSession(ctx, turn.SessionID, turn.CreatedAt)
	}
}

func (d *Driver) decideStop(ctx context.Context, r *run, failure store.Failure) error {
	write, done := context.WithTimeout(ctx, storeTimeout)
	defer done()
	if err := d.checkLease(write, r.follower); err != nil {
		return err
	}
	until := time.Now().Add(d.config.CancelGrace)
	if cancelled := r.turn.Clock.Cancelled; cancelled != nil {
		until = sooner(until, cancelled.Add(d.config.CancelGrace))
	}
	decision := store.StopDecision{Failure: failure, Deadline: until, ControlSeq: r.follower.controlSeq}
	next, err := d.store.RequestStop(write, r.turn.Checkpoint, decision)
	if err != nil {
		return err
	}
	r.turn.Checkpoint = next
	r.turn.Failure = &failure
	r.turn.Clock.Deadline = &until
	r.turn.Clock.StopControlSeq = decision.ControlSeq
	return nil
}

// Once the deadline expires only read-only probes are allowed. In
// particular, takeover must not adopt, wake or revert a quarantined actor.
func (d *Driver) confirmStop(ctx context.Context, r *run) bool {
	until := *r.turn.Clock.Deadline
	if due(time.Now(), until) {
		probe, done := context.WithTimeout(ctx, storeTimeout)
		defer done()
		if err := d.stopTarget(probe, r, false); err != nil {
			r.logQuarantine(ctx, err)
			return false
		}
		return true
	}
	stopping, cancel := context.WithDeadline(ctx, until)
	defer cancel()
	pause := d.again()
	var err error
	for stopping.Err() == nil {
		err = d.stopTarget(stopping, r, true)
		if err == nil {
			return true
		}
		if errors.Is(err, store.ErrChanged) || ctx.Err() != nil {
			return false
		}
		if errors.Is(err, errActorChanged) || refused(err, sandbox.ExecutionMismatch) || refused(err, sandbox.SessionMismatch) || refused(err, sandbox.StaleTurn) || refused(err, sandbox.StaleControl) {
			write, done := context.WithTimeout(ctx, storeTimeout)
			err := d.store.QuarantineTurn(write, r.turn.Checkpoint)
			done()
			if err != nil {
				slog.WarnContext(ctx, "persist immediate quarantine", "turn", r.turn.ID, "error", err)
				return false
			}
			break
		}
		select {
		case <-stopping.Done():
		case <-time.After(pause):
			pause = min(2*pause, d.config.Sweep)
		}
	}
	r.logQuarantine(ctx, err)
	return false
}

func (r *run) logQuarantine(ctx context.Context, err error) {
	if ctx.Err() == nil {
		slog.ErrorContext(ctx, "stop unconfirmed, session quarantined",
			"session", r.turn.SessionID, "turn", r.turn.ID, "reason", r.turn.Failure.Reason,
			"actor", r.turn.Sandbox, "actor_uid", r.turn.SandboxUID, "error", err)
	}
}

func (d *Driver) stopTarget(ctx context.Context, r *run, active bool) error {
	turn := r.turn
	seen, err := d.actor(ctx, r)
	switch {
	case errors.Is(err, sandbox.ErrNotFound), err == nil && seen.State == sandbox.Lost:
		if !active && turn.Checkpoint.WriterID != r.follower.id {
			return nil
		}
		return d.store.LoseSandbox(ctx, turn.SessionID, turn.SandboxUID)
	case err != nil:
		return err
	case seen.State == sandbox.Crashed && active:
		return d.haltTarget(ctx, r)
	case seen.State != sandbox.Running:
		return errDisconnected
	}
	target := r.execution()
	target.Owner.ControlSeq = turn.Clock.StopControlSeq
	runner := d.sandboxes.Runner(turn.Sandbox)
	if !active {
		status, err := runner.Inspect(ctx, target)
		if err != nil {
			return err
		}
		if status.State == sandbox.Aborted || status.State == sandbox.Finished {
			return nil
		}
		return errDisconnected
	}
	if err := d.checkLease(ctx, r.follower); err != nil {
		return err
	}
	status, err := runner.Adopt(ctx, target)
	if err == nil {
		if status.State == sandbox.Aborted || status.State == sandbox.Finished {
			return nil
		}
		if status.State == sandbox.Stopping {
			return d.haltTarget(ctx, r)
		}
		if err := d.checkLease(ctx, r.follower); err != nil {
			return err
		}
		status, err = runner.Stop(ctx, target)
		if err == nil && (status.State == sandbox.Aborted || status.State == sandbox.Finished) {
			return nil
		}
	}
	if err != nil && !refused(err, sandbox.ExecutionMissing) {
		return err
	}
	return d.haltTarget(ctx, r)
}

func (d *Driver) haltTarget(ctx context.Context, r *run) error {
	if _, err := d.actor(ctx, r); err != nil {
		return err
	}
	if err := d.checkLease(ctx, r.follower); err != nil {
		return err
	}
	return d.halt(ctx, r.turn.SessionID, r.turn.Sandbox, r.turn.SandboxUID)
}
