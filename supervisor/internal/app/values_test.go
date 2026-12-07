package app

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/driver"
)

// moved stands for a string that the runner moved out of a tool event, with
// the first bytes of the string as its head.
func moved(reference, whole string, head int) map[string]any {
	return map[string]any{"aviary_value": reference, "size": len(whole), "head": whole[:head]}
}

// outputOf returns the output of the turn's tool call with the ID, from the
// turn's items.
func outputOf(items []json.RawMessage, id string) any {
	for _, item := range items {
		var call struct {
			Type, ID string
			Output   any
		}
		if json.Unmarshal(item, &call) == nil && call.Type == "tool_call" && call.ID == id {
			return call.Output
		}
	}
	return nil
}

// outputsOf returns the output of the tool call t1 of the session's only
// turn, as the list of the session's turns has it, and as the turn has it.
func outputsOf(t *testing.T, s *supervisor, turns, turn string) (listed, whole any) {
	t.Helper()
	var list v1.Turns
	if status := s.request("GET", turns, "", &list); status != http.StatusOK || len(list.Turns) != 1 {
		t.Fatalf("GET %s: %d, %+v", turns, status, list)
	}
	var one v1.Turn
	if status := s.request("GET", turns+"/"+turn, "", &one); status != http.StatusOK {
		t.Fatalf("GET the turn: %d", status)
	}
	return outputOf(list.Turns[0].Items, "t1"), outputOf(one.Items, "t1")
}

// A string that the runner moved out of a tool event is kept in the object
// storage as the event passes. A client reads it whole while the turn runs
// and after it ends, and a preview has its head. A stream tells the event
// with the string's head, and an approval request with the string whole.
func TestStringsMovedOutOfToolEvents(t *testing.T) {
	t.Parallel()
	s := install(t, func(config *driver.Config) { config.PreviewBytes = 16 }).supervisor()
	remote := s.remote(s.agent(), a2a.TransportProtocolHTTPJSON, activity)
	stream := receiving(t, remote.SendStreamingMessage(context.Background(), &a2a.SendMessageRequest{Message: saying("", "run it")}))
	first := expect[*a2a.Task](stream)
	given := s.service.TurnWith(t, string(first.ID))
	output := strings.Repeat("0123456789", 20)
	content := strings.Repeat("abcdefghij", 20)
	given.Keep("1", output)
	given.Keep("2", content)

	given.Tell("started", started)
	expect[*a2a.TaskStatusUpdateEvent](stream)
	given.Tell("tool.call", map[string]any{"id": "t1", "title": "run", "status": "completed", "output": moved("1", output, 40)})
	told := expect[*a2a.TaskStatusUpdateEvent](stream)
	data, _ := told.Metadata[activity].(map[string]any)["data"].(map[string]any)
	if data["output"] != output[:40]+"... [160 more bytes cut]" {
		t.Errorf("the stream tells the output as %v, want its head", data["output"])
	}
	key := "/turns/" + string(first.ID) + "/values/1"
	eventually(t, "the object storage has the output", func() bool {
		for _, kept := range s.objects.Keys("aviary", "spaces/") {
			if strings.HasSuffix(kept, key) {
				value, _ := s.objects.Object("aviary", kept)
				return string(value) == output
			}
		}
		return false
	})

	turns := "/v1/sessions/" + first.ContextID + "/turns"
	head := output[:16] + "... [184 more bytes cut]"
	if listed, whole := outputsOf(t, s, turns, string(first.ID)); listed != head || whole != output {
		t.Errorf("the running turn's output is %v in the list and %v alone; want %q and the output whole", listed, whole, head)
	}

	given.Tell("approval.requested", map[string]any{
		"id":        "1",
		"tool_call": map[string]any{"id": "t2", "title": "write", "kind": "edit", "content": moved("2", content, 40)},
		"options":   []map[string]string{{"id": "once", "name": "Allow once", "kind": "allow_once"}},
	})
	asks := expect[*a2a.TaskStatusUpdateEvent](stream)
	if asks.Status.State != a2a.TaskStateInputRequired || len(asks.Status.Message.Parts) < 2 {
		t.Fatalf("status = %+v", asks.Status)
	}
	call, _ := asks.Status.Message.Parts[1].Data().(map[string]any)["toolCall"].(map[string]any)
	if call["content"] != content {
		t.Errorf("the stream asks about the tool call %v, want its content whole", call)
	}
	stream.ended()
	waits := task(t, remote, first.ID)
	record, _ := waits.Metadata[activity].(map[string]any)
	approvals, _ := record["approvals"].([]any)
	if len(approvals) != 1 || approvals[0].(map[string]any)["tool_call"].(map[string]any)["content"] != content {
		t.Errorf("the task's approval requests = %v, want the content whole", record["approvals"])
	}

	given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "cancelled"})
	given.Tell("finished", finished)
	eventually(t, "the turn is recorded", func() bool { return s.recorded(first.ID) })
	if listed, whole := outputsOf(t, s, turns, string(first.ID)); listed != head || whole != output {
		t.Errorf("the ended turn's output is %v in the list and %v alone; want %q and the output whole", listed, whole, head)
	}
	// The store's preview has the head, and no object of a moved string.
	id := uuid.MustParse(string(first.ID))
	items, err := s.store.ItemsOf(context.Background(), []uuid.UUID{id})
	if err != nil || len(items[id]) == 0 || !strings.Contains(string(items[id][0]), `"`+head+`"`) ||
		strings.Contains(string(items[id][0]), "aviary_value") {
		t.Errorf("the store has %s, %v; want the output's head cut to 16 bytes", items[id], err)
	}
}
