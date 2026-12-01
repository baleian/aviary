package api

import (
	"context"
	"encoding/json"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"aviary/supervisor/events"
	"aviary/supervisor/store"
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

// turnRecord is the record of a turn: the turn with its attachments and its
// items. Until the turn ends, Approvals holds its approval requests that
// wait for an answer, and Surfaces the surfaces that its agent waits on.
type turnRecord struct {
	store.Turn
	Attachments []store.Attachment `json:"attachments,omitempty"`
	Items       []json.RawMessage  `json:"items"`
	Approvals   []json.RawMessage  `json:"approvals,omitempty"`
	Surfaces    []string           `json:"surfaces,omitempty"`
}

// recorded returns the metadata of a turn's task for a caller of the
// activity extension: the turn's record, with the requests that wait for an
// answer, and with its items if withItems. The items of a turn that has not
// ended are what its events amount to so far. A turn that waits in the
// queue also has position, its place there, unless it is 0.
func recorded(turn store.Turn, attachments []store.Attachment, items []json.RawMessage, waiting []store.Approval, position int, withItems bool) (map[string]any, error) {
	record := turnRecord{Turn: reported(turn), Attachments: attachments, Items: append([]json.RawMessage{}, items...)}
	for _, request := range waiting {
		if request.Kind == store.AskedSurface {
			record.Surfaces = append(record.Surfaces, store.SurfaceOf(request.Request))
		} else {
			record.Approvals = append(record.Approvals, request.Request)
		}
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}
	// The bindings take metadata of plain values only.
	var plain map[string]any
	if err := json.Unmarshal(encoded, &plain); err != nil {
		return nil, err
	}
	if !withItems {
		delete(plain, "items")
	}
	if turn.State == store.TurnQueued && position > 0 {
		plain["position"] = float64(position)
	}
	return map[string]any{activityExtension: plain}, nil
}

// telling returns the event of a stream with the turn's event that it tells
// in its metadata, for a caller of the activity extension. A piece of text
// that begins an item, rather than continues the turn's last, says so.
func telling(told a2a.Event, eventType, data string, begins bool) a2a.Event {
	var fields any
	// The event is one of the turn's own.
	_ = json.Unmarshal([]byte(data), &fields)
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

// lastOf returns the last event of the ended turn, which is made of the
// turn's record, as the event log has it unless it lost the event.
func lastOf(turn store.Turn) (eventType, data string) {
	eventType, fields := events.Last(turn)
	// The fields are plain values.
	encoded, _ := json.Marshal(fields)
	return eventType, string(encoded)
}
