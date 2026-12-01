package api

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/store"
)

// The turn that a task has for a caller of the activity extension is as the
// API reports it: a turn that has left the queue is running, whether or not
// a Supervisor follows it yet. A turn that waits in the queue also has its
// place there.
func TestRecordedTurn(t *testing.T) {
	turn := store.Turn{ID: uuid.New(), SessionID: uuid.New(), Seq: 2, State: store.TurnDispatching, Text: "hello", CreatedAt: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	waiting := []store.Approval{
		{ID: "1", Kind: store.AskedApproval, Request: json.RawMessage(`{"id": "1", "options": []}`)},
		{ID: "2", Kind: store.AskedSurface, Request: json.RawMessage(`{"id": "mail", "request": "2"}`)},
	}
	metadata, err := recorded(turn, nil, []json.RawMessage{json.RawMessage(`{"type": "message", "text": "Hi."}`)}, waiting, 2, true)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"id": turn.ID.String(), "session_id": turn.SessionID.String(), "seq": 2.0, "state": "running", "text": "hello",
		"created_at": "2026-12-01T09:00:00Z",
		"items":      []any{map[string]any{"type": "message", "text": "Hi."}},
		"approvals":  []any{map[string]any{"id": "1", "options": []any{}}},
		"surfaces":   []any{"mail"},
	}
	if record := metadata[activityExtension]; len(metadata) != 1 || !reflect.DeepEqual(record, want) {
		t.Errorf("the turn is recorded as %+v, want %+v", record, want)
	}
	// A turn without items has none, and a list without the tasks' artifacts
	// does not say.
	bare, err := recorded(turn, nil, nil, nil, 0, true)
	if err != nil || !reflect.DeepEqual(bare[activityExtension].(map[string]any)["items"], []any{}) {
		t.Errorf("a turn without items is recorded as %+v: %v", bare, err)
	}
	listed, err := recorded(turn, nil, nil, nil, 0, false)
	if _, has := listed[activityExtension].(map[string]any)["items"]; err != nil || has {
		t.Errorf("a turn of a list without artifacts is recorded as %+v: %v", listed, err)
	}
	// Only a turn in the queue has a place there, if its events told one.
	turn.State = store.TurnQueued
	for position, want := range map[int]any{2: 2.0, 0: nil} {
		queued, err := recorded(turn, nil, nil, nil, position, false)
		if place := queued[activityExtension].(map[string]any)["position"]; err != nil || place != want {
			t.Errorf("a queued turn at %d is recorded with the position %v, want %v: %v", position, place, want, err)
		}
	}
}
