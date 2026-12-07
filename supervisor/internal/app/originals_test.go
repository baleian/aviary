package app

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"

	"aviary/supervisor/internal/driver"
)

// original returns the original of the turn that the object storage keeps,
// and false if it keeps none.
func (i *installation) original(turn a2a.TaskID) (driver.Original, bool) {
	i.t.Helper()
	for _, key := range i.objects.Keys("aviary", "spaces/") {
		if !strings.HasSuffix(key, "/turns/"+string(turn)+".json.gz") {
			continue
		}
		object, _ := i.objects.Object("aviary", key)
		unzipped, err := gzip.NewReader(bytes.NewReader(object))
		if err != nil {
			i.t.Fatalf("the original %s is not gzipped: %v", key, err)
		}
		var original driver.Original
		if err := json.NewDecoder(unzipped).Decode(&original); err != nil {
			i.t.Fatalf("the original %s is not JSON: %v", key, err)
		}
		return original, true
	}
	return driver.Original{}, false
}

// recorded reports whether the store has the record of the turn.
func (i *installation) recorded(turn a2a.TaskID) bool {
	i.t.Helper()
	read, err := i.store.Turn(context.Background(), uuid.MustParse(string(turn)))
	if err != nil {
		i.t.Fatal(err)
	}
	return read.RecordedAt != nil
}

// The object storage keeps the original of an ended turn, under its space
// and its session: the message that began the turn, as its sender sent it,
// and every event of the turn, also those of which the record keeps only the
// last, such as the metadata of a tool call's updates.
func TestTheOriginalOfAnEndedTurnIsKept(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	remote := s.remote(s.agent(), a2a.TransportProtocolHTTPJSON)
	sent := tell(t, remote, saying("", "hello"))
	given := s.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)
	given.Tell("tool.call", map[string]any{"id": "t1", "title": "ls", "status": "in_progress"})
	given.Tell("tool.update", map[string]any{"id": "t1", "meta": map[string]any{"progress": "1 of 2"}})
	given.Tell("tool.update", map[string]any{"id": "t1", "meta": map[string]any{"progress": "2 of 2"}})
	given.Tell("tool.update", map[string]any{"id": "t1", "status": "completed", "meta": map[string]any{"exit_code": 0}})
	given.Tell("message.delta", map[string]string{"text": "Done."})
	given.Tell("finished", map[string]any{"stop_reason": "end_turn"})
	eventually(t, "the turn is recorded", func() bool { return s.recorded(sent.ID) })

	original, kept := s.original(sent.ID)
	if !kept {
		t.Fatalf("no original of the turn among %v", s.objects.Keys("aviary", ""))
	}
	keys := s.objects.Keys("aviary", "")
	if len(keys) != 1 || !strings.HasPrefix(keys[0], "spaces/") || !strings.Contains(keys[0], "/sessions/"+sent.ContextID+"/turns/") {
		t.Errorf("keys = %v, want the original under its space and its session", keys)
	}
	var message a2a.Message
	if original.Format != 1 || json.Unmarshal(original.Message, &message) != nil || len(message.Parts) != 1 || message.Parts[0].Text() != "hello" {
		t.Errorf("the original's format %d and message %s, want 1 and the message as it was sent", original.Format, original.Message)
	}
	var types []string
	var progress []string
	for _, event := range original.Events {
		types = append(types, event.Type)
		var told struct {
			Meta struct {
				Progress string `json:"progress"`
			} `json:"meta"`
		}
		if json.Unmarshal(event.Data, &told) == nil && told.Meta.Progress != "" {
			progress = append(progress, told.Meta.Progress)
		}
	}
	if got := strings.Join(types, " "); got != "turn.started tool.call tool.update tool.update tool.update message.delta turn.completed" {
		t.Errorf("the original's events = %s, want every event of the turn", got)
	}
	if got := strings.Join(progress, ", "); got != "1 of 2, 2 of 2" {
		t.Errorf("the metadata of the tool call's updates in the original = %q, want both", got)
	}
}

// While the object storage cannot be reached, the record of an ended turn is
// not written either, and a later sweep writes both.
func TestTheRecordWaitsForTheOriginal(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	remote := s.remote(s.agent(), a2a.TransportProtocolHTTPJSON)
	sent := tell(t, remote, saying("", "hello"))
	given := s.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)
	given.Tell("message.delta", map[string]string{"text": "Hi!"})
	s.objects.Down(true)
	given.Tell("finished", map[string]any{"stop_reason": "end_turn"})
	eventually(t, "the turn completes", func() bool { return task(t, remote, sent.ID).Status.State == a2a.TaskStateCompleted })
	if s.recorded(sent.ID) {
		t.Error("the turn is recorded without its original")
	}
	s.objects.Down(false)
	eventually(t, "a sweep writes the record", func() bool { return s.recorded(sent.ID) })
	if original, kept := s.original(sent.ID); !kept || len(original.Events) == 0 {
		t.Errorf("the original = %+v, %v; want it kept with the record", original, kept)
	}
}
