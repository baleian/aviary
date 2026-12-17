package driver

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

// dispatching dispatches queued turns whenever it is woken, and at least
// every recheck, until ctx is done.
func (d *Driver) dispatching(ctx context.Context) {
	ticker := time.NewTicker(recheck)
	defer ticker.Stop()
	for {
		d.dispatch(ctx)
		select {
		case <-d.wake:
		case <-ticker.C:
		case <-ctx.Done():
			return
		}
	}
}

// dispatch dispatches the queued turns whose sandboxes have a place on a
// worker. The turn of a session whose sandbox is awake has one. Any other
// turn gets one before it leaves the queue, in the order of the queue: once
// a turn finds no worker with room, even after the idle sandboxes were put
// to sleep, the turns behind it that need room wait too.
func (d *Driver) dispatch(ctx context.Context) {
	d.expire(ctx)
	next, err := d.store.NextTurns(ctx, nextTurns)
	if err != nil {
		slog.ErrorContext(ctx, "read queued turns", "error", err)
		return
	}
	d.forgetSandboxTold(next)
	full := false
	for _, turn := range next {
		if turn.SandboxState != store.SandboxAwake {
			if full = full || !d.place(ctx, turn); full {
				continue
			}
		}
		taken, err := d.store.DispatchTurn(ctx, turn.TurnID)
		if err != nil {
			slog.ErrorContext(ctx, "dispatch turn", "turn", turn.TurnID, "error", err)
			continue
		}
		if !taken {
			continue
		}
		d.metrics.Dispatched(turn.Harness, turn.Waited)
		// If following fails here, a sweep takes the turn over.
		d.follow(ctx, turn.TurnID)
	}
}

// place wakes the queued turn's sandbox on a worker, creating it if the
// session has none, and reports whether a worker had room for it. Idle
// sandboxes are put to sleep, the longest idle first, until one has. A
// sandbox that cannot be created, or fails to wake up for another reason
// such as a crash, is left to the turn's follower.
func (d *Driver) place(ctx context.Context, turn store.QueuedTurn) bool {
	id, uid := turn.Sandbox, turn.SandboxUID
	// The turn's follower replaces a lost sandbox with a new one.
	state := events.SandboxWaking
	if id == "" || turn.SandboxState == store.SandboxLost {
		state = events.SandboxStarting
	}
	d.ready(ctx, turn.SessionID, turn.TurnID, state)
	if id == "" {
		created, createdUID, err := d.create(ctx, turn.SessionID, turn.Atespace, turn.Harness, sandbox.Egress{})
		if err != nil {
			slog.WarnContext(ctx, "create sandbox", "session", turn.SessionID, "error", err)
			return true
		}
		id, uid = created, createdUID
	}
	err := d.wakeUp(ctx, id, uid)
	for errors.Is(err, sandbox.ErrNoWorker) && d.makeRoom(ctx) {
		err = d.wakeUp(ctx, id, uid)
	}
	switch {
	case errors.Is(err, sandbox.ErrNoWorker):
		return false
	case err == nil:
		// The sandbox has its place even if its turn does not leave the
		// queue, as when it is cancelled meanwhile, and can make room then.
		if err := d.store.SetSandboxState(ctx, turn.SessionID, uid, store.SandboxAwake); err != nil {
			slog.ErrorContext(ctx, "record sandbox state", "session", turn.SessionID, "sandbox", id, "error", err)
		}
	}
	return true
}

// ready tells the session's clients that its sandbox is readied for the turn
// as state, events.SandboxStarting or events.SandboxWaking, unless this
// Supervisor told so already. A new sandbox that starts for the turn is
// starting until the turn's harness is ready, also as it wakes.
func (d *Driver) ready(ctx context.Context, sessionID, turnID uuid.UUID, state string) {
	d.mu.Lock()
	told := d.sandboxTold[turnID]
	if told == state || told == events.SandboxStarting {
		d.mu.Unlock()
		return
	}
	d.sandboxTold[turnID] = state
	d.mu.Unlock()
	d.tellSandbox(ctx, sessionID, turnID, state)
}

// readied tells the session's clients that its sandbox is no longer readied
// for the turn: events.SandboxReady once the turn's harness is ready, or
// events.SandboxEnded if the turn ended before.
func (d *Driver) readied(ctx context.Context, sessionID, turnID uuid.UUID, state string) {
	d.mu.Lock()
	delete(d.sandboxTold, turnID)
	d.mu.Unlock()
	d.tellSandbox(ctx, sessionID, turnID, state)
}

// forgetSandboxTold forgets what this Supervisor told of the sandboxes of
// turns that left the queue, of which next holds the head, unless it follows
// them.
func (d *Driver) forgetSandboxTold(next []store.QueuedTurn) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for turnID := range d.sandboxTold {
		_, mine := d.following[turnID]
		if !mine && !slices.ContainsFunc(next, func(turn store.QueuedTurn) bool { return turn.TurnID == turnID }) {
			delete(d.sandboxTold, turnID)
		}
	}
}

// tellSandbox tells the session's clients how its sandbox is readied for the
// turn. That only shows, so a failure is only logged.
func (d *Driver) tellSandbox(ctx context.Context, sessionID, turnID uuid.UUID, state string) {
	if err := d.events.TellSandbox(ctx, sessionID, events.SandboxTold{Turn: turnID, State: state}); err != nil {
		slog.ErrorContext(ctx, "tell how a sandbox is readied", "session", sessionID, "turn", turnID, "state", state, "error", err)
	}
}

// wakeUp wakes the sandbox up, and returns the attempt's error, or nil once a
// worker has taken the sandbox or placing has passed. The sandbox goes on
// waking up on the worker.
func (d *Driver) wakeUp(ctx context.Context, id, uid string) error {
	if _, err := d.lookupActor(ctx, id, uid); err != nil {
		return err
	}
	woken := make(chan error, 1)
	go func() { woken <- d.sandboxes.Resume(ctx, id) }()
	deadline := time.NewTimer(placing)
	defer deadline.Stop()
	look := time.NewTicker(booking)
	defer look.Stop()
	for {
		select {
		case err := <-woken:
			return err
		case <-look.C:
			if seen, err := d.sandboxes.Sandbox(ctx, id); err == nil && seen.State != sandbox.Asleep {
				return nil
			}
		case <-deadline.C:
			return nil
		}
	}
}

// makeRoom puts to sleep the sandbox that has been idle the longest, so that
// a turn that needs room gets it, and reports whether it did. The sandbox of
// a turn that waits for a person is idle too: its snapshot can keep the turn.
func (d *Driver) makeRoom(ctx context.Context) bool {
	idle, err := d.store.IdleSandboxes(ctx, 1)
	if err != nil {
		slog.ErrorContext(ctx, "list idle sandboxes", "error", err)
		return false
	}
	if len(idle) == 0 {
		return false
	}
	switch err := d.suspend(ctx, idle[0].SessionID, idle[0].Sandbox, idle[0].SandboxUID); {
	case err == nil:
		slog.InfoContext(ctx, "idle sandbox put to sleep to make room", "session", idle[0].SessionID, "sandbox", idle[0].Sandbox, "idle", idle[0].Idle.String())
		return true
	case !errors.Is(err, sandbox.ErrNotFound):
		slog.ErrorContext(ctx, "put idle sandbox to sleep to make room", "session", idle[0].SessionID, "sandbox", idle[0].Sandbox, "error", err)
	}
	return false
}
