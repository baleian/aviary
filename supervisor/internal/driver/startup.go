package driver

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/google/uuid"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/objects"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

// The replay bound must come from the control command that attached this writer.
type attachment struct {
	runner *sandbox.Runner
	status sandbox.ExecutionStatus
}

// attempt returns an attachment, an error to retry, or neither to stop following.
func (d *Driver) attempt(ctx context.Context, r *run) (*attachment, error) {
	turn := r.turn
	running := turn.State == store.TurnRunning
	id := r.turn.Sandbox
	if id == "" && running {
		r.lose()
		return nil, nil
	}
	var pieces []piece
	var set setup
	if !running {
		var kept bool
		var err error
		pieces, kept, err = d.plan(ctx, turn.Message)
		switch {
		case errors.Is(err, objects.ErrNotFound):
			r.giveUp(store.Failure{Reason: store.FailureMessageLost, Message: "a file that the turn's message names is gone: send it again"})
			return nil, nil
		case err != nil:
			return nil, err
		case !kept:
			r.giveUp(store.Failure{Reason: store.FailureMessageLost, Message: "the turn's message is not kept: send it again"})
			return nil, nil
		}
		if set, err = d.setUp(ctx, turn); err != nil {
			if errors.Is(err, errHostNotAllowed) {
				r.giveUp(store.Failure{Reason: store.FailureHostNotAllowed, Message: err.Error()})
				return nil, nil
			}
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if id == "" {
		var err error
		if id, err = d.provide(ctx, r, set.egress); err != nil {
			return nil, fmt.Errorf("create sandbox: %w", err)
		}
	}
	seen, err := d.actor(ctx, r)
	if d.config.SessionEvents && !running && err == nil && (seen.State == sandbox.Running || seen.State == sandbox.Asleep) {
		setup, err := json.Marshal([]any{turn.Instructions, set.environment, set.servers, set.surfaces})
		if err != nil {
			return nil, err
		}
		fingerprint := sha256.Sum256(setup)
		ready, err := d.store.PrepareSession(ctx, turn.ID, r.follower.id, r.turn.SandboxUID, fingerprint[:])
		if errors.Is(err, store.ErrSessionLost) {
			r.giveUp(store.Failure{Reason: store.FailureSandboxLost, Message: err.Error()})
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if !ready {
			return nil, errors.New("waiting for session activity before starting the turn")
		}
	}
	switch {
	case errors.Is(err, errActorChanged):
		r.giveUp(store.Failure{Reason: store.FailureSandboxLost, Message: err.Error()})
		return nil, nil
	case errors.Is(err, sandbox.ErrNotFound), err == nil && seen.State == sandbox.Lost:
		if running {
			r.lose()
			return nil, nil
		}
		// The sandbox was lost after the session's last turn, or was never
		// created.
		gone := "the session's sandbox is gone"
		if err == nil {
			gone = "the session's sandbox is lost: " + seen.Message
		}
		slog.WarnContext(ctx, gone, "session", turn.SessionID, "sandbox", id)
		expired, err := d.expired(ctx, turn)
		if err != nil {
			return nil, fmt.Errorf("check session retention: %w", err)
		}
		cleared, err := d.deleteSandbox(ctx, turn.SessionID, id, r.turn.SandboxUID)
		if err != nil {
			return nil, err
		}
		if !cleared {
			return nil, store.ErrChanged
		}
		r.turn.Sandbox, r.turn.SandboxUID = "", ""
		if expired {
			r.giveUp(store.Failure{
				Reason:  store.FailureSessionExpired,
				Message: fmt.Sprintf("the session's previous message is older than %s and its sandbox is gone: the session has ended", d.config.Retention),
			})
			return nil, nil
		}
		// The next attempt creates a new one.
		return nil, errors.New(gone + "; creating a new one")
	case err != nil:
		return nil, fmt.Errorf("get sandbox: %w", err)
	case seen.State == sandbox.Crashed:
		// A turn that the sandbox had is lost with what it did. Giving the
		// turn up reverts the sandbox.
		if running {
			r.giveUp(store.Failure{Reason: store.FailureSandboxLost, Message: "the session's sandbox crashed: " + seen.Message})
			return nil, nil
		}
		// Reverted to its last snapshot, the sandbox sleeps, and the next
		// attempt wakes it.
		if err := d.checkLease(ctx, r.follower); err != nil {
			return nil, err
		}
		if err := d.halt(ctx, turn.SessionID, id, r.turn.SandboxUID); err != nil {
			return nil, fmt.Errorf("revert the crashed sandbox: %w", err)
		}
		return nil, errors.New("the session's sandbox crashed, and was reverted to its last snapshot")
	case seen.State == sandbox.Asleep:
		// Evacuation can put a Runner to sleep before it confirms a stop.
		if running && r.awaiting == awaitingUser && !r.cancelled() &&
			turn.Clock.Deadline == nil && turn.Clock.Replay.Through == 0 {
			return nil, errParked
		}
		if running {
			// A sleeping turn gave up its place. Answers and takeover must
			// compete for it before restoring the process.
			held, free, err := d.usePlace(ctx, turn.Sender, turn.SessionID, "", true)
			if err != nil {
				return nil, err
			}
			defer free()
			ctx = held
		}
		if err := d.checkLease(ctx, r.follower); err != nil {
			return nil, err
		}
		// A turn that its runner had goes on if the snapshot kept it, and is
		// reported lost by the runner otherwise.
		if !running {
			d.ready(ctx, turn.SessionID, turn.ID, events.SandboxWaking)
		}
		seen, err = d.sandboxes.Resume(ctx, id)
		switch {
		case errors.Is(err, sandbox.ErrNoWorker):
			// The sandbox lost its place after its turn was dispatched, for
			// example to another turn that made room. The next attempt tries
			// again.
			d.makeRoom(ctx)
			return nil, errors.New("no worker has room for the session's sandbox yet")
		case errors.Is(err, sandbox.ErrCrashed):
			return nil, errors.New("the session's sandbox crashed while it woke up")
		case err != nil:
			return nil, fmt.Errorf("wake sandbox: %w", err)
		}
		if seen.UID != r.turn.SandboxUID {
			return nil, errActorChanged
		}
		if seen.State != sandbox.Running {
			return nil, errors.New("sandbox not ready")
		}
	case seen.State != sandbox.Running:
		why := "the session's sandbox is not running yet"
		if seen.Message != "" {
			why += ": " + seen.Message
		}
		return nil, errors.New(why)
	}
	if err := d.recordSandbox(ctx, turn.SessionID, r.turn.SandboxUID, seen); err != nil {
		return nil, err
	}
	runner := d.sandboxes.Runner(id)
	if running {
		return d.adopt(ctx, r, runner)
	}
	// The agent's provider or the servers of its space may have changed
	// since the last turn.
	if err := d.checkLease(ctx, r.follower); err != nil {
		return nil, err
	}
	if err := d.sandboxes.SetEgress(ctx, id, set.egress); err != nil {
		return nil, fmt.Errorf("set the egress of the sandbox: %w", err)
	}
	prompt, err := d.give(ctx, runner, turn.Seq, pieces)
	switch {
	case errors.Is(err, objects.ErrNotFound):
		r.giveUp(store.Failure{Reason: store.FailureMessageLost, Message: "a file that the turn's message names is gone: send it again"})
		return nil, nil
	case errors.Is(err, sandbox.ErrNoRoom):
		r.giveUp(store.Failure{Reason: store.FailureRunner, Message: "the sandbox has no room for a file that the turn's message names"})
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("write the files of the turn's message: %w", err)
	}
	return d.prepare(ctx, r, runner, seen.LastAssignedGeneration, sandbox.Turn{
		SessionEvents: d.config.SessionEvents, Prompt: prompt, Instructions: turn.Instructions, Environment: set.environment, McpServers: set.servers,
		OutputLimit:       sandbox.OutputLimit{Events: store.MaxTurnEvents, Bytes: store.MaxTurnBytes},
		BatchMilliseconds: d.config.Batch.Milliseconds(), ResourcesMilliseconds: reporting.Milliseconds(),
		Surfaces: set.surfaces, Action: actionOf(turn.Message),
	})
}

// A missing sandbox expired only if the session was already past Retention
// when the message arrived. Time in the queue does not count.
func (d *Driver) expired(ctx context.Context, turn store.FollowedTurn) (bool, error) {
	if d.config.Retention == 0 {
		return false, nil
	}
	return d.store.SessionInactiveBefore(ctx, turn.SessionID, turn.Seq, turn.CreatedAt.Add(-d.config.Retention))
}

// provide creates the session's sandbox, which may reach what egress
// allows, and returns its name.
func (d *Driver) provide(ctx context.Context, r *run, egress sandbox.Egress) (string, error) {
	d.ready(ctx, r.turn.SessionID, r.turn.ID, events.SandboxStarting)
	name, uid, err := d.create(ctx, r.turn.SessionID, r.turn.Atespace, r.turn.Harness, egress)
	if err != nil {
		return "", err
	}
	r.turn.SandboxUID = uid
	r.turn.Sandbox = name
	return name, nil
}

// create creates the session's sandbox for the harness in the atespace,
// which may reach what egress allows, records it as the session's, and
// returns its ID.
func (d *Driver) create(ctx context.Context, sessionID uuid.UUID, atespace, harness string, egress sandbox.Egress) (string, string, error) {
	if !d.HasHarness(harness) {
		return "", "", fmt.Errorf("harness %s is not configured", harness)
	}
	name := sandbox.ID(atespace, sessionID)
	created, err := d.sandboxes.Create(ctx, sandbox.Request{Session: sessionID, Atespace: atespace, Harness: harness, Egress: egress})
	if err != nil {
		if created != "" {
			d.queueLateSandbox(ctx, sessionID, name, created)
		}
		return "", "", err
	}
	uid := created
	if uid == "" {
		// Another creator won. We can adopt its actor, but a failed
		// adoption does not authorize us to delete it.
		seen, err := d.sandboxes.Sandbox(ctx, name)
		if err != nil {
			return "", "", err
		}
		uid = seen.UID
	}
	ok, err := d.store.SetSandbox(ctx, sessionID, name, uid)
	if !ok && created != "" {
		d.queueLateSandbox(ctx, sessionID, name, created)
	}
	if err != nil {
		return "", "", err
	}
	if !ok {
		current, err := d.store.Session(ctx, sessionID)
		if err != nil {
			return "", "", err
		}
		if current.Sandbox != name || current.SandboxUID != uid {
			return "", "", store.ErrChanged
		}
	}
	slog.InfoContext(ctx, "sandbox created", "session", sessionID, "sandbox", name)
	return name, uid, nil
}
