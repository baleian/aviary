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
			name: "IDs survive JSON escaping",
			events: []event{
				{toolCall, `{"id":"t<1","title":"run"}`},
				{messageDelta, `{"text":"one","message_id":"<m>"}`},
				{toolUpdate, `{"id":"t\u003c1","status":"completed"}`},
				{messageDelta, `{"text":" two","message_id":"\u003cm\u003e"}`},
				{approvalRequested, `{"id":"\u0031","options":[]}`},
				{ApprovalAnswered, `{"id":"1","option_id":"once","message":{"messageId":"a"}}`},
				{approvalResolved, `{"id":"1","outcome":"selected"}`},
			},
			items: []string{
				`{"id":"t\u003c1","status":"completed","title":"run","type":"tool_call"}`,
				`{"type":"message","text":"one two"}`,
				`{"answer":{"messageId":"a"},"id":"\u0031","options":[],"outcome":"selected","type":"approval"}`,
			},
		},
		{
			name: "missing, null and empty message IDs are distinct",
			events: []event{
				{thoughtDelta, `{"text":"one"}`},
				{thoughtDelta, `{"text":"two","message_id":null}`},
				{thoughtDelta, `{"text":"thr","message_id":""}`},
				{thoughtDelta, `{"text":"ee\u0000","message_id":""}`},
			},
			items: []string{
				`{"type":"thought","text":"one"}`,
				`{"type":"thought","text":"two"}`,
				`{"type":"thought","text":"three\u0000"}`,
			},
		},
		{
			name: "large numbers and explicit nulls survive tool updates",
			events: []event{
				{toolCall, `{"id":"t","input":{"n":9007199254740992,"x":null},"meta":null}`},
				{toolUpdate, `{"id":"t","input":{"x":null, "n":9007199254740992}}`},
				{toolUpdate, `{"id":"t","input":{"n":9007199254740993,"x":null}}`},
				{toolUpdate, `{"id":"t","output":null}`},
			},
			items: []string{
				`{"id":"t","input":{"n":9007199254740993,"x":null},"meta":null,"output":null,"type":"tool_call"}`,
			},
		},
		{
			name: "a surface is used again while an approval waits",
			events: []event{
				{surfaceUpdate, `{"id":"mail","message":{"version":"1.0"}}`},
				{approvalRequested, `{"id":"1","options":[]}`},
				{surfaceWaiting, `{"id":"mail","request":"2"}`},
				{SurfaceReplied, `{"request":"2","reply":{"text":"Send"},"message":{"messageId":"m"},"by":{"issuer":"i","subject":"s"}}`},
				{SurfaceReplied, `{"request":"2","reply":{"text":"Later"},"message":{"messageId":"other"}}`},
				{surfaceAnswered, `{"id":"mail","request":"2","text":"Send","data":{"n":1}}`},
				{surfaceAnswered, `{"id":"mail","request":"2","text":"Send","data":{"n":1}}`},
				{surfaceWaiting, `{"id":"mail","request":"3"}`},
				{surfaceCancelled, `{"id":"mail","request":"3"}`},
				{approvalResolved, `{"id":"1","outcome":"cancelled"}`},
				{ApprovalAnswered, `{"id":"1","option_id":"once","message":{"messageId":"late"}}`},
			},
			items: []string{
				`{"asked":true,"id":"mail","messages":[{"version":"1.0"},{"updateDataModel":{"path":"/","surfaceId":"mail","value":{"n":1}},"version":"1.0"}],"type":"surface"}`,
				`{"id":"1","options":[],"outcome":"cancelled","type":"approval"}`,
				`{"answer":{"messageId":"m"},"answered_by":{"issuer":"i","subject":"s"},"request":"2","surface":"mail","text":"Send","type":"answer"}`,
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
			turn, resumed := NewRecord(), NewRecord()
			var saved []ItemChange
			for _, event := range test.events {
				want, err := turn.Add(event.kind, event.data)
				if err != nil {
					t.Fatalf("add %s %s: %v", event.kind, event.data, err)
				}
				got, err := resumed.Add(event.kind, event.data)
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Fatalf("resume with %s %s = %+v, %v, want %+v", event.kind, event.data, got, err, want)
				}
				saved = checkChanges(t, turn, resumed, saved)
				resumed, err = RestoreRecord(saved, resumed.Asked())
				if err != nil {
					t.Fatal(err)
				}
				checkRecord(t, turn, resumed)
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
func checkChanges(t *testing.T, record, resumed *Record, saved []ItemChange) []ItemChange {
	t.Helper()
	all, err := record.Items()
	if err != nil {
		t.Fatal(err)
	}
	var want []int
	for i, item := range all {
		if i >= len(saved) || !bytes.Equal(saved[i].Item, item) {
			want = append(want, i+1)
		}
	}
	changes, err := record.ChangedItems()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := resumed.ChangedItems(); err != nil || !reflect.DeepEqual(got, changes) {
		t.Fatalf("resumed changes = %+v, %v, want %+v", got, err, changes)
	}
	if len(changes) != len(want) {
		t.Fatalf("changes = %+v, want positions %v", changes, want)
	}
	for i, change := range changes {
		if change.Seq != want[i] || !bytes.Equal(change.Item, all[want[i]-1]) {
			t.Fatalf("change = %+v, want item %d: %s", change, want[i], all[want[i]-1])
		}
		if change.Seq > len(saved) {
			saved = append(saved, change)
		} else {
			saved[change.Seq-1] = change
		}
	}
	record.MarkSaved()
	return saved
}

func checkRecord(t *testing.T, turn, resumed *Record) {
	t.Helper()
	if changes, err := resumed.ChangedItems(); err != nil || len(changes) != 0 {
		t.Fatalf("changes just after restore = %+v, %v", changes, err)
	}
	if got, want := resumed.Asked(), turn.Asked(); !reflect.DeepEqual(got, want) {
		t.Fatalf("restored requests = %+v, want %+v", got, want)
	}
	want, err := turn.Items()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := resumed.Items(); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("restored items = %s, %v, want %s", got, err, want)
	}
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
	saved := pending()
	if len(saved) != 3 {
		t.Fatalf("initial writes = %v", saved)
	}
	var err error
	r, err = RestoreRecord(saved, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Updates arrive out of order. A failed write leaves the same batch
	// available for retry, with one value per position.
	add(toolUpdate, `{"id":"b","status":"completed"}`)
	add(toolUpdate, `{"id":"a","status":"running"}`)
	add(messageDelta, `{"text":"Hel"}`)
	add(toolUpdate, `{"id":"a","status":"completed"}`)
	add(messageDelta, `{"text":"lo"}`)
	want := []ItemChange{
		{Seq: 1, Item: json.RawMessage(`{"id":"a","status":"completed","title":"ls","type":"tool_call"}`)},
		{Seq: 3, Item: json.RawMessage(`{"id":"b","status":"completed","title":"pwd","type":"tool_call"}`)},
		{Seq: 4, Item: json.RawMessage(`{"type":"message","text":"Hello"}`)},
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

func TestRestoreRecordRejectsInconsistentState(t *testing.T) {
	t.Parallel()
	row := func(seq int, data string) ItemChange {
		return ItemChange{Seq: seq, Item: json.RawMessage(data)}
	}
	call := row(1, `{"type":"tool_call","id":"t"}`)
	approval := row(1, `{"type":"approval","id":"1"}`)
	a := Asked{ID: "1", ItemSeq: 1, Request: json.RawMessage(`{"id":"1"}`)}
	for _, test := range []struct {
		name     string
		items    []ItemChange
		requests []Asked
	}{
		{"gap", []ItemChange{call, row(3, `{"type":"plan"}`)}, nil},
		{"duplicate position", []ItemChange{call, approval}, nil},
		{"unknown kind", []ItemChange{row(1, `{"type":"unknown"}`)}, nil},
		{"missing ID", []ItemChange{row(1, `{"type":"tool_call"}`)}, nil},
		{"duplicate tool", []ItemChange{call, row(2, `{"type":"tool_call","id":"\u0074"}`)}, nil},
		{"duplicate plan", []ItemChange{row(1, `{"type":"plan"}`), row(2, `{"type":"plan"}`)}, nil},
		{"missing text", []ItemChange{row(1, `{"type":"message","text":null}`)}, nil},
		{"ambiguous block", []ItemChange{row(1, `{"type":"thought","text":"x","content":[{}]}`)}, nil},
		{"empty surface", []ItemChange{row(1, `{"type":"surface","id":"s","messages":[]}`)}, nil},
		{"duplicate request", []ItemChange{approval}, []Asked{a, a}},
		{"missing approval", []ItemChange{call}, []Asked{a}},
		{"missing surface", []ItemChange{approval}, []Asked{{ID: "1", Surface: "s"}}},
		{"wrong request", []ItemChange{approval}, []Asked{{ID: "1", ItemSeq: 1, Request: json.RawMessage(`{"id":"2"}`)}}},
		{"wrong position", []ItemChange{approval}, []Asked{{ID: "1", ItemSeq: 2, Request: a.Request}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if record, err := RestoreRecord(test.items, test.requests); err == nil || record != nil {
				t.Fatalf("restored %+v, %v", record, err)
			}
		})
	}
}

func TestRecordLeavesOutWhatItCannotRead(t *testing.T) {
	turn := NewRecord()
	if _, err := turn.Add(messageDelta, `{"text": "kept"}`); err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{`{"text": `, `{"text": 1}`, `{"text":"bad","message_id":1}`, `[]`} {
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
	if _, err := turn.Add(surfaceWaiting, `{"id":"mail","request":"1"}`); err == nil {
		t.Error("a surface claimed an approval's request ID")
	}
	if _, err := turn.Add(approvalRequested, `{"id":"2"}`); err == nil {
		t.Error("an approval claimed a surface's request ID")
	}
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
