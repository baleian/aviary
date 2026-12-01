package events

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestRecord(t *testing.T) {
	type event struct{ kind, data string }
	tests := []struct {
		name   string
		events []event
		items  []string
	}{
		{
			name: "message deltas are merged",
			events: []event{
				{messageDelta, `{"text": "Hel", "message_id": "m1"}`},
				{messageDelta, `{"text": "lo", "message_id": "m1"}`},
			},
			items: []string{`{"type":"message","text":"Hello"}`},
		},
		{
			name: "new message ID starts a new item",
			events: []event{
				{messageDelta, `{"text": "one", "message_id": "m1"}`},
				{messageDelta, `{"text": "two", "message_id": "m2"}`},
			},
			items: []string{`{"type":"message","text":"one"}`, `{"type":"message","text":"two"}`},
		},
		{
			name: "thoughts are separate from messages",
			events: []event{
				{thoughtDelta, `{"text": "hm"}`},
				{messageDelta, `{"text": "yes"}`},
				{thoughtDelta, `{"text": "hm"}`},
			},
			items: []string{
				`{"type":"thought","text":"hm"}`, `{"type":"message","text":"yes"}`, `{"type":"thought","text":"hm"}`,
			},
		},
		{
			name: "message continued after a tool call is a new item",
			events: []event{
				{messageDelta, `{"text": "before", "message_id": "m1"}`},
				{toolCall, `{"id": "t1", "title": "ls"}`},
				{messageDelta, `{"text": "after", "message_id": "m1"}`},
			},
			items: []string{
				`{"type":"message","text":"before"}`,
				`{"id":"t1","title":"ls","type":"tool_call"}`,
				`{"type":"message","text":"after"}`,
			},
		},
		{
			name: "approval resolution is merged into its request",
			events: []event{
				{toolCall, `{"id": "t1", "title": "rm -r build", "status": "pending"}`},
				{approvalRequested, `{"id": "1", "tool_call": {"id": "t1"}, "options": [{"id": "once", "kind": "allow_once", "name": "Once"}]}`},
				{approvalRequested, `{"id": "2", "tool_call": {"id": "t2"}, "options": []}`},
				{approvalResolved, `{"id": "2", "outcome": "cancelled"}`},
				{approvalResolved, `{"id": "1", "outcome": "selected", "option_id": "once"}`},
				{messageDelta, `{"text": "done"}`},
			},
			items: []string{
				`{"id":"t1","status":"pending","title":"rm -r build","type":"tool_call"}`,
				`{"id":"1","option_id":"once","options":[{"id":"once","kind":"allow_once","name":"Once"}],"outcome":"selected","tool_call":{"id":"t1"},"type":"approval"}`,
				`{"id":"2","options":[],"outcome":"cancelled","tool_call":{"id":"t2"},"type":"approval"}`,
				`{"type":"message","text":"done"}`,
			},
		},
		{
			name: "unresolved approval request",
			events: []event{
				{approvalRequested, `{"id": "1", "tool_call": {"id": "t1"}, "options": []}`},
			},
			items: []string{`{"id":"1","options":[],"tool_call":{"id":"t1"},"type":"approval"}`},
		},
		{
			name: "a surface keeps its messages, and the answers on it follow it",
			events: []event{
				{surfaceUpdate, `{"id": "mail", "message": {"version": "1.0", "createSurface": {"surfaceId": "mail"}}}`},
				{surfaceWaiting, `{"id": "mail", "request": "1"}`},
				{surfaceAnswered, `{"id": "mail", "request": "1", "text": "Shorter", "action": {"name": "shorter"}, "data": {"body": "Hi"}, "by": "u1"}`},
				{messageDelta, `{"text": "ok"}`},
				{surfaceUpdate, `{"id": "mail", "message": {"version": "1.0", "updateDataModel": {"surfaceId": "mail", "path": "/body", "value": "Hi."}}}`},
				{surfaceWaiting, `{"id": "mail", "request": "2"}`},
				{"surface.cancelled", `{"id": "mail", "request": "2"}`},
				{surfaceAnswered, `{"id": "chart", "request": "3", "text": "Fine"}`},
			},
			items: []string{
				`{"asked":true,"id":"mail","messages":[{"version":"1.0","createSurface":{"surfaceId":"mail"}},` +
					`{"updateDataModel":{"path":"/","surfaceId":"mail","value":{"body":"Hi"}},"version":"1.0"},` +
					`{"version":"1.0","updateDataModel":{"surfaceId":"mail","path":"/body","value":"Hi."}}],"type":"surface"}`,
				`{"action":{"name":"shorter"},"by":"u1","surface":"mail","text":"Shorter","type":"answer"}`,
				`{"type":"message","text":"ok"}`,
				`{"id":"chart","messages":[],"type":"surface"}`,
				`{"surface":"chart","text":"Fine","type":"answer"}`,
			},
		},
		{
			name: "tool update is merged into its call",
			events: []event{
				{toolCall, `{"id": "t1", "title": "ls", "status": "pending"}`},
				{toolCall, `{"id": "t2", "title": "pwd", "status": "pending"}`},
				{messageDelta, `{"text": "done"}`},
				{toolUpdate, `{"id": "t1", "status": "completed", "output": "a.txt"}`},
			},
			items: []string{
				`{"id":"t1","output":"a.txt","status":"completed","title":"ls","type":"tool_call"}`,
				`{"id":"t2","status":"pending","title":"pwd","type":"tool_call"}`,
				`{"type":"message","text":"done"}`,
			},
		},
		{
			name:   "tool update without a call starts one",
			events: []event{{toolUpdate, `{"id": "t1", "status": "failed"}`}},
			items:  []string{`{"id":"t1","status":"failed","type":"tool_call"}`},
		},
		{
			name: "plan keeps its first position and last entries",
			events: []event{
				{planUpdate, `{"entries": [{"content": "a", "status": "pending"}]}`},
				{messageDelta, `{"text": "working"}`},
				{planUpdate, `{"entries": [{"content": "a", "status": "completed"}]}`},
			},
			items: []string{
				`{"entries":[{"content":"a","status":"completed"}],"type":"plan"}`,
				`{"type":"message","text":"working"}`,
			},
		},
		{
			name: "unsupported MCP servers are an item",
			events: []event{
				{mcpUnsupported, `{"servers": [{"id": "m1", "name": "docs", "transport": "sse"}]}`},
				{messageDelta, `{"text": "hello"}`},
			},
			items: []string{
				`{"servers":[{"id":"m1","name":"docs","transport":"sse"}],"type":"mcp_unsupported"}`,
				`{"type":"message","text":"hello"}`,
			},
		},
		{
			name: "other events are ignored",
			events: []event{
				{TurnQueued, `{"position": 1}`},
				{TurnStarted, `{}`},
				{messageDelta, `{"text": ""}`},
				{messageDelta, `{"message_id": "m1"}`},
				{"an.event.of.a.newer.runner", `{"text": "hello"}`},
				{TurnCompleted, `{"stop_reason": "end_turn"}`},
			},
			items: []string{},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			turn := NewRecord()
			for _, event := range test.events {
				if _, err := turn.Add(event.kind, event.data); err != nil {
					t.Fatalf("add %s %s: %v", event.kind, event.data, err)
				}
			}
			encoded, err := turn.Items()
			if err != nil {
				t.Fatal(err)
			}
			items := []string{}
			for _, item := range encoded {
				items = append(items, string(item))
			}
			if !slices.Equal(items, test.items) {
				t.Errorf("items =\n%q\nwant\n%q", items, test.items)
			}
		})
	}
}

func TestRecordLeavesOutWhatItCannotRead(t *testing.T) {
	turn := NewRecord()
	if _, err := turn.Add(messageDelta, `{"text": "kept"}`); err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{`{"text": `, `{"text": 1}`, `[]`} {
		if said, err := turn.Add(messageDelta, data); err == nil || said != (Delta{}) {
			t.Errorf("add(%s) = %+v, %v, want an error", data, said, err)
		}
	}
	encoded, err := turn.Items()
	if err != nil {
		t.Fatal(err)
	}
	if len(encoded) != 1 || string(encoded[0]) != `{"type":"message","text":"kept"}` {
		t.Errorf("items = %q", encoded)
	}
}

// With each event, a record tells the text that the event adds to what the
// agent says or thinks, and whether the text begins an item of its own.
func TestRecordTellsWhatTheAgentSays(t *testing.T) {
	turn := NewRecord()
	for i, step := range []struct {
		kind, data string
		said       Delta
	}{
		{messageDelta, `{"text": "Hel", "message_id": "m1"}`, Delta{Text: "Hel", Begins: true}},
		{messageDelta, `{"text": "lo", "message_id": "m1"}`, Delta{Text: "lo"}},
		{toolCall, `{"id": "t1", "title": "ls"}`, Delta{}},
		{messageDelta, `{"text": "Two", "message_id": "m1"}`, Delta{Text: "Two", Begins: true}},
		{toolUpdate, `{"id": "t1", "status": "completed"}`, Delta{}},
		{messageDelta, `{"text": " files", "message_id": "m1"}`, Delta{Text: " files"}},
		{messageDelta, `{"text": "Next", "message_id": "m2"}`, Delta{Text: "Next", Begins: true}},
		{thoughtDelta, `{"text": "h"}`, Delta{Text: "h", Begins: true, Thought: true}},
		{thoughtDelta, `{"text": "m"}`, Delta{Text: "m", Thought: true}},
		{messageDelta, `{"text": "", "message_id": "m2"}`, Delta{}},
		{messageDelta, `{"text": "!", "message_id": "m2"}`, Delta{Text: "!", Begins: true}},
		{TurnCompleted, `{"stop_reason": "end_turn"}`, Delta{}},
	} {
		said, err := turn.Add(step.kind, step.data)
		if err != nil || said != step.said {
			t.Errorf("event %d, %s %s: said %+v, %v, want %+v", i, step.kind, step.data, said, err, step.said)
		}
	}
	// The texts that begin a message are the items' first.
	encoded, err := turn.Items()
	if err != nil {
		t.Fatal(err)
	}
	var messages []string
	for _, item := range encoded {
		var decoded struct{ Type, Text string }
		if err := json.Unmarshal(item, &decoded); err != nil {
			t.Fatal(err)
		}
		if decoded.Type == itemMessage {
			messages = append(messages, decoded.Text)
		}
	}
	if want := []string{"Hello", "Two files", "Next", "!"}; !slices.Equal(messages, want) {
		t.Errorf("messages = %q, want %q", messages, want)
	}
}

// A record has the place in the queue that the turn's events told last.
func TestRecordTellsThePlaceInTheQueue(t *testing.T) {
	record := NewRecord()
	if position := record.Position(); position != 0 {
		t.Errorf("a turn that no event placed is at %d, want 0", position)
	}
	for _, data := range []string{`{"position": 3}`, `{"position": 1}`} {
		if _, err := record.Add(TurnQueued, data); err != nil {
			t.Fatal(err)
		}
	}
	if position := record.Position(); position != 1 {
		t.Errorf("the turn is at %d, want 1 as its last event told", position)
	}
	// An event that cannot be read leaves the turn where it was.
	if _, err := record.Add(TurnQueued, `{"position": "next"}`); err == nil || record.Position() != 1 {
		t.Errorf("an event with a place that is no number: %v, and the turn is at %d", err, record.Position())
	}
	if items, err := record.Items(); err != nil || len(items) != 0 {
		t.Errorf("the turn's place made the items %s: %v", items, err)
	}
}
