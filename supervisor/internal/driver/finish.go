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
		seen, stopped := d.confirmStop(ctx, r)
		if !stopped {
			return
		}
		// A turn that only waited for a person when its sandbox fell asleep
		// has done nothing that its record lacks.
		known := seen == sandbox.Asleep && d.onlyWaits(ctx, r)
		outcome.Unknown, outcome.Incomplete = !known, !known
	}
	if d.end(ctx, r, outcome) && failure.Reason == store.FailureSessionExpired {
		d.expireSession(ctx, turn.SessionID, turn.CreatedAt)
	}
}

// onlyWaits reports whether the turn, as far as its record goes, does nothing
// but wait for a person.
func (d *Driver) onlyWaits(ctx context.Context, r *run) bool {
	read, done := context.WithTimeout(ctx, storeTimeout)
	defer done()
	saved, record, err := d.store.RestoreTurn(read, r.turn.ID)
	if err != nil {
		slog.WarnContext(ctx, "read what a stopped turn did", "turn", r.turn.ID, "error", err)
		return false
	}
	return saved.Clock.Replay.Through == 0 && record.OnlyWaits()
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

// confirmStop reports whether nothing runs the turn any more, and the state of
// its sandbox then. A sandbox that lives is not reverted, which would undo the
// agent's files: its runner ends the harness alone. Without an answer by the
// deadline the session is quarantined, and keeps its place, until a sweep gets
// one.
func (d *Driver) confirmStop(ctx context.Context, r *run) (sandbox.State, bool) {
	until := *r.turn.Clock.Deadline
	quarantined := due(time.Now(), until)
	if quarantined {
		until = time.Now().Add(storeTimeout)
	}
	stopping, cancel := context.WithDeadline(ctx, until)
	defer cancel()
	pause := d.again()
	var err error
	for stopping.Err() == nil {
		var seen sandbox.Sandbox
		seen, err = d.stopTarget(stopping, r)
		if err == nil {
			err = d.settle(stopping, r, seen)
		}
		if err == nil {
			return seen.State, true
		}
		if errors.Is(err, store.ErrChanged) || ctx.Err() != nil {
			return "", false
		}
		if quarantined {
			break
		}
		if errors.Is(err, errActorChanged) || refused(err, sandbox.ExecutionMismatch) || refused(err, sandbox.SessionMismatch) || refused(err, sandbox.StaleTurn) || refused(err, sandbox.StaleControl) {
			write, done := context.WithTimeout(ctx, storeTimeout)
			err := d.store.QuarantineTurn(write, r.turn.Checkpoint)
			done()
			if err != nil {
				slog.WarnContext(ctx, "persist immediate quarantine", "turn", r.turn.ID, "error", err)
				return "", false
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
	return "", false
}

func (r *run) logQuarantine(ctx context.Context, err error) {
	if ctx.Err() == nil {
		slog.ErrorContext(ctx, "stop unconfirmed, session quarantined",
			"session", r.turn.SessionID, "turn", r.turn.ID, "reason", r.turn.Failure.Reason,
			"actor", r.turn.Sandbox, "actor_uid", r.turn.SandboxUID, "error", err)
	}
}

var errStopping = errors.New("the harness has not stopped yet")

// stopTarget returns the turn's sandbox once nothing in it runs the turn, and
// tells a runner that still does to end that. The stop is decided for good, so
// repeating it is safe, also after the deadline and by a follower that does
// not write the turn.
func (d *Driver) stopTarget(ctx context.Context, r *run) (sandbox.Sandbox, error) {
	seen, err := d.actor(ctx, r)
	switch {
	case errors.Is(err, sandbox.ErrNotFound):
		return sandbox.Sandbox{State: sandbox.Lost}, nil
	case err != nil:
		return sandbox.Sandbox{}, err
	case seen.State == sandbox.Lost, seen.State == sandbox.Crashed:
		return seen, nil
	case seen.State == sandbox.Asleep, seen.State == sandbox.FallingAsleep:
		// Nothing runs while it sleeps, and whoever wakes it next has the
		// runner stop what its snapshot kept of the turn: see awaken.
		// Suspending it again only waits for one that is still falling asleep.
		return d.sandboxes.Suspend(ctx, r.turn.Sandbox, false)
	case seen.State != sandbox.Running:
		// Its runner can be asked once it is awake: see finishWaking.
		return sandbox.Sandbox{}, errDisconnected
	}
	if err := d.checkLease(ctx, r.follower); err != nil {
		return sandbox.Sandbox{}, err
	}
	target := r.execution()
	target.Owner.ControlSeq = r.turn.Clock.StopControlSeq
	runner := d.sandboxes.Runner(r.turn.Sandbox)
	status, err := runner.Adopt(ctx, target)
	if err == nil && status.State != sandbox.Aborted && status.State != sandbox.Finished {
		status, err = runner.Stop(ctx, target, d.killAfter(*r.turn.Clock.Deadline))
	}
	switch {
	case refused(err, sandbox.ExecutionMissing):
		// The runner came back without the turn.
		return seen, nil
	case err != nil:
		return sandbox.Sandbox{}, err
	case status.State == sandbox.Aborted || status.State == sandbox.Finished:
		return seen, nil
	}
	return sandbox.Sandbox{}, errStopping
}

// settle records what became of a sandbox that died with the turn. A crashed
// one is reverted to its last snapshot for the session's next turn.
func (d *Driver) settle(ctx context.Context, r *run, seen sandbox.Sandbox) error {
	switch seen.State {
	case sandbox.Lost:
		return d.store.LoseSandbox(ctx, r.turn.SessionID, r.turn.SandboxUID)
	case sandbox.Crashed:
		if err := d.checkLease(ctx, r.follower); err != nil {
			return err
		}
		return d.revert(ctx, r.turn.SessionID, seen)
	}
	return nil
}
