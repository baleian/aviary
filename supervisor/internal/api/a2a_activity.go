package api

import (
	"context"
	"encoding/json"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

// The activity extension tells a caller that asks for it what Aviary records
// of a turn beside what the protocol has a place for, such as what the agent
// thinks, the tools that it calls and its plan. The task of a turn has the
// turn's record in its metadata, and the events of a stream have the turn's
// events in theirs, each under the extension's URI.
const activityExtension = "https://github.com/baleian/aviary/blob/main/docs/src/content/docs/reference/extensions/activity/v1.md"

// activitySupport is how an agent's card declares the extension.
var activitySupport = a2a.AgentExtension{
	URI:         activityExtension,
	Description: "Tells what the agent does in a turn as Aviary records it: what it thinks, its tool calls and its plan, among the rest.",
}

// tellsActivity reports whether the caller of the request asks for the
// activity extension.
func tellsActivity(ctx context.Context) bool {
	extensions, found := a2asrv.ExtensionsFrom(ctx)
	return found && extensions.Requested(&activitySupport)
}

// turnRecord describes a turn apart from its output items. Until the
// turn ends, Approvals holds its approval requests that wait for an answer,
// and Surfaces the surfaces on which calls wait: the task's status asks for
// the oldest of them.
type turnRecord struct {
	Excerpts         []v1.Excerpt `json:"excerpts,omitempty"`
	Revision         *int64       `json:"revision,omitempty"`
	NextItem         int          `json:"next_item,omitempty"`
	MoreMessages     bool         `json:"more_messages,omitempty"`
	LastMessageItem  int          `json:"last_message_item,omitempty"`
	WaitingItem      int          `json:"waiting_item,omitempty"`
	InitialMessageID string       `json:"initial_message_id,omitempty"`
	Sources          []v1.Excerpt `json:"sources,omitempty"`
	ID               string       `json:"id"`
	SessionID        string       `json:"session_id"`
	Seq              int          `json:"seq"`
	// Sender is the person or service that sent the turn's message, where
	// callers sign in.
	Sender     *sender        `json:"sender,omitempty"`
	State      string         `json:"state"`
	Execution  string         `json:"execution,omitempty"`
	CreatedAt  time.Time      `json:"created_at"`
	StartedAt  *time.Time     `json:"started_at,omitempty"`
	EndedAt    *time.Time     `json:"ended_at,omitempty"`
	StopReason *string        `json:"stop_reason,omitempty"`
	Failure    *store.Failure `json:"failure,omitempty"`
	Usage      *store.Usage   `json:"usage,omitempty"`
	// CancelledBy is the person or service that cancelled the turn, if it
	// ended cancelled at someone's request.
	CancelledBy     *sender             `json:"cancelled_by,omitempty"`
	Incomplete      bool                `json:"incomplete,omitempty"`
	Approvals       []json.RawMessage   `json:"approvals,omitempty"`
	Surfaces        []string            `json:"surfaces,omitempty"`
	SurfaceRequests []v1.SurfaceRequest `json:"surface_requests,omitempty"`
}

// sender is a person whom the record of a turn names, as the sender or the
// canceller of the turn, with the name that the store keeps for them.
type sender struct {
	Issuer  string `json:"issuer"`
	Subject string `json:"subject"`
	Name    string `json:"name,omitempty"`
}

// recorded returns the metadata of a turn's task for a caller of the
// activity extension: the turn's record, with its items if withItems, and
// with the names of the people whom it names.
func recorded(turn store.Turn, names named, items []turnrecord.Item, waiting []turnrecord.Request, withItems bool, contents taskContent) (map[string]any, error) {
	shown := turnRecord{
		InitialMessageID: contents.initial, Sources: contents.sources,
		ID: turn.ID.String(), SessionID: turn.SessionID.String(), Seq: turn.Seq, State: turnShown(turn).State, Execution: executionOf(turn),
		CreatedAt: turn.CreatedAt, StartedAt: turn.StartedAt, EndedAt: turn.EndedAt,
		StopReason: turn.StopReason, Failure: turn.Failure, Usage: turn.Usage, Incomplete: turn.RecordIncomplete,
	}
	if !turn.Sender.IsZero() {
		shown.Sender = &sender{Issuer: turn.Sender.Issuer, Subject: turn.Sender.Subject, Name: names.sender}
	}
	if turn.State == store.TurnCancelled && !turn.CancelledBy.IsZero() {
		shown.CancelledBy = &sender{Issuer: turn.CancelledBy.Issuer, Subject: turn.CancelledBy.Subject, Name: names.canceller}
	}
	if c := contents.card; c != nil {
		if withItems {
			shown.NextItem = c.NextItem
			if c.NextItem != 0 {
				shown.LastMessageItem = c.LastMessageItem
				shown.MoreMessages = c.Earlier
			}
			if c.EndedAt != nil || c.Partial() {
				shown.Revision = &c.Revision
			}
		}
		shown.Excerpts = append(shown.Excerpts, c.Excerpts...)
	}
	if withItems {
		for _, item := range items {
			excerpts, _ := item.Excerpts(shown.ID)
			shown.Excerpts = append(shown.Excerpts, excerpts...)
		}
	}
	if canAnswer(turn) {
		if len(waiting) > 0 {
			shown.WaitingItem = waiting[0].ItemSeq
		}
		shown.Surfaces, shown.SurfaceRequests = surfaceWaits(waiting)
		for _, request := range waiting {
			if request.Surface == "" {
				shown.Approvals = append(shown.Approvals, toolNumbers(request.Question))
			}
		}
	}
	encoded, err := json.Marshal(shown)
	if err != nil {
		return nil, err
	}
	// The bindings take metadata of plain values only.
	var plain map[string]any
	if err := json.Unmarshal(encoded, &plain); err != nil {
		return nil, err
	}
	// Items already have their wire representation. Decode them directly
	// instead of building a second JSON document with all the bodies.
	if withItems && len(items) != 0 {
		output := make([]any, len(items))
		for i, item := range items {
			if err := json.Unmarshal(displayItem(item.Item), &output[i]); err != nil {
				return nil, err
			}
		}
		plain["items"] = output
	}
	return map[string]any{activityExtension: plain}, nil
}

// telling returns the event of a stream with the turn's event that it tells
// in its metadata, for a caller of the activity extension. A piece of text
// that begins an item, rather than continues the turn's last, says so.
func telling(told a2a.Event, eventType, data string, begins bool) a2a.Event {
	var fields any
	// The event is one of the turn's own.
	raw := json.RawMessage(data)
	switch eventType {
	case turnrecord.ApprovalRequested, "tool.call", "tool.update":
		raw = toolNumbers(raw)
	}
	_ = json.Unmarshal(raw, &fields)
	if object, isObject := fields.(map[string]any); isObject && begins {
		object["begins"] = true
	}
	metadata := map[string]any{activityExtension: map[string]any{"type": eventType, "data": fields}}
	switch told := told.(type) {
	case *a2a.TaskStatusUpdateEvent:
		told.Metadata = metadata
	case *a2a.TaskArtifactUpdateEvent:
		told.Metadata = metadata
	}
	return told
}

// Reconstruct the final event from the committed outcome, even after stream expiry.
func lastOf(turn store.Turn, canceller string) (eventType, data string) {
	eventType, fields := events.Last(turn, canceller)
	fields.Execution = executionOf(turn)
	encoded, _ := json.Marshal(fields)
	return eventType, string(encoded)
}
