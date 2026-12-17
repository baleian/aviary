package driver

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

// orphaned is the age after which a sandbox that its session does not
// reference is deleted. A younger one may not be recorded for its session
// yet.
func (d *Driver) orphaned() time.Duration {
	return 30 * d.config.Sweep
}

// look compares the sandboxes with what the sessions record. It deletes the
// sandboxes that their sessions do not reference and those of sessions that
// have ended or expired, puts idle sandboxes to sleep, and reverts crashed
// sandboxes. It also corrects the recorded state of a sandbox that something
// else has put to sleep, woken or deleted, and puts to sleep the sandboxes
// whose workers go away, and deletes the snapshots of ended sessions that are
// no longer kept. Sandboxes of sessions that the store does not know are left
// alone.
func (d *Driver) look(ctx context.Context) {
	d.evacuate(ctx)
	// The sessions are read first, so that a sandbox that is not listed is
	// gone, not new.
	sessions, err := d.store.SessionsWithSandbox(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "list sessions with a sandbox", "error", err)
		return
	}
	d.compare(ctx, sessions)
	if d.config.Idle > 0 {
		d.lull(ctx)
	}
	d.drop(ctx)
}

// compare brings the sandboxes in line with sessions, the sessions that had
// a sandbox when they were read.
func (d *Driver) compare(ctx context.Context, sessions []store.Session) {
	atespaces, err := d.store.SpaceAtespaces(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "list the atespaces of spaces", "error", err)
		return
	}
	sandboxes, err := d.sandboxes.Sandboxes(ctx, atespaces)
	if err != nil {
		slog.ErrorContext(ctx, "list sandboxes", "error", err)
		return
	}
	recorded := make(map[string]store.Session, len(sessions))
	for _, session := range sessions {
		recorded[session.Sandbox] = session
	}
	for _, made := range sandboxes {
		session, found := recorded[made.Name]
		delete(recorded, made.Name)
		if !found {
			// The session got the sandbox after the sessions were read, or
			// does not reference it.
			sessionID, err := uuid.Parse(made.Session)
			if err != nil {
				continue
			}
			session, err = d.store.Session(ctx, sessionID)
			switch {
			case errors.Is(err, store.ErrNotFound):
				continue
			case err != nil:
				slog.ErrorContext(ctx, "read sandbox session", "sandbox", made.Name, "error", err)
				continue
			case session.Sandbox != made.Name:
				d.reap(ctx, sessionID, made)
				continue
			}
		}
		d.tend(ctx, session, made)
	}
	for _, session := range recorded {
		d.tend(ctx, session, sandbox.Sandbox{Name: session.Sandbox, State: sandbox.Lost})
	}
}

// evacuate puts to sleep, durably, the sandboxes whose workers are going
// away, so that their snapshots outlive the workers. A sandbox whose snapshot
// keeps its processes continues its turn on its next worker.
func (d *Driver) evacuate(ctx context.Context) {
	atespaces, err := d.store.SpaceAtespaces(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "list the atespaces of spaces", "error", err)
		return
	}
	names, err := d.sandboxes.Draining(ctx, atespaces)
	if err != nil {
		slog.ErrorContext(ctx, "list sandboxes of workers that go away", "error", err)
		return
	}
	for _, name := range names {
		if err := d.sandboxes.Suspend(ctx, name, true); err != nil && !errors.Is(err, sandbox.ErrNotFound) {
			slog.ErrorContext(ctx, "put to sleep a sandbox whose worker goes away", "sandbox", name, "error", err)
			continue
		}
		slog.InfoContext(ctx, "sandbox put to sleep, since its worker goes away", "sandbox", name)
	}
}

// tend brings the session's sandbox and its recorded state in line. made is
// the sandbox as it was listed, lost if it was not.
func (d *Driver) tend(ctx context.Context, session store.Session, made sandbox.Sandbox) {
	switch {
	case session.EndedAt != nil:
		if err := d.discard(ctx, session, true); err != nil {
			slog.ErrorContext(ctx, "delete sandbox of ended session", "session", session.ID, "sandbox", made.Name, "error", err)
			return
		}
		slog.InfoContext(ctx, "sandbox of ended session deleted", "session", session.ID, "sandbox", made.Name)
	case d.config.Retention > 0 && time.Since(session.ActiveAt) >= d.config.Retention &&
		d.expireSession(ctx, session.ID, session.ActiveAt):
	case made.State == sandbox.Lost || made.UID != session.SandboxUID:
		d.lose(ctx, session)
	case made.State == sandbox.Crashed:
		d.recover(ctx, session, made)
	default:
		d.correct(ctx, session, made)
	}
}

// expireSession leaves a session alone if a message came since the check,
// even if the new turn has already ended.
func (d *Driver) expireSession(ctx context.Context, id uuid.UUID, lastActive time.Time) bool {
	session, err := d.store.ExpireSession(ctx, id, lastActive)
	if errors.Is(err, store.ErrSessionBusy) {
		return false
	}
	if err != nil {
		slog.ErrorContext(ctx, "end expired session", "session", id, "error", err)
		return false
	}
	if session.EndedAt == nil {
		return false
	}
	if session.Sandbox != "" {
		if err := d.discard(ctx, session, true); err != nil {
			slog.ErrorContext(ctx, "delete sandbox of expired session", "session", id, "error", err)
			return true
		}
	}
	slog.InfoContext(ctx, "session expired", "session", id, "sandbox", session.Sandbox)
	return true
}

// recover reverts a sandbox that crashed while no turn ran in it, so that it
// sleeps at its last snapshot and the session's next turn wakes it. A session
// with a turn that has not ended is left to that turn.
func (d *Driver) recover(ctx context.Context, session store.Session, made sandbox.Sandbox) {
	last, err := d.store.Turns(ctx, session.ID, math.MaxInt32, 1)
	if err != nil {
		slog.ErrorContext(ctx, "read last turn of session", "session", session.ID, "error", err)
		return
	}
	if len(last) > 0 && last[0].EndedAt == nil {
		return
	}
	if err := d.sandboxes.Revert(ctx, made.Name); err != nil {
		slog.ErrorContext(ctx, "revert crashed sandbox", "session", session.ID, "sandbox", made.Name, "error", err)
		return
	}
	if err := d.store.SetSandboxState(ctx, session.ID, session.SandboxUID, store.SandboxAsleep); err != nil {
		slog.ErrorContext(ctx, "record sandbox state", "session", session.ID, "sandbox", made.Name, "error", err)
		return
	}
	slog.WarnContext(ctx, "crashed sandbox reverted to its last snapshot", "session", session.ID, "sandbox", made.Name, "crash", made.Message)
}

// lose records that the session's sandbox is lost. A session with a turn
// that has not ended is left to that turn, which finds the sandbox gone.
func (d *Driver) lose(ctx context.Context, session store.Session) {
	if session.SandboxState == store.SandboxLost {
		return
	}
	last, err := d.store.Turns(ctx, session.ID, math.MaxInt32, 1)
	if err != nil {
		slog.ErrorContext(ctx, "read last turn of session", "session", session.ID, "error", err)
		return
	}
	if len(last) > 0 && last[0].EndedAt == nil {
		return
	}
	// A turn may have created the sandbox again since the sandboxes were
	// listed.
	seen, err := d.sandboxes.Sandbox(ctx, session.Sandbox)
	switch {
	case errors.Is(err, sandbox.ErrNotFound):
	case err != nil:
		slog.ErrorContext(ctx, "read sandbox", "session", session.ID, "sandbox", session.Sandbox, "error", err)
		return
	case seen.State != sandbox.Lost && seen.UID == session.SandboxUID:
		return
	}
	if err := d.store.SetSandboxState(ctx, session.ID, session.SandboxUID, store.SandboxLost); err != nil {
		slog.ErrorContext(ctx, "record sandbox state", "session", session.ID, "sandbox", session.Sandbox, "error", err)
		return
	}
	slog.WarnContext(ctx, "sandbox lost", "session", session.ID, "sandbox", session.Sandbox)
}

// reap deletes a sandbox that its session does not reference: a Supervisor
// stopped between creating it and recording it, or deleting it failed.
func (d *Driver) reap(ctx context.Context, sessionID uuid.UUID, made sandbox.Sandbox) {
	if time.Since(made.Created) < d.orphaned() {
		return
	}
	slog.WarnContext(ctx, "deleting orphaned sandbox", "session", sessionID, "sandbox", made.Name)
	// Only the listed sandbox: the session may have a new one with the same
	// name by now.
	if err := d.sandboxes.Delete(ctx, made.Name, made.UID); err != nil {
		slog.ErrorContext(ctx, "delete orphaned sandbox", "sandbox", made.Name, "error", err)
	}
}

// lull puts to sleep the sandboxes that have been idle for Idle: those whose
// sessions have not run a turn for that long, and those of the turns that
// have waited that long for a person. A turn that is given
// to a sandbox right between the check and the suspension sleeps with it: the
// follower of the turn then wakes the sandbox again, and the turn goes on if
// the snapshot kept it.
func (d *Driver) lull(ctx context.Context) {
	idle, err := d.store.IdleSandboxes(ctx, lulled)
	if err != nil {
		slog.ErrorContext(ctx, "list idle sandboxes", "error", err)
		return
	}
	for _, each := range idle {
		if each.Idle < d.config.Idle {
			return
		}
		switch err := d.suspend(ctx, each.SessionID, each.Sandbox, each.SandboxUID); {
		case err == nil:
			slog.InfoContext(ctx, "idle sandbox put to sleep", "session", each.SessionID, "sandbox", each.Sandbox, "idle", each.Idle.String())
		case !errors.Is(err, sandbox.ErrNotFound):
			slog.ErrorContext(ctx, "put idle sandbox to sleep", "session", each.SessionID, "sandbox", each.Sandbox, "error", err)
		}
	}
}

// suspend puts the session's sandbox to sleep, and records that it is
// asleep.
func (d *Driver) suspend(ctx context.Context, sessionID uuid.UUID, name, uid string) error {
	if _, err := d.lookupActor(ctx, name, uid); err != nil {
		return err
	}
	if err := d.sandboxes.Suspend(ctx, name, false); err != nil {
		return err
	}
	return d.store.SetSandboxState(ctx, sessionID, uid, store.SandboxAsleep)
}

// halt stops what runs in the session's sandbox by reverting it to its last
// snapshot, and records that it is asleep: what the sandbox did since is
// lost.
func (d *Driver) halt(ctx context.Context, sessionID uuid.UUID, name, uid string) error {
	if err := d.sandboxes.Revert(ctx, name); err != nil {
		return err
	}
	return d.store.SetSandboxState(ctx, sessionID, uid, store.SandboxAsleep)
}

// stateOf returns whether the sandbox, as it was read, is awake or asleep, or
// "" if it has crashed or is lost.
func stateOf(seen sandbox.Sandbox) string {
	switch seen.State {
	case sandbox.Asleep:
		return store.SandboxAsleep
	case sandbox.Running, sandbox.Starting:
		return store.SandboxAwake
	}
	return ""
}

// correct records the state of the session's sandbox if the session records
// another, as after something else has put the sandbox to sleep or woken it.
func (d *Driver) correct(ctx context.Context, session store.Session, made sandbox.Sandbox) {
	if state := stateOf(made); state == "" || state == session.SandboxState {
		return
	}
	// The session may record what happened after made was read.
	seen, err := d.sandboxes.Sandbox(ctx, made.Name)
	if err != nil {
		if !errors.Is(err, sandbox.ErrNotFound) {
			slog.ErrorContext(ctx, "read sandbox", "session", session.ID, "sandbox", made.Name, "error", err)
		}
		return
	}
	state := stateOf(seen)
	if seen.UID != session.SandboxUID || state == "" || state == session.SandboxState {
		return
	}
	if err := d.store.SetSandboxState(ctx, session.ID, session.SandboxUID, state); err != nil {
		slog.ErrorContext(ctx, "record sandbox state", "session", session.ID, "sandbox", made.Name, "error", err)
		return
	}
	slog.InfoContext(ctx, "sandbox state corrected", "session", session.ID, "sandbox", made.Name, "state", state)
}
