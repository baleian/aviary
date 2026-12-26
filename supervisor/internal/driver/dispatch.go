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
	var sender store.Person
	var waiting []store.QueuedTurn
	var retry, revisit bool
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
				if sender.IsZero() {
					waiting = nil
				} else {
					waiting = slices.DeleteFunc(waiting, func(t store.QueuedTurn) bool { return t.Sender == sender })
				}
				// Finish trying other senders before rereading. An
				// immediate wake can make two full senders spin.
				revisit = revisit || retry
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
			if revisit {
				revisit = false
				d.Wake()
			}
			continue
		}
		turn := waiting[0]
		waiting = waiting[1:]
		current = turn.TurnID
		sender = turn.Sender
		retry = false
		d.inflight.Go(func() { placed <- d.placeAndDispatch(ctx, turn) })
	}
}

// Replace the pending queue on each read. A turn can be cancelled or
// dispatched elsewhere while another sandbox is being prepared.
func (d *Driver) dispatchAwake(ctx context.Context, current uuid.UUID) []store.QueuedTurn {
	d.expire(ctx)
	var places int
	if total, err := d.sandboxes.WorkerPlaces(ctx, ""); err == nil {
		places = d.senderPlaces(total)
	}
	next, err := d.store.NextTurns(ctx, nextTurns, places)
	if err != nil {
		slog.ErrorContext(ctx, "read queued turns", "error", err)
		return nil
	}
	d.lastDispatch.Store(time.Now().UnixNano())
	d.forgetSandboxTold(next)
	waiting := next[:0]
	full := map[store.Person]bool{}
	for _, turn := range next {
		if ctx.Err() != nil {
			return nil
		}
		if turn.TurnID == current || full[turn.Sender] {
			continue
		}
		if turn.SandboxState == store.SandboxAwake {
			if !d.tryDispatch(ctx, turn, false) {
				// An idle user wait may be reclaimable. Keep the suspend
				// RPC off the loop that dispatches awake sandboxes.
				waiting = append(waiting, turn)
				full[turn.Sender] = true
			}
		} else {
			waiting = append(waiting, turn)
		}
	}
	return waiting
}

// A refusal skips the rest of this sender's candidates in this pass.
func (d *Driver) placeAndDispatch(ctx context.Context, turn store.QueuedTurn) bool {
	return d.tryDispatch(ctx, turn, true)
}

func (d *Driver) tryDispatch(ctx context.Context, turn store.QueuedTurn, reclaim bool) bool {
	p, err := d.reserve(ctx, turn.Sender, turn.SessionID, &turn, "")
	switch {
	case errors.Is(err, store.ErrChanged), errors.Is(err, sandbox.ErrNoWorker):
		// Another session of this sender may use a smaller harness.
		return true
	case errors.Is(err, store.ErrWorkerLimit):
		if reclaim && d.makeRoomFor(ctx, turn.Sender) {
			d.Wake()
		}
		return false
	case err != nil:
		slog.ErrorContext(ctx, "reserve worker place", "turn", turn.TurnID, "error", err)
		return false
	}
	var token *uuid.UUID
	if p != nil {
		token = &p.token
	}
	awake := turn.SandboxState == store.SandboxAwake
	if !awake && !d.place(ctx, turn) {
		d.releasePlace(ctx, p)
		return false
	}
	at, err := d.store.DispatchReserved(ctx, turn.TurnID, awake, token)
	if p != nil {
		p.stop()
		<-p.done
	}
	if err != nil {
		slog.ErrorContext(ctx, "dispatch turn", "turn", turn.TurnID, "error", err)
		return false
	}
	if !at.IsZero() {
		d.metrics.Dispatched(turn.Harness, at.Sub(turn.QueuedSince))
		// If following fails here, a sweep takes the turn over.
		d.follow(ctx, turn.TurnID)
	}
	return true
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
	setup, cancel := context.WithTimeout(ctx, placing)
	defer cancel()
	if id == "" {
		created, createdUID, err := d.create(setup, turn.SessionID, turn.Atespace, turn.Harness, sandbox.Egress{})
		if err != nil {
			// The reply may have been lost. The follower retries with
			// the same session-derived name and checks the recorded UID.
			slog.WarnContext(ctx, "create sandbox", "session", turn.SessionID, "error", err)
			return true
		}
		id, uid = created, createdUID
	}
	err := d.wakeUp(ctx, turn.SessionID, id, uid)
	for errors.Is(err, sandbox.ErrNoWorker) && d.makeRoom(ctx) {
		err = d.wakeUp(ctx, turn.SessionID, id, uid)
	}
	if errors.Is(err, sandbox.ErrNoWorker) {
		return false
	}
	// Until here the turn waited for a worker, which can take long.
	d.ready(ctx, turn.SessionID, turn.TurnID, state)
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

// wakeUp waits only for a worker assignment. The follower checks the
// sandbox again if the assignment is still unknown when the wait ends.
func (d *Driver) wakeUp(ctx context.Context, sessionID uuid.UUID, id, uid string) error {
	check, cancel := context.WithTimeout(ctx, placing)
	defer cancel()
	if _, err := d.lookupActor(check, id, uid); err != nil {
		return err
	}
	woken := make(chan error, 1)
	d.inflight.Go(func() {
		// Resume includes the restore, which can outlive the placement
		// check but must still stop on shutdown or a stalled worker.
		resume, done := context.WithTimeout(ctx, d.startupLimit())
		defer done()
		seen, err := d.sandboxes.Resume(resume, id)
		if err == nil {
			err = d.recordSandbox(resume, sessionID, uid, seen)
		}
		woken <- err
		if err != nil {
			return
		}
		// The turn can end before it gets to its runner.
		if err := d.endEarlier(resume, sessionID, id); err != nil {
			slog.WarnContext(ctx, "tell a woken runner which turns have ended", "session", sessionID, "sandbox", id, "error", err)
		}
	})
	look := time.NewTicker(booking)
	defer look.Stop()
	for {
		var err error
		select {
		case err = <-woken:
			return err
		case <-check.Done():
			err = ctx.Err()
		case <-look.C:
			var seen sandbox.Sandbox
			seen, err = d.lookupActor(check, id, uid)
			if err == nil {
				if stateOf(seen) == store.SandboxAwake {
					return d.recordSandbox(check, sessionID, uid, seen)
				}
				continue
			}
		}
		// A worker refusal may have arrived during the last lookup.
		select {
		case result := <-woken:
			return result
		default:
			return err
		}
	}
}

// Try the longest idle sandboxes first. Substrate can still be busy
// with one of them. Bound the number of attempts per placement retry.
func (d *Driver) makeRoom(ctx context.Context) bool {
	return d.makeRoomFor(ctx, store.Person{})
}

func (d *Driver) makeRoomFor(ctx context.Context, sender store.Person) bool {
	const candidates = 8
	idle, err := d.store.ReclaimableSandboxes(ctx, candidates, sender)
	if err != nil {
		slog.ErrorContext(ctx, "list idle sandboxes", "error", err)
		return false
	}
	for _, each := range idle {
		switch err := d.sleepSandbox(ctx, each.SessionID, each.Sandbox, each.SandboxUID, true); {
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
