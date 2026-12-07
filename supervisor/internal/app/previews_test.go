package app

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/driver"
)

// longOutput is a tool's output that is longer than the previews of the
// tests.
var longOutput = strings.Repeat("0123456789", 10)

// endedWithLongTexts runs a turn whose message and tool output are longer
// than the store's previews, and returns its task once its record is
// written.
func endedWithLongTexts(t *testing.T, s *supervisor, remote *a2aclient.Client) *a2a.Task {
	t.Helper()
	sent := tell(t, remote, saying("", "please read this long message"))
	given := s.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)
	given.Tell("tool.call", map[string]any{"id": "t1", "title": "cat", "status": "completed", "output": longOutput})
	given.Tell("message.delta", map[string]string{"text": "Done."})
	given.Tell("finished", map[string]any{"stop_reason": "end_turn"})
	eventually(t, "the turn is recorded", func() bool { return s.recorded(sent.ID) })
	return sent
}

// shown returns the text of the turn's message and the output of its tool
// call.
func shown(t *testing.T, turn v1.Turn) (said, output string) {
	t.Helper()
	var message a2a.Message
	if json.Unmarshal(turn.Message, &message) == nil && len(message.Parts) == 1 {
		said = message.Parts[0].Text()
	}
	for _, item := range turn.Items {
		var call struct {
			Type, Output string
		}
		if json.Unmarshal(item, &call) == nil && call.Type == "tool_call" {
			output = call.Output
		}
	}
	return said, output
}

// The store keeps a preview of an ended turn, with each text cut to the
// installation's preview size. A list of turns has their previews, from the
// store alone, unless the client asks for them whole, and a turn is whole,
// from its original.
func TestTheStoreKeepsAPreviewOfEndedTurns(t *testing.T) {
	t.Parallel()
	s := install(t, func(config *driver.Config) { config.PreviewBytes = 16 }).supervisor()
	agent := s.agent()
	sent := endedWithLongTexts(t, s, s.remote(agent, a2a.TransportProtocolHTTPJSON))
	id := uuid.MustParse(string(sent.ID))

	read, err := s.store.Turn(context.Background(), id)
	if err != nil || !read.RecordCut {
		t.Errorf("the recorded turn = %+v, %v; want its record cut", read, err)
	}
	messages, _ := s.store.MessagesOf(context.Background(), []uuid.UUID{id})
	items, _ := s.store.ItemsOf(context.Background(), []uuid.UUID{id})
	if !strings.Contains(string(messages[id]), `"please read this... [13 more bytes cut]"`) ||
		!strings.Contains(string(items[id][0]), `"0123456789012345... [84 more bytes cut]"`) {
		t.Errorf("the store has %s and %s, want texts cut to 16 bytes", messages[id], items[id])
	}

	turns := "/v1/sessions/" + sent.ContextID + "/turns"
	whole := [2]string{"please read this long message", longOutput}
	cut := [2]string{"please read this... [13 more bytes cut]", "0123456789012345... [84 more bytes cut]"}
	for query, want := range map[string][2]string{"": cut, "?preview=true": cut, "?preview=false": whole} {
		var listed v1.Turns
		if status := s.request("GET", turns+query, "", &listed); status != http.StatusOK || len(listed.Turns) != 1 {
			t.Fatalf("GET %s%s: %d, %+v", turns, query, status, listed)
		}
		if said, output := shown(t, listed.Turns[0]); [2]string{said, output} != want {
			t.Errorf("GET %s%s: the message %q and output %q, want %q", turns, query, said, output, want)
		}
	}
	var one v1.Turn
	if status := s.request("GET", turns+"/"+string(sent.ID), "", &one); status != http.StatusOK || one.ID != string(sent.ID) {
		t.Fatalf("GET the turn: %d, %+v", status, one)
	}
	if said, output := shown(t, one); [2]string{said, output} != whole {
		t.Errorf("GET the turn: the message %q and output %q, want %q", said, output, whole)
	}
	for _, query := range []string{"?preview=yes", "?preview=1"} {
		if code := s.refused(http.StatusBadRequest, "GET", turns+query, ""); code != "invalid_request" {
			t.Errorf("GET %s: %s, want invalid_request", query, code)
		}
	}
	other := tell(t, s.remote(agent, a2a.TransportProtocolHTTPJSON), saying("", "another session"))
	s.refused(http.StatusNotFound, "GET", "/v1/sessions/"+other.ContextID+"/turns/"+string(sent.ID), "")
	s.refused(http.StatusNotFound, "GET", turns+"/"+uuid.NewString(), "")

	// A2A tells the turn whole.
	described := task(t, s.remote(agent, a2a.TransportProtocolHTTPJSON, activity), sent.ID)
	if len(described.History) == 0 || described.History[0].Parts[0].Text() != "please read this long message" {
		t.Errorf("the task's history = %+v, want the message whole", described.History)
	}
	record, _ := described.Metadata[activity].(map[string]any)
	if calls, _ := record["items"].([]any); len(calls) == 0 || calls[0].(map[string]any)["output"] != longOutput {
		t.Errorf("the task's items = %v, want the tool's output whole", record["items"])
	}
}

// A list of turns has a turn that has not ended with each text cut as the
// store's preview of it will be, and the turn itself is whole.
func TestThePreviewOfARunningTurn(t *testing.T) {
	t.Parallel()
	s := install(t, func(config *driver.Config) { config.PreviewBytes = 16 }).supervisor()
	sent := tell(t, s.remote(s.agent(), a2a.TransportProtocolHTTPJSON), saying("", "please read this long message"))
	given := s.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)
	given.Tell("tool.call", map[string]any{"id": "t1", "title": "cat", "status": "completed", "output": longOutput})
	turns := "/v1/sessions/" + sent.ContextID + "/turns"
	eventually(t, "the preview of the running turn has its tool call", func() bool {
		var listed v1.Turns
		s.request("GET", turns, "", &listed)
		if len(listed.Turns) != 1 {
			return false
		}
		said, output := shown(t, listed.Turns[0])
		return said == "please read this... [13 more bytes cut]" && output == "0123456789012345... [84 more bytes cut]"
	})
	turn := turns + "/" + string(sent.ID)
	var whole v1.Turn
	if status := s.request("GET", turn, "", &whole); status != http.StatusOK {
		t.Fatalf("GET the running turn: %d", status)
	}
	if said, output := shown(t, whole); said != "please read this long message" || output != longOutput {
		t.Errorf("the running turn whole = %q, %q", said, output)
	}
}

// Without the original of a turn, as after a lifecycle rule of the bucket
// deleted it, a client reads the preview.
func TestAPreviewStandsInForALostOriginal(t *testing.T) {
	t.Parallel()
	s := install(t, func(config *driver.Config) { config.PreviewBytes = 16 }).supervisor()
	sent := endedWithLongTexts(t, s, s.remote(s.agent(), a2a.TransportProtocolHTTPJSON))
	for _, key := range s.objects.Keys("aviary", "spaces/") {
		s.objects.Remove("aviary", key)
	}
	var one v1.Turn
	if status := s.request("GET", "/v1/sessions/"+sent.ContextID+"/turns/"+string(sent.ID), "", &one); status != http.StatusOK {
		t.Fatalf("GET the turn: %d", status)
	}
	if said, output := shown(t, one); said != "please read this... [13 more bytes cut]" || output != "0123456789012345... [84 more bytes cut]" {
		t.Errorf("the turn without its original = %q, %q; want the preview", said, output)
	}
}

// A turn whose record cut nothing is read from the store alone, even while
// the object storage cannot be reached.
func TestAWholeRecordNeedsNoOriginal(t *testing.T) {
	t.Parallel()
	s := install(t, func(config *driver.Config) { config.PreviewBytes = 4096 }).supervisor()
	sent := endedWithLongTexts(t, s, s.remote(s.agent(), a2a.TransportProtocolHTTPJSON))
	s.objects.Down(true)
	var listed v1.Turns
	if status := s.request("GET", "/v1/sessions/"+sent.ContextID+"/turns", "", &listed); status != http.StatusOK || len(listed.Turns) != 1 {
		t.Fatalf("GET the turns: %d, %+v", status, listed)
	}
	if said, output := shown(t, listed.Turns[0]); said != "please read this long message" || output != longOutput {
		t.Errorf("the turn = %q, %q; want it whole", said, output)
	}
}
