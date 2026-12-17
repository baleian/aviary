package driver

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

// passed are the runner events that are passed on to clients. Since the
// sandbox is not trusted, no other event of the runner is.
var passed = map[string]bool{
	"message.delta":      true,
	"thought.delta":      true,
	"tool.call":          true,
	"tool.update":        true,
	"plan.update":        true,
	"session.update":     true,
	"mcp.unsupported":    true,
	"approval.requested": true,
	"approval.resolved":  true,
	"surface.update":     true,
	"surface.waiting":    true,
	"surface.answered":   true,
	"surface.cancelled":  true,
}

// record records an event of the turn's runner. The event may have been
// recorded already, by this or another Supervisor. record returns how the
// turn ended, if the event ends it.
func (d *Driver) record(ctx context.Context, r *run, event sandbox.Event) (*store.Outcome, error) {
	turn := r.turn
	wrong := &store.Outcome{Failure: store.Failure{
		Reason: store.FailureRunner, Message: fmt.Sprintf("the runner sent an invalid %q event", event.Name),
	}}
	data := event.Data
	switch event.Name {
	case "started":
		// The runner tells the turn that it ran before, which is as far as
		// the harness remembers the session.
		var told struct {
			Before *struct {
				Turn    uuid.UUID `json:"turn"`
				Left    bool      `json:"left"`
				Waiting string    `json:"waiting"`
			} `json:"before"`
		}
		if json.Unmarshal(data, &told) != nil {
			return wrong, nil
		}
		var remembered *store.Remembered
		if before := told.Before; before != nil {
			remembered = &store.Remembered{Turn: before.Turn, Left: before.Left, Waiting: before.Waiting}
		}
		startup, first, err := d.store.StartTurn(ctx, turn.ID, r.follower.id, remembered)
		if err != nil {
			return nil, err
		}
		if first {
			d.metrics.Started(turn.Harness, startup)
			d.readied(ctx, turn.SessionID, turn.ID, events.SandboxReady)
		}
		r.turn.Clock.Started = true
		return nil, d.events.Receive(ctx, turn.ID, event.Seq, events.TurnStarted, struct{}{})
	case "finished":
		var told struct {
			StopReason string       `json:"stop_reason"`
			Usage      *store.Usage `json:"usage"`
			// The context, where the harness told none in the turn.
			Context json.RawMessage `json:"context"`
		}
		if json.Unmarshal(data, &told) != nil || told.StopReason == "" {
			return wrong, nil
		}
		if told.Context != nil {
			if err := d.tellContext(ctx, turn, told.Context); err != nil {
				return nil, err
			}
		}
		return &store.Outcome{StopReason: told.StopReason, Usage: told.Usage}, nil
	case "failed":
		var failure store.Failure
		if json.Unmarshal(data, &failure) != nil {
			return wrong, nil
		}
		switch failure.Reason {
		case store.FailureHarness, store.FailureResume, store.FailureRunner:
		default:
			failure.Reason = store.FailureRunner
		}
		return &store.Outcome{Failure: failure}, nil
	case "context.update":
		if err := d.tellContext(ctx, turn, data); err != nil {
			return nil, err
		}
	case "resources.update":
		if err := d.tellResources(ctx, turn, data); err != nil {
			return nil, err
		}
	case "approval.requested", "approval.resolved", "surface.waiting", "surface.answered", "surface.cancelled":
		var asked struct {
			ID      string  `json:"id"`
			Request *string `json:"request"`
		}
		surface := strings.HasPrefix(event.Name, "surface.")
		if json.Unmarshal(data, &asked) != nil || asked.ID == "" || surface && (asked.Request == nil || *asked.Request == "") {
			return wrong, nil
		}
		if event.Name == "approval.requested" || event.Name == "surface.waiting" {
			request := asked.ID
			if surface {
				request = *asked.Request
			}
			// Recorded before the event is passed on, so that the sandbox
			// of a turn that a client sees waiting may sleep.
			waiting, err := d.beginWaiting(ctx, turn.ID, r.follower.id, event.Seq, request)
			if err != nil {
				return nil, err
			}
			if waiting && r.awaiting != awaitingRunner {
				r.awaiting = awaitingUser
			}
			if surface && waiting {
				r.surface = time.Now()
			}
			break
		}
		if err := d.events.Receive(ctx, turn.ID, event.Seq, event.Name, data); err != nil {
			return nil, err
		}
		if surface {
			r.surface = time.Time{}
		}
		// Only the runner's confirmations survive losing the log.
		requests, err := d.requests(ctx, r)
		if err != nil || !requests.resolved {
			return nil, err
		}
		return nil, d.store.ConfirmWaiting(ctx, turn.ID, r.follower.id, event.Seq)
	}
	if !passed[event.Name] {
		return nil, d.events.Receive(ctx, turn.ID, event.Seq, "", nil)
	}
	return nil, d.events.Receive(ctx, turn.ID, event.Seq, event.Name, data)
}

// beginWaiting distinguishes a late copy from a replay after log loss.
// Only the next message missing from the log can restore the latest wait.
// Receive handles any gap before that message.
func (d *Driver) beginWaiting(ctx context.Context, turnID, writer uuid.UUID, seq uint64, request string) (bool, error) {
	if began, err := d.store.BeginWaiting(ctx, turnID, writer, seq, request); err != nil || began {
		return began, err
	}
	for {
		wait, err := d.store.Waiting(ctx, turnID)
		if err != nil {
			return false, err
		}
		if wait.WriterID != writer {
			return false, store.ErrChanged
		}
		if wait.Event != seq {
			return false, err
		}
		received, err := d.events.Received(ctx, turnID)
		if err != nil || received+1 != seq {
			return false, err
		}
		if restored, err := d.store.RestoreWaiting(ctx, wait, request); err != nil || restored {
			return restored, err
		}
	}
}

// tellContext tells the session's clients how full the context of its
// harness is, as data, from the turn's runner, says. What the context is
// only shows, so data that does not tell it is dropped, and the turn goes
// on.
func (d *Driver) tellContext(ctx context.Context, turn store.FollowedTurn, data json.RawMessage) error {
	var told events.ContextTold
	if json.Unmarshal(data, &told) != nil {
		slog.WarnContext(ctx, "drop a context that is not one", "turn", turn.ID)
		return nil
	}
	return d.events.TellContext(ctx, turn.SessionID, told)
}

// tellResources tells the session's clients how much of the CPU and memory
// of its sandbox is in use, as data, from the turn's runner, says. Data that
// does not tell it is dropped, as tellContext drops it.
func (d *Driver) tellResources(ctx context.Context, turn store.FollowedTurn, data json.RawMessage) error {
	var told events.ResourcesTold
	if json.Unmarshal(data, &told) != nil || told.CPU.Used < 0 || told.CPU.Limit < 0 {
		slog.WarnContext(ctx, "drop resources that are none", "turn", turn.ID)
		return nil
	}
	return d.events.TellResources(ctx, turn.SessionID, told)
}
