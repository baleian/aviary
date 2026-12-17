package events

import (
	"bytes"
	"encoding/json"
	"reflect"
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
			name: "blocks that are not text are kept apart from the text",
			events: []event{
				{messageDelta, `{"text": "Here:", "message_id": "m1"}`},
				{messageDelta, `{"content": {"type": "image", "data": "AAAA", "mimeType": "image/png"}, "message_id": "m1"}`},
				{messageDelta, `{"content": {"type": "resource_link", "uri": "file:///a.csv", "name": "a.csv"}, "message_id": "m1"}`},
				{messageDelta, `{"text": "Done.", "message_id": "m1"}`},
				{thoughtDelta, `{"content": {"type": "image", "data": "BBBB", "mimeType": "image/png"}}`},
			},
			items: []string{
				`{"type":"message","text":"Here:"}`,
				`{"type":"message","content":[{"type":"image","data":"AAAA","mimeType":"image/png"},{"type":"resource_link","uri":"file:///a.csv","name":"a.csv"}]}`,
				`{"type":"message","text":"Done."}`,
				`{"type":"thought","content":[{"type":"image","data":"BBBB","mimeType":"image/png"}]}`,
			},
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
			name: "the message and the sender of the answer that stands go with its request",
			events: []event{
				{approvalRequested, `{"id": "1", "tool_call": {"id": "t1"}, "options": [{"id": "once", "kind": "allow_once", "name": "Once"}]}`},
				{ApprovalAnswered, `{"id": "1", "option_id": "once", "message": {"messageId": "a-1", "parts": [{"text": "once"}]}, "by": {"issuer": "https://idp.example.com", "subject": "ada", "name": "Ada"}}`},
				{ApprovalAnswered, `{"id": "1", "option_id": "never", "message": {"messageId": "a-2", "parts": [{"text": "never"}]}, "by": {"issuer": "https://idp.example.com", "subject": "bob"}}`},
				{approvalResolved, `{"id": "1", "outcome": "selected", "option_id": "once"}`},
			},
			items: []string{
				`{"answer":{"messageId":"a-1","parts":[{"text":"once"}]},"answered_by":{"issuer":"https://idp.example.com","subject":"ada","name":"Ada"},"id":"1","option_id":"once","options":[{"id":"once","kind":"allow_once","name":"Once"}],"outcome":"selected","tool_call":{"id":"t1"},"type":"approval"}`,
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
			name: "tool update is merged into its call",
			events: []event{
				{toolCall, `{"id": "t1", "title": "ls", "status": "pending"}`},
				{toolCall, `{"id": "t2", "title": "pwd", "status": "pending"}`},
				{messageDelta, `{"text": "done"}`},
				{toolUpdate, `{"id": "t1", "status": "completed", "output": "a.txt"}`},
				{toolUpdate, `{"id": "t1", "status": "completed"}`},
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
			name: "the messages of a surface are its item's, where it began",
			events: []event{
				{surfaceUpdate, `{"id": "plan", "message": {"version": "1.0", "createSurface": {"surfaceId": "plan"}}}`},
				{messageDelta, `{"text": "Here it is."}`},
				{surfaceUpdate, `{"id": "plan", "message": {"version": "1.0", "updateDataModel": {"surfaceId": "plan"}}}`},
				{surfaceUpdate, `{"id": "other", "message": {"version": "1.0", "deleteSurface": {"surfaceId": "other"}}}`},
			},
			items: []string{
				`{"id":"plan","messages":[{"version":"1.0","createSurface":{"surfaceId":"plan"}},{"version":"1.0","updateDataModel":{"surfaceId":"plan"}}],"type":"surface"}`,
				`{"type":"message","text":"Here it is."}`,
				`{"id":"other","messages":[{"version":"1.0","deleteSurface":{"surfaceId":"other"}}],"type":"surface"}`,
			},
		},
		{
			name: "an answer on a surface is an item, and the surface keeps the data that it left",
			events: []event{
				{surfaceUpdate, `{"id": "mail", "message": {"version": "1.0", "createSurface": {"surfaceId": "mail"}}}`},
				{surfaceWaiting, `{"id": "mail", "request": "1"}`},
				{SurfaceReplied, `{"request": "1", "reply": {"text": "Send"}, "message": {"messageId": "m1"}, "by": {"issuer": "i", "subject": "s"}}`},
				{surfaceAnswered, `{"id": "mail", "request": "1", "text": "Send", "action": {"name": "send"}, "data": {"body": "Hi"}}`},
				{messageDelta, `{"text": "Sent."}`},
			},
			items: []string{
				`{"asked":true,"id":"mail","messages":[{"version":"1.0","createSurface":{"surfaceId":"mail"}},{"updateDataModel":{"path":"/","surfaceId":"mail","value":{"body":"Hi"}},"version":"1.0"}],"type":"surface"}`,
				`{"action":{"name":"send"},"answer":{"messageId":"m1"},"answered_by":{"issuer":"i","subject":"s"},"request":"1","surface":"mail","text":"Send","type":"answer"}`,
				`{"type":"message","text":"Sent."}`,
			},
		},
		{
			name: "other events are ignored",
			events: []event{
				{ApprovalAnswered, `{"id": "1", "option_id": "once"}`},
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
			var saved []json.RawMessage
			for _, event := range test.events {
				if _, err := turn.Add(event.kind, event.data); err != nil {
					t.Fatalf("add %s %s: %v", event.kind, event.data, err)
				}
				saved = checkChanges(t, turn, saved)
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

// Compare the incremental writes with the full record at every event
// boundary, including events that only change a request.
func checkChanges(t *testing.T, record *Record, saved []json.RawMessage) []json.RawMessage {
	t.Helper()
	all, err := record.Items()
	if err != nil {
		t.Fatal(err)
	}
	want := []ItemChange{}
	for i, item := range all {
		if i >= len(saved) || !bytes.Equal(saved[i], item) {
			want = append(want, ItemChange{Seq: i + 1, Item: item})
		}
	}
	got, err := record.ChangedItems()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ChangedItems = %+v, want %+v", got, want)
	}
	record.MarkSaved()
	return all
}

func TestRecordPendingChanges(t *testing.T) {
	t.Parallel()
	r := NewRecord()
	add := func(kind, data string) {
		t.Helper()
		if _, err := r.Add(kind, data); err != nil {
			t.Fatal(err)
		}
	}
	pending := func() []ItemChange {
		t.Helper()
		changes, err := r.ChangedItems()
		if err != nil {
			t.Fatal(err)
		}
		return changes
	}

	add(toolCall, `{"id":"a","title":"ls"}`)
	add(messageDelta, `{"text":"unchanged"}`)
	add(toolCall, `{"id":"b","title":"pwd"}`)
	if got := pending(); len(got) != 3 {
		t.Fatalf("initial writes = %v", got)
	}
	r.MarkSaved()

	// Updates arrive out of order. A failed write leaves the same batch
	// available for retry, with one value per position.
	add(toolUpdate, `{"id":"b","status":"completed"}`)
	add(toolUpdate, `{"id":"a","status":"running"}`)
	add(messageDelta, `{"text":"Hel"}`)
	add(toolUpdate, `{"id":"a","status":"completed"}`)
	add(messageDelta, `{"text":"lo"}`)
	want := []ItemChange{
		{1, json.RawMessage(`{"id":"a","status":"completed","title":"ls","type":"tool_call"}`)},
		{3, json.RawMessage(`{"id":"b","status":"completed","title":"pwd","type":"tool_call"}`)},
		{4, json.RawMessage(`{"type":"message","text":"Hello"}`)},
	}
	for range 2 {
		if got := pending(); !reflect.DeepEqual(got, want) {
			t.Fatalf("pending writes = %+v, want %+v", got, want)
		}
	}
	r.MarkSaved()
	if got := pending(); len(got) != 0 {
		t.Fatalf("writes after commit = %v", got)
	}

	add(messageDelta, `{"text":"!"}`)
	if got := pending(); len(got) != 1 || got[0].Seq != 4 || string(got[0].Item) != `{"type":"message","text":"Hello!"}` {
		t.Fatalf("continued message = %v", got)
	}
}

func TestRecordLeavesOutWhatItCannotRead(t *testing.T) {
	turn := NewRecord()
	if _, err := turn.Add(messageDelta, `{"text": "kept"}`); err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{`{"text": `, `{"text": 1}`, `[]`} {
		if said, err := turn.Add(messageDelta, data); err == nil || !reflect.DeepEqual(said, Delta{}) {
			t.Errorf("add(%s) = %+v, %v, want an error", data, said, err)
		}
	}
	for _, data := range []string{`{"id": 1, "message": {}}`, `{"id": "s"}`} {
		if _, err := turn.Add(surfaceUpdate, data); err == nil {
			t.Errorf("add surface.update %s: want an error", data)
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
		{messageDelta, `{"content": {"type": "image"}, "message_id": "m2"}`, Delta{Block: json.RawMessage(`{"type": "image"}`), Begins: true}},
		{messageDelta, `{"content": {"type": "audio"}, "message_id": "m2"}`, Delta{Block: json.RawMessage(`{"type": "audio"}`)}},
		{TurnCompleted, `{"stop_reason": "end_turn"}`, Delta{}},
	} {
		said, err := turn.Add(step.kind, step.data)
		if err != nil || !reflect.DeepEqual(said, step.said) {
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
		var decoded struct {
			Type, Text string
			Content    []json.RawMessage
		}
		if err := json.Unmarshal(item, &decoded); err != nil {
			t.Fatal(err)
		}
		if decoded.Type == itemMessage && decoded.Content == nil {
			messages = append(messages, decoded.Text)
		}
	}
	if want := []string{"Hello", "Two files", "Next", "!"}; !slices.Equal(messages, want) {
		t.Errorf("messages = %q, want %q", messages, want)
	}
}

// A record has the approval requests of the turn's harness: what each asks,
// the first answer that a person gave, and whether it still waits.
func TestRecordTellsWhatTheHarnessAsks(t *testing.T) {
	record := NewRecord()
	if asked := record.Asked(); len(asked) != 0 {
		t.Errorf("a turn without requests asks %+v", asked)
	}
	first := `{"id": "1", "tool_call": {"id": "t1"}, "options": [{"id": "once", "kind": "allow_once"}]}`
	for _, event := range []struct{ kind, data string }{
		// An answer to a request that the events have not told is dropped.
		{ApprovalAnswered, `{"id": "1", "option_id": "early"}`},
		{approvalRequested, first},
		{approvalRequested, `{"id": "2", "tool_call": {"id": "t2"}, "options": []}`},
		{ApprovalAnswered, `{"id": "1", "option_id": "once"}`},
		{ApprovalAnswered, `{"id": "1", "option_id": "never"}`},
		{approvalResolved, `{"id": "2", "outcome": "cancelled"}`},
	} {
		if _, err := record.Add(event.kind, event.data); err != nil {
			t.Fatalf("add %s %s: %v", event.kind, event.data, err)
		}
	}
	asked := record.Asked()
	if len(asked) != 2 {
		t.Fatalf("asked = %+v, want the two requests", asked)
	}
	if got := asked[0]; got.ID != "1" || string(got.Request) != first || got.Answer != "once" || got.Resolved {
		t.Errorf("the first request = %+v, want it answered with the first answer, and not resolved", got)
	}
	if got := asked[1]; got.ID != "2" || got.Answer != "" || !got.Resolved {
		t.Errorf("the second request = %+v, want it resolved without an answer", got)
	}
	if _, err := record.Add(ApprovalAnswered, `{"id": 1}`); err == nil {
		t.Error("an answer that cannot be read was added")
	}
	// The answers are not items of the turn.
	if items, err := record.Items(); err != nil || len(items) != 2 {
		t.Errorf("items = %s, %v, want the two requests", items, err)
	}
}

// A call that waits on a surface is a request of the turn, numbered with the
// approval requests, which a person's reply answers.
func TestRecordTellsWhatWaitsOnASurface(t *testing.T) {
	turn := NewRecord()
	add := func(kind, data string) {
		t.Helper()
		if _, err := turn.Add(kind, data); err != nil {
			t.Fatalf("add %s %s: %v", kind, data, err)
		}
	}
	add(surfaceUpdate, `{"id": "mail", "message": {"version": "1.0", "createSurface": {"surfaceId": "mail"}}}`)
	// A call may wait only on a surface of its turn.
	if _, err := turn.Add(surfaceWaiting, `{"id": "other", "request": "1"}`); err == nil {
		t.Error("a wait on a surface that the turn did not draw is taken")
	}
	add(approvalRequested, `{"id": "1", "tool_call": {"id": "t1"}, "options": []}`)
	add(surfaceWaiting, `{"id": "mail", "request": "2"}`)
	asked := turn.Asked()
	if len(asked) != 2 || asked[1].ID != "2" || asked[1].Surface != "mail" || asked[1].Answered() || asked[1].Resolved {
		t.Fatalf("asked = %+v", asked)
	}
	// An answer to an approval request is not one on a surface, and the
	// first reply stands.
	add(ApprovalAnswered, `{"id": "2", "option_id": "once"}`)
	add(SurfaceReplied, `{"request": "2", "reply": {"text": "Send"}}`)
	add(SurfaceReplied, `{"request": "2", "reply": {"text": "Later"}}`)
	if asked := turn.Asked()[1]; asked.Answer != "" || string(asked.Reply) != `{"text": "Send"}` {
		t.Errorf("the wait after the answers = %+v", asked)
	}
	add(surfaceCancelled, `{"id": "mail", "request": "2"}`)
	if asked := turn.Asked()[1]; !asked.Resolved {
		t.Errorf("the wait after it was cancelled = %+v", asked)
	}
	for _, data := range []string{`{"id": "mail"}`, `{"id": "mail", "request": "9"}`, `{"id": "other", "request": "2"}`} {
		if _, err := turn.Add(surfaceAnswered, data); err == nil {
			t.Errorf("add surface.answered %s: want an error", data)
		}
	}
}
