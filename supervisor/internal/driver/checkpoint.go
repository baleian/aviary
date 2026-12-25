package driver

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/google/uuid"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

func rememberedBy(data json.RawMessage) (*store.Remembered, error) {
	var told struct {
		Before *store.Remembered
	}
	if err := json.Unmarshal(data, &told); err != nil {
		return nil, err
	}
	return told.Before, nil
}

func runnerOutcome(event sandbox.Event) (*store.Outcome, json.RawMessage, error) {
	if event.Name == "failed" {
		var failure store.Failure
		if err := json.Unmarshal(event.Data, &failure); err != nil {
			return nil, nil, err
		}
		switch failure.Reason {
		case store.FailureHarness, store.FailureResume, store.FailureRunner, store.FailureOutputLimit:
		default:
			failure.Reason = store.FailureRunner
		}
		return &store.Outcome{Failure: failure}, nil, nil
	}
	var told struct {
		StopReason string `json:"stop_reason"`
		Usage      *store.Usage
		Context    json.RawMessage
	}
	if json.Unmarshal(event.Data, &told) != nil || told.StopReason == "" {
		return nil, nil, errors.New("invalid finished event")
	}
	return &store.Outcome{StopReason: told.StopReason, Usage: told.Usage}, told.Context, nil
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

// tellTitle tells the session's clients the title that its harness gives the
// conversation, as data, from the session's runner, says. The session does
// not take it: that is for a client to decide. Data without one is dropped,
// as tellContext drops it.
func (d *Driver) tellTitle(ctx context.Context, session uuid.UUID, data json.RawMessage) error {
	var told events.TitleTold
	if json.Unmarshal(data, &told) != nil || told.Title == "" {
		slog.WarnContext(ctx, "drop a title that is none", "session", session)
		return nil
	}
	return d.events.TellTitle(ctx, session, told)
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
