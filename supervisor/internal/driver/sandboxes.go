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

// orphaned is the age after which a sandbox that its session does not
// reference is deleted. A younger one may not be recorded for its session
// yet.
func (d *Driver) orphaned() time.Duration {
	return 30 * d.config.Sweep
}

// look reconciles the sessions with Substrate and retires idle resources.
func (d *Driver) look(ctx context.Context) {
	d.evacuate(ctx)
	// Read sessions first so a concurrent creation cannot appear to be a loss.
	sessions, err := d.store.SessionsWithSandbox(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "list sessions with a sandbox", "error", err)
		return
	}
	d.compare(ctx, sessions)
	if d.config.Idle > 0 {
		d.lull(ctx)
	}
}

// compare consumes the session index. Keep only discrepancies across
// pages and act on them after every atespace has been listed successfully.
func (d *Driver) compare(ctx context.Context, recorded map[string]store.SandboxSession) {
	atespaces, err := d.store.SpaceAtespaces(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "list the atespaces of spaces", "error", err)
		return
	}
	var pending []sandbox.Sandbox
	err = d.sandboxes.WalkSandboxes(ctx, atespaces, func(made sandbox.Sandbox) {
		if row, ok := recorded[made.Name]; ok && d.upToDate(row, made) {
			delete(recorded, made.Name)
			return
		}
		pending = append(pending, made)
	})
	if err != nil {
		slog.ErrorContext(ctx, "list sandboxes", "error", err)
		return
	}
	for _, made := range pending {
		if ctx.Err() != nil {
			return
		}
		if row, ok := recorded[made.Name]; ok {
			delete(recorded, made.Name)
			d.tend(ctx, row.Session(made.Name), made)
		} else {
			d.unrecorded(ctx, made)
		}
	}
	for name, row := range recorded {
		if ctx.Err() != nil {
			return
		}
		d.tend(ctx, row.Session(name), sandbox.Sandbox{Name: name, State: sandbox.Lost})
	}
}

func (d *Driver) upToDate(row store.SandboxSession, made sandbox.Sandbox) bool {
	return row.EndedAt == nil && !d.sessionExpired(row.ActiveAt) &&
		made.UID == row.UID && made.Version <= row.Version && stateOf(made) != "" && made.State != sandbox.Waking
}

// A session may have attached its sandbox since the scan. Never reap
// sandboxes belonging to sessions this installation does not know.
func (d *Driver) unrecorded(ctx context.Context, made sandbox.Sandbox) {
	sessionID, err := uuid.Parse(made.Session)
	if err != nil {
		return
	}
	session, err := d.store.Session(ctx, sessionID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return
	case err != nil:
		slog.ErrorContext(ctx, "read sandbox session", "sandbox", made.Name, "error", err)
	case session.Sandbox != made.Name:
		d.reap(ctx, sessionID, made)
	default:
		d.tend(ctx, session, made)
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
	assignments, err := d.sandboxes.Draining(ctx, atespaces)
	if err != nil {
		slog.ErrorContext(ctx, "list sandboxes of workers that go away", "error", err)
		return
	}
	for _, assignment := range assignments {
		name := assignment.Name
		current, err := d.lookupActor(ctx, name, assignment.UID)
		if err != nil || current.Worker != assignment.Worker || current.State != sandbox.Running && current.State != sandbox.FallingAsleep {
			continue
		}
		seen, err := d.sandboxes.Suspend(ctx, name, true)
		if errors.Is(err, sandbox.ErrNotFound) || errors.Is(err, sandbox.ErrOperating) {
			// It is gone, or the next pass looks at it again.
			continue
		}
		if err != nil {
			slog.ErrorContext(ctx, "put to sleep a sandbox whose worker goes away", "sandbox", name, "error", err)
			continue
		}
		if id, err := uuid.Parse(current.Session); err == nil {
			if err := d.recordSandbox(ctx, id, assignment.UID, seen); err != nil {
				slog.ErrorContext(ctx, "record evacuated sandbox", "sandbox", name, "error", err)
			}
		}
		slog.InfoContext(ctx, "sandbox put to sleep, since its worker goes away", "sandbox", name)
	}
}

func (d *Driver) sessionExpired(active time.Time) bool {
	return d.config.Retention > 0 && time.Since(active) >= d.config.Retention
}

// tend brings the session's sandbox and its recorded state in line. made is
// the sandbox as it was listed, lost if it was not.
func (d *Driver) tend(ctx context.Context, session store.Session, made sandbox.Sandbox) {
	switch {
	case session.EndedAt != nil:
		if err := d.discard(ctx, session); err != nil {
			slog.ErrorContext(ctx, "delete sandbox of ended session", "session", session.ID, "sandbox", made.Name, "error", err)
			return
		}
		slog.InfoContext(ctx, "sandbox of ended session deleted", "session", session.ID, "sandbox", made.Name)
	case d.sessionExpired(session.ActiveAt) && d.expireSession(ctx, session.ID, session.ActiveAt):
	case made.State == sandbox.Lost || made.UID != session.SandboxUID:
		d.lose(ctx, session)
	case made.State == sandbox.Crashed:
		d.recover(ctx, session, made)
	case made.State == sandbox.Waking:
		// A restore can take long, and other sandboxes do not wait for it.
		d.inflight.Go(func() { d.finishWaking(ctx, session, made) })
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
		if err := d.discard(ctx, session); err != nil {
			slog.ErrorContext(ctx, "delete sandbox of expired session", "session", id, "error", err)
			return true
		}
	}
	slog.InfoContext(ctx, "session expired", "session", id, "sandbox", session.Sandbox)
	return true
}

// A later queued turn may have been cancelled while an earlier one is
// still running. Leave recovery to that turn's writer.
func (d *Driver) canRepair(ctx context.Context, sessionID uuid.UUID) bool {
	busy, err := d.store.HasUnfinishedTurn(ctx, sessionID)
	if err != nil {
		slog.ErrorContext(ctx, "check for an unfinished turn", "session", sessionID, "error", err)
		return false
	}
	return !busy
}

// finishWaking goes on with waking the sandbox up. Whoever began that may be
// gone, as a person who left or a Supervisor that ended, and until it is awake
// nothing can put it back to sleep.
func (d *Driver) finishWaking(ctx context.Context, session store.Session, made sandbox.Sandbox) {
	seen, err := d.lookupActor(ctx, made.Name, session.SandboxUID)
	if err != nil || seen.State != sandbox.Waking || seen.Version != made.Version {
		return
	}
	switch _, err := d.awaken(ctx, session.ID, seen); {
	case err == nil:
		// A queued turn may wait for its place.
		d.Wake()
	case !errors.Is(err, sandbox.ErrOperating):
		slog.WarnContext(ctx, "finish waking a sandbox up", "session", session.ID, "sandbox", made.Name, "error", err)
	}
}

// awaken wakes the session's sandbox up, unless it was seen awake, and returns
// it as it is then. Whatever needs a sandbox awake comes through here. A
// snapshot can hold a turn that was stopped while it slept, so the runner hears
// which turns have ended before anything uses the sandbox.
func (d *Driver) awaken(ctx context.Context, sessionID uuid.UUID, seen sandbox.Sandbox) (sandbox.Sandbox, error) {
	ctx, done := context.WithTimeout(ctx, d.waking())
	defer done()
	name, uid := seen.Name, seen.UID
	if seen.State != sandbox.Running {
		var err error
		if seen, err = d.sandboxes.Resume(ctx, name); err != nil {
			return sandbox.Sandbox{}, err
		}
	}
	if err := d.recordSandbox(ctx, sessionID, uid, seen); err != nil {
		return sandbox.Sandbox{}, err
	}
	return seen, d.endEarlier(ctx, sessionID, name)
}

// recover reverts a crashed sandbox so the next turn wakes it at its last snapshot.
func (d *Driver) recover(ctx context.Context, session store.Session, made sandbox.Sandbox) {
	if !d.canRepair(ctx, session.ID) {
		return
	}
	seen, err := d.lookupActor(ctx, made.Name, session.SandboxUID)
	if err != nil || seen.State != sandbox.Crashed || seen.Version != made.Version {
		return
	}
	if err := d.revert(ctx, session.ID, seen); err != nil {
		slog.ErrorContext(ctx, "revert crashed sandbox", "session", session.ID, "sandbox", made.Name, "error", err)
		return
	}
}

func (d *Driver) lose(ctx context.Context, session store.Session) {
	if session.SandboxState == store.SandboxLost || !d.canRepair(ctx, session.ID) {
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
	if err := d.store.LoseSandbox(ctx, session.ID, session.SandboxUID); err != nil {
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
		case !errors.Is(err, sandbox.ErrNotFound) && !errors.Is(err, errNotIdle) && !errors.Is(err, sandbox.ErrOperating):
			slog.ErrorContext(ctx, "put idle sandbox to sleep", "session", each.SessionID, "sandbox", each.Sandbox, "error", err)
		}
	}
}

var errNotIdle = errors.New("sandbox is no longer idle")

// Reserve only voluntary sleep. A worker evacuation or a forced stop
// must still be able to interrupt a workspace.
func (d *Driver) suspend(ctx context.Context, sessionID uuid.UUID, name, uid string) error {
	return d.sleepSandbox(ctx, sessionID, name, uid, false)
}

func (d *Driver) sleepSandbox(ctx context.Context, sessionID uuid.UUID, name, uid string, pressure bool) error {
	lease := max(storeTimeout, d.lease())
	sleep, cancel := context.WithTimeout(ctx, lease)
	defer cancel()
	begin := d.store.BeginSandboxSleep
	if pressure {
		begin = d.store.BeginReclaim
	}
	until, err := begin(sleep, sessionID, uid, lease)
	if err != nil {
		return err
	}
	if until.IsZero() {
		return errNotIdle
	}
	// Nobody else can use the sandbox until this is over, so from here on it
	// does not stand in line for the database.
	sleep = store.Internal(sleep)
	defer func() {
		release, done := toEnd(ctx)
		defer done()
		if next, err := d.store.EndSandboxSleep(release, sessionID, uid, until); err != nil {
			slog.ErrorContext(ctx, "release sandbox sleep reservation", "sandbox", name, "error", err)
		} else if next.State == store.TurnQueued {
			d.Wake()
		} else if next.State == store.TurnRunning {
			if err := d.events.AnnounceAnswer(release, next.ID); err != nil {
				slog.WarnContext(ctx, "check input after sleep", "turn", next.ID, "error", err)
			}
		}
	}()
	if _, err := d.lookupActor(sleep, name, uid); err != nil {
		return err
	}
	seen, err := d.sandboxes.Suspend(sleep, name, false)
	if err != nil {
		return err
	}
	return d.recordSandbox(sleep, sessionID, uid, seen)
}

// revert takes a crashed sandbox back to its last snapshot, for which nothing
// else is a reason: that undoes what the agent did since. Whatever ran in the
// sandbox ends with why it crashed, as far as that is known.
func (d *Driver) revert(ctx context.Context, sessionID uuid.UUID, crashed sandbox.Sandbox) error {
	reason := ""
	if crashed.OutOfMemory() {
		reason = store.FailureOutOfMemory
	}
	if err := d.store.LoseActivity(ctx, sessionID, crashed.UID, reason); err != nil {
		return err
	}
	seen, err := d.sandboxes.Revert(ctx, crashed.Name)
	if err != nil {
		return err
	}
	d.metrics.Crashed(crashed.OutOfMemory())
	slog.WarnContext(ctx, "crashed sandbox reverted to its last snapshot", "session", sessionID, "sandbox", crashed.Name, "crash", crashed.Message)
	return d.recordSandbox(ctx, sessionID, crashed.UID, seen)
}

// crash returns the failure of a turn whose sandbox crashed under it.
func (d *Driver) crash(harness string, crashed sandbox.Sandbox) store.Failure {
	if !crashed.OutOfMemory() {
		return store.Failure{Reason: store.FailureSandboxLost, Message: "the session's sandbox crashed: " + crashed.Message}
	}
	size := "memory"
	limits := d.config.Harnesses[harness].Resources.Limits
	if memory := limits.Memory(); !memory.IsZero() {
		size = memory.String() + " of memory"
	}
	return store.Failure{Reason: store.FailureOutOfMemory, Message: "the session's sandbox ran out of its " + size +
		", and its files went back to when it last slept: have the agent do less at once, or give its harness a larger sandbox"}
}

// The result belongs to the actor that Substrate operated on, which
// may have replaced the actor seen before the RPC.
func (d *Driver) recordSandbox(ctx context.Context, sessionID uuid.UUID, uid string, seen sandbox.Sandbox) error {
	if seen.UID != uid || uid == "" {
		return errActorChanged
	}
	state := stateOf(seen)
	if state == "" {
		return sandbox.ErrOperating
	}
	return d.store.SetSandboxState(ctx, sessionID, uid, seen.Version, state)
}

// stateOf returns whether the sandbox, as it was read, is awake or asleep, or
// "" if it has crashed or is lost.
func stateOf(seen sandbox.Sandbox) string {
	switch seen.State {
	case sandbox.Asleep:
		return store.SandboxAsleep
	case sandbox.Running, sandbox.Waking, sandbox.FallingAsleep:
		return store.SandboxAwake
	}
	return ""
}

// When the listing disagrees with the session, recheck the actor. The
// version check at write time also covers changes after this last read.
func (d *Driver) correct(ctx context.Context, session store.Session, made sandbox.Sandbox) {
	if made.Version <= session.SandboxVersion || stateOf(made) == "" || session.SandboxState == store.SandboxLost {
		return
	}
	seen := made
	if stateOf(made) != session.SandboxState {
		var err error
		seen, err = d.lookupActor(ctx, made.Name, session.SandboxUID)
		if err != nil {
			if !errors.Is(err, sandbox.ErrNotFound) && !errors.Is(err, errActorChanged) {
				slog.ErrorContext(ctx, "read sandbox", "session", session.ID, "sandbox", made.Name, "error", err)
			}
			return
		}
		if stateOf(seen) == "" {
			return
		}
	}
	if err := d.recordSandbox(ctx, session.ID, session.SandboxUID, seen); err != nil {
		slog.ErrorContext(ctx, "record sandbox state", "session", session.ID, "sandbox", made.Name, "error", err)
	}
}
