package api

import (
	"context"
	"encoding/json"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"aviary/supervisor/store"
)

// The activity extension tells a caller that asks for it what Aviary records
// of a turn beside what the protocol has a place for, such as what the agent
// thinks, the tools that it calls and its plan. The task of a turn has the
// turn's record in its metadata, under the extension's URI, as the API has
// it.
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
	if !found || !extensions.Requested(&activitySupport) {
		return false
	}
	extensions.Activate(&activitySupport)
	return true
}

// recorded returns the metadata of a turn's task for a caller of the
// activity extension: the turn as the API returns it, with the requests that
// wait for an answer, and with its items if withItems. The items of a turn
// that has not ended are what its events amount to so far.
func recorded(turn store.Turn, attachments []store.Attachment, items []json.RawMessage, waiting []store.Approval, withItems bool) (map[string]any, error) {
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
	return map[string]any{activityExtension: plain}, nil
}
