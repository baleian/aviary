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

// Only one pass at a time competes for worker space. While it runs,
// keep dispatching turns whose sandboxes already have a worker.
func (d *Driver) dispatching(ctx context.Context) {
	ticker := time.NewTicker(recheck)
	defer ticker.Stop()
	placed := make(chan bool, 1)
	var current uuid.UUID
	var waiting []store.QueuedTurn
	var retry bool
	d.Wake()
	for ctx.Err() == nil {
		select {
		case <-d.wake:
			waiting = d.dispatchAwake(ctx, current)
		case <-ticker.C:
			waiting = d.dispatchAwake(ctx, current)
		case room := <-placed:
			current = uuid.Nil
			if !room {
				waiting = nil
				if retry {
					d.Wake()
				}
			}
		case <-ctx.Done():
			return
		}

		if current != uuid.Nil {
			// The wake may have freed a worker after placement checked.
			// Recheck the head of the queue once if this attempt fails.
			retry = true
			continue
		}
		if len(waiting) == 0 {
			continue
		}
		turn := waiting[0]
		waiting = waiting[1:]
		current = turn.TurnID
		retry = false
		d.inflight.Go(func() { placed <- d.placeAndDispatch(ctx, turn) })
	}
}

// Replace the pending queue on each read. A turn can be cancelled or
// dispatched elsewhere while another sandbox is being prepared.
func (d *Driver) dispatchAwake(ctx context.Context, current uuid.UUID) []store.QueuedTurn {
	d.expire(ctx)
	next, err := d.store.NextTurns(ctx, nextTurns)
	if err != nil {
		slog.ErrorContext(ctx, "read queued turns", "error", err)
		return nil
	}
	d.lastDispatch.Store(time.Now().UnixNano())
	d.forgetSandboxTold(next)
	waiting := next[:0]
	for _, turn := range next {
		if ctx.Err() != nil {
			return nil
		}
		if turn.TurnID == current {
			continue
		}
		if turn.SandboxState == store.SandboxAwake {
			d.dispatchTurn(ctx, turn)
		} else {
			waiting = append(waiting, turn)
		}
	}
	return waiting
}

func (d *Driver) placeAndDispatch(ctx context.Context, turn store.QueuedTurn) bool {
	if !d.place(ctx, turn) {
		return false
	}
	d.dispatchTurn(ctx, turn)
	return true
}

func (d *Driver) dispatchTurn(ctx context.Context, turn store.QueuedTurn) {
	at, err := d.store.DispatchTurn(ctx, turn.TurnID)
	if err != nil {
		slog.ErrorContext(ctx, "dispatch turn", "turn", turn.TurnID, "error", err)
		return
	}
	if at.IsZero() {
		return
	}
	d.metrics.Dispatched(turn.Harness, at.Sub(turn.QueuedSince))
	// If following fails here, a sweep takes the turn over.
	d.follow(ctx, turn.TurnID)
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
	err := d.wakeUp(ctx, turn.SessionID, id, uid)
	for errors.Is(err, sandbox.ErrNoWorker) && d.makeRoom(ctx) {
		err = d.wakeUp(ctx, turn.SessionID, id, uid)
	}
	return !errors.Is(err, sandbox.ErrNoWorker)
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
func (d *Driver) wakeUp(ctx context.Context, sessionID uuid.UUID, id, uid string) error {
	if _, err := d.lookupActor(ctx, id, uid); err != nil {
		return err
	}
	woken := make(chan error, 1)
	d.inflight.Go(func() {
		seen, err := d.sandboxes.Resume(ctx, id)
		if err == nil {
			err = d.recordSandbox(ctx, sessionID, uid, seen)
		}
		woken <- err
	})
	deadline := time.NewTimer(placing)
	defer deadline.Stop()
	look := time.NewTicker(booking)
	defer look.Stop()
	for {
		select {
		case err := <-woken:
			return err
		case <-ctx.Done():
			return ctx.Err()
		case <-look.C:
			seen, err := d.lookupActor(ctx, id, uid)
			if err != nil {
				return err
			}
			if stateOf(seen) == store.SandboxAwake {
				return d.recordSandbox(ctx, sessionID, uid, seen)
			}
		case <-deadline.C:
			return nil
		}
	}
}

// Try the longest idle sandboxes first. Substrate can still be busy
// with one of them. Bound the number of attempts per placement retry.
func (d *Driver) makeRoom(ctx context.Context) bool {
	const candidates = 8
	idle, err := d.store.IdleSandboxes(ctx, candidates)
	if err != nil {
		slog.ErrorContext(ctx, "list idle sandboxes", "error", err)
		return false
	}
	for _, each := range idle {
		switch err := d.suspend(ctx, each.SessionID, each.Sandbox, each.SandboxUID); {
		case err == nil:
			slog.InfoContext(ctx, "idle sandbox put to sleep to make room", "session", each.SessionID, "sandbox", each.Sandbox, "idle", each.Idle.String())
			return true
		case errors.Is(err, sandbox.ErrOperating), errors.Is(err, sandbox.ErrNotFound):
			continue
		case errors.Is(err, errNotIdle):
			// Another Supervisor may already be freeing this place.
			return false
		default:
			slog.ErrorContext(ctx, "put idle sandbox to sleep to make room", "session", each.SessionID, "sandbox", each.Sandbox, "error", err)
			return false
		}
	}
	return false
}
