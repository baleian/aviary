package turnrecord

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestRecord(t *testing.T) {
	type event struct {
		kind string
		data any
	}
	apply := func(r *Record, e event) (Delta, error) {
		if answer, ok := e.data.(Answer); ok {
			return Delta{}, r.Accept(e.kind, answer)
		}
		return r.Add(e.kind, e.data.(string))
	}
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
				{ApprovalRequested, `{"id": "1", "tool_call": {"id": "t1"}, "options": [{"id": "once", "kind": "allow_once", "name": "Once"}]}`},
				{ApprovalRequested, `{"id": "2", "tool_call": {"id": "t2"}, "options": []}`},
				{ApprovalResolved, `{"id": "2", "outcome": "cancelled"}`},
				{ApprovalResolved, `{"id": "1", "outcome": "selected", "option_id": "once"}`},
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
				{ApprovalRequested, `{"id": "1", "tool_call": {"id": "t1"}, "options": [{"id": "once", "kind": "allow_once", "name": "Once"}]}`},
				{"1", Answer{OptionID: "once", Message: json.RawMessage(`{"messageId":"a-1","parts":[{"text":"once"}]}`), By: &Person{Issuer: "https://idp.example.com", Subject: "ada", Name: "Ada"}}},
				{ApprovalResolved, `{"id": "1", "outcome": "selected", "option_id": "once"}`},
			},
			items: []string{
				`{"answer":{"messageId":"a-1","parts":[{"text":"once"}]},"answered_by":{"issuer":"https://idp.example.com","subject":"ada","name":"Ada"},"id":"1","option_id":"once","options":[{"id":"once","kind":"allow_once","name":"Once"}],"outcome":"selected","tool_call":{"id":"t1"},"type":"approval"}`,
			},
		},
		{
			name: "unresolved approval request",
			events: []event{
				{ApprovalRequested, `{"id": "1", "tool_call": {"id": "t1"}, "options": []}`},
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
			name: "each start of a subagent is an item in its place",
			events: []event{
				{toolCall, `{"id": "t1", "title": "ls", "status": "in_progress"}`},
				{subagentStarted, `{"id": "worker"}`},
				{toolUpdate, `{"id": "t1", "status": "completed"}`},
				{messageDelta, `{"text": "Again."}`},
				{subagentStarted, `{"id": "worker"}`},
			},
			items: []string{
				`{"id":"t1","status":"completed","title":"ls","type":"tool_call"}`,
				`{"id":"worker","type":"subagent"}`,
				`{"type":"message","text":"Again."}`,
				`{"id":"worker","type":"subagent"}`,
			},
		},
		{
			name: "the messages of a surface are its item's, where it began",
			events: []event{
				{SurfaceUpdate, `{"id": "plan", "message": {"version": "1.0", "createSurface": {"surfaceId": "plan"}}}`},
				{messageDelta, `{"text": "Here it is."}`},
				{SurfaceUpdate, `{"id": "plan", "message": {"version": "1.0", "updateDataModel": {"surfaceId": "plan"}}}`},
				{SurfaceUpdate, `{"id": "other", "message": {"version": "1.0", "deleteSurface": {"surfaceId": "other"}}}`},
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
				{SurfaceUpdate, `{"id": "mail", "message": {"version": "1.0", "createSurface": {"surfaceId": "mail"}}}`},
				{SurfaceWaiting, `{"id": "mail", "request": "1"}`},
				{"1", Answer{Reply: json.RawMessage(`{"text":"Send","action":{"name":"send"},"data":{"body":"Hi"}}`), Message: json.RawMessage(`{"messageId":"m1"}`), By: &Person{Issuer: "i", Subject: "s"}}},
				{SurfaceAnswered, `{"id": "mail", "request": "1", "text": "Send", "action": {"name": "send"}, "data": {"body": "Hi"}}`},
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
				{ApprovalRequested, `{"id":"\u0031","options":[]}`},
				{"1", Answer{OptionID: "once", Message: json.RawMessage(`{"messageId":"a"}`)}},
				{ApprovalResolved, `{"id":"1","outcome":"selected","option_id":"once"}`},
			},
			items: []string{
				`{"id":"t\u003c1","status":"completed","title":"run","type":"tool_call"}`,
				`{"type":"message","text":"one two"}`,
				`{"answer":{"messageId":"a"},"id":"\u0031","option_id":"once","options":[],"outcome":"selected","type":"approval"}`,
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
				{toolUpdate, `{"id":"t","input":{"n": 9007199254740992, "x":null}}`},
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
				{SurfaceUpdate, `{"id":"mail","message":{"version":"1.0"}}`},
				{ApprovalRequested, `{"id":"1","options":[]}`},
				{SurfaceWaiting, `{"id":"mail","request":"2"}`},
				{"2", Answer{Reply: json.RawMessage(`{"text":"Send","data":{"n":1}}`), Message: json.RawMessage(`{"messageId":"m"}`), By: &Person{Issuer: "i", Subject: "s"}}},
				{SurfaceAnswered, `{"id":"mail","request":"2","text":"Send","data":{"n":1}}`},
				{SurfaceWaiting, `{"id":"mail","request":"3"}`},
				{SurfaceCancelled, `{"id":"mail","request":"3"}`},
				{ApprovalResolved, `{"id":"1","outcome":"cancelled"}`},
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
				{"turn.started", `{}`},
				{messageDelta, `{"text": ""}`},
				{messageDelta, `{"message_id": "m1"}`},
				{"an.event.of.a.newer.runner", `{"text": "hello"}`},
				{"turn.completed", `{"stop_reason": "end_turn"}`},
			},
			items: []string{},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			// One record keeps everything, one is a writer that goes on, and
			// one a writer that takes over after every event.
			turn, writer, resumed := New(), New(), New()
			var saved []Item
			var database savedItems
			for _, event := range test.events {
				want, err := apply(turn, event)
				if err != nil {
					t.Fatalf("add %s %v: %v", event.kind, event.data, err)
				}
				for _, r := range []*Record{writer, resumed} {
					if got, err := apply(r, event); err != nil || !reflect.DeepEqual(got, want) {
						t.Fatalf("go on with %s %v = %+v, %v, want %+v", event.kind, event.data, got, err, want)
					}
				}
				changes, err := turn.ChangedItems()
				if err != nil {
					t.Fatal(err)
				}
				for _, r := range []*Record{writer, resumed} {
					if got, err := r.ChangedItems(); err != nil || !reflect.DeepEqual(got, changes) {
						t.Fatalf("changes of a writer = %+v, %v, want %+v", got, err, changes)
					}
				}
				writer.Release()
				database.save(t, changes)
				resumed = database.resume(t, turn.Requests())
				if got := writer.Requests(); !reflect.DeepEqual(got, turn.Requests()) {
					t.Fatalf("requests of a writer = %+v, want %+v", got, turn.Requests())
				}

				saved = checkChanges(t, turn, saved)
				shown, err := Restore(saved, turn.Requests())
				if err != nil {
					t.Fatal(err)
				}
				checkRecord(t, turn, shown)
				checkRequests(t, turn, resumed)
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

// savedItems is what a writer reads of the items that were saved, as the
// store keeps them.
type savedItems []struct {
	head, messages []byte
	messageID      string
	stored         map[string]Stored
}

func (s *savedItems) save(t *testing.T, changes []Change) {
	t.Helper()
	for _, c := range changes {
		if c.Seq == len(*s)+1 {
			*s = append(*s, savedItems{{}}...)
		}
		it := &(*s)[c.Seq-1]
		it.head, it.messageID = c.Header, c.MessageID
		if !c.Partial && c.Offset == 0 || it.stored == nil {
			it.stored = map[string]Stored{}
		}
		if c.Fields["content"].Data != nil {
			delete(it.stored, blockData)
		}
		for name, f := range c.Fields {
			it.stored[name] = Stored{f.Format, c.Offset + int64(len(f.Data)), sha256.Sum256(f.Data)}
		}
		if messages, ok := c.Fields["messages"]; ok {
			it.messages = messages.Data
		}
	}
}

func (s savedItems) resume(t *testing.T, requests []Request) *Record {
	t.Helper()
	r := NewRestorer()
	for i, it := range s {
		if err := r.AppendStored(i+1, it.messageID, it.head, maps.Clone(it.stored), it.messages); err != nil {
			t.Fatal(err)
		}
	}
	record, err := r.Finish(requests)
	if err != nil {
		t.Fatal(err)
	}
	record.Release()
	return record
}

// Compare the incremental writes with the full record at every event
// boundary, including events that only change a request.
func checkChanges(t *testing.T, record *Record, saved []Item) []Item {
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
	if len(changes) != len(want) {
		t.Fatalf("changes = %+v, want positions %v", changes, want)
	}
	for i, change := range changes {
		if change.Seq != want[i] {
			t.Fatalf("changed position %d, want %d", change.Seq, want[i])
		}
		if _, err := change.Validate(); err != nil {
			t.Fatalf("change %d of %s: %v", change.Seq, change.Header, err)
		}
		if change.Seq <= len(saved) {
			old, err := saved[change.Seq-1].Change()
			if err != nil {
				t.Fatal(err)
			}
			if change.Offset > 0 {
				for key, f := range old.Fields {
					f.Data = append(f.Data, change.Fields[key].Data...)
					change.Fields[key] = f
				}
			} else if change.Partial {
				for key, f := range old.Fields {
					if _, ok := change.Fields[key]; !ok {
						change.Fields[key] = f
					}
				}
			}
		}
		encoded, err := Assemble(change.Seq, change.MessageID, change.Header, change.Fields)
		if err != nil || !bytes.Equal(encoded.Item, all[change.Seq-1]) {
			t.Fatalf("change %d: %s, %v, want %s", change.Seq, encoded.Item, err, all[change.Seq-1])
		}
		if change.Seq > len(saved) {
			saved = append(saved, encoded)
		} else {
			saved[change.Seq-1] = encoded
		}
	}
	record.MarkSaved()
	return saved
}

func checkRequests(t *testing.T, turn, resumed *Record) {
	t.Helper()
	if changes, err := resumed.ChangedItems(); err != nil || len(changes) != 0 {
		t.Fatalf("changes just after restore = %+v, %v", changes, err)
	}
	if got, want := resumed.Requests(), turn.Requests(); !reflect.DeepEqual(got, want) {
		t.Fatalf("restored requests = %+v, want %+v", got, want)
	}
}

func checkRecord(t *testing.T, turn, resumed *Record) {
	t.Helper()
	checkRequests(t, turn, resumed)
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
	r := New()
	add := func(kind, data string) {
		t.Helper()
		if _, err := r.Add(kind, data); err != nil {
			t.Fatal(err)
		}
	}
	pending := func() []Change {
		t.Helper()
		changes, err := r.ChangedItems()
		if err != nil {
			t.Fatal(err)
		}
		return changes
	}

	add(toolCall, `{"id":"a","title":"ls","started_at":"2026-12-01T09:00:04.1Z"}`)
	add(messageDelta, `{"text":"unchanged"}`)
	add(toolCall, `{"id":"b","title":"pwd"}`)
	saved := pending()
	if len(saved) != 3 {
		t.Fatalf("initial writes = %v", saved)
	}
	snapshot, err := r.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	r, err = Restore(snapshot, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Updates arrive out of order. A failed write leaves the same batch
	// available for retry, with one value per position.
	add(toolUpdate, `{"id":"b","status":"completed"}`)
	add(toolUpdate, `{"id":"a","status":"running"}`)
	add(messageDelta, `{"text":"Hel"}`)
	add(toolUpdate, `{"id":"a","status":"completed","ended_at":"2026-12-01T09:00:06.3Z"}`)
	add(messageDelta, `{"text":"lo"}`)
	want := []Change{
		{Seq: 1, Header: json.RawMessage(`{"ended_at":"2026-12-01T09:00:06.3Z","id":"a","started_at":"2026-12-01T09:00:04.1Z","status":"completed","type":"tool_call"}`), Fields: map[string]Field{}, Partial: true},
		{Seq: 3, Header: json.RawMessage(`{"id":"b","status":"completed","type":"tool_call"}`), Fields: map[string]Field{}, Partial: true},
		{Seq: 4, Header: json.RawMessage(`{"type":"message"}`), Fields: map[string]Field{"text": {UTF8, []byte("Hello")}}},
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
	if got := pending(); len(got) != 1 || got[0].Seq != 4 || got[0].Offset != 5 || string(got[0].Fields["text"].Data) != "!" {
		t.Fatalf("continued message = %v", got)
	}
}

func TestRestoreRecordRejectsInconsistentState(t *testing.T) {
	t.Parallel()
	row := func(seq int, data string) Item {
		return Item{Seq: seq, Item: json.RawMessage(data)}
	}
	call := row(1, `{"type":"tool_call","id":"t"}`)
	approval := row(1, `{"type":"approval","id":"1"}`)
	a := Request{ID: "1", ItemSeq: 1, Question: json.RawMessage(`{"id":"1"}`)}
	for _, test := range []struct {
		name     string
		items    []Item
		requests []Request
	}{
		{"gap", []Item{call, row(3, `{"type":"plan"}`)}, nil},
		{"duplicate position", []Item{call, approval}, nil},
		{"unknown kind", []Item{row(1, `{"type":"unknown"}`)}, nil},
		{"missing ID", []Item{row(1, `{"type":"tool_call"}`)}, nil},
		{"duplicate tool", []Item{call, row(2, `{"type":"tool_call","id":"\u0074"}`)}, nil},
		{"duplicate plan", []Item{row(1, `{"type":"plan"}`), row(2, `{"type":"plan"}`)}, nil},
		{"missing text", []Item{row(1, `{"type":"message","text":null}`)}, nil},
		{"ambiguous block", []Item{row(1, `{"type":"thought","text":"x","content":[{}]}`)}, nil},
		{"empty surface", []Item{row(1, `{"type":"surface","id":"s","messages":[]}`)}, nil},
		{"duplicate request", []Item{approval}, []Request{a, a}},
		{"missing approval", []Item{call}, []Request{a}},
		{"orphan approval", []Item{approval}, nil},
		{"orphan answer", []Item{row(1, `{"type":"answer","surface":"s","request":"1","text":"x"}`)}, nil},
		{"unaccepted display", []Item{row(1, `{"type":"approval","id":"1","answer":{"messageId":"m"}}`)}, []Request{a}},
		{"missing receipt", []Item{approval}, []Request{{ID: "1", ItemSeq: 1, Question: a.Question, Answer: Answer{OptionID: "once"}, AnswerMessageID: "m"}}},
		{"cancelled before resolution", []Item{approval}, []Request{{ID: "1", ItemSeq: 1, Question: a.Question, Cancelled: true}}},
		{"missing answer item", []Item{row(1, `{"type":"surface","id":"s","messages":[{}],"asked":true}`)}, []Request{{ID: "1", ItemSeq: 1, Surface: "s", Resolved: true}}},
		{"missing surface", []Item{approval}, []Request{{ID: "1", Surface: "s"}}},
		{"wrong request", []Item{approval}, []Request{{ID: "1", ItemSeq: 1, Question: json.RawMessage(`{"id":"2"}`)}}},
		{"wrong position", []Item{approval}, []Request{{ID: "1", ItemSeq: 2, Question: a.Question}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if record, err := Restore(test.items, test.requests); err == nil || record != nil {
				t.Fatalf("restored %+v, %v", record, err)
			}
		})
	}
}

func TestRecordLeavesOutWhatItCannotRead(t *testing.T) {
	turn := New()
	if _, err := turn.Add(messageDelta, `{"text": "kept"}`); err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{`{"text": `, `{"text": 1}`, `{"text":"bad","message_id":1}`, `[]`} {
		if said, err := turn.Add(messageDelta, data); err == nil || !reflect.DeepEqual(said, Delta{}) {
			t.Errorf("add(%s) = %+v, %v, want an error", data, said, err)
		}
	}
	for _, data := range []string{`{"id": 1, "message": {}}`, `{"id": "s"}`} {
		if _, err := turn.Add(SurfaceUpdate, data); err == nil {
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
	turn := New()
	for i, step := range []struct {
		kind, data string
		said       Delta
	}{
		{messageDelta, `{"text": "Hel", "message_id": "m1"}`, Delta{Text: "Hel", Begins: true}},
		{messageDelta, `{"text": "lo", "message_id": "m1"}`, Delta{Text: "lo"}},
		{toolCall, `{"id": "t1", "title": "ls"}`, Delta{ToolBoundary: true, ToolItem: 2, ToolID: "t1"}},
		{messageDelta, `{"text": "Two", "message_id": "m1"}`, Delta{Text: "Two", Begins: true}},
		{toolUpdate, `{"id": "t1", "status": "completed"}`, Delta{ToolBoundary: true, ToolItem: 2, ToolID: "t1"}},
		{messageDelta, `{"text": " files", "message_id": "m1"}`, Delta{Text: " files"}},
		{messageDelta, `{"text": "Next", "message_id": "m2"}`, Delta{Text: "Next", Begins: true}},
		{thoughtDelta, `{"text": "h"}`, Delta{Text: "h", Begins: true, Thought: true}},
		{thoughtDelta, `{"text": "m"}`, Delta{Text: "m", Thought: true}},
		{messageDelta, `{"text": "", "message_id": "m2"}`, Delta{}},
		{messageDelta, `{"text": "!", "message_id": "m2"}`, Delta{Text: "!", Begins: true}},
		{messageDelta, `{"content": {"type": "image"}, "message_id": "m2"}`, Delta{Block: json.RawMessage(`{"type": "image"}`), Begins: true}},
		{messageDelta, `{"content": {"type": "audio"}, "message_id": "m2"}`, Delta{Block: json.RawMessage(`{"type": "audio"}`)}},
		{"turn.completed", `{"stop_reason": "end_turn"}`, Delta{}},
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

// A writer keeps of a saved item what a later change of it needs, however
// large its values were.
func TestRelease(t *testing.T) {
	r := New()
	save := func() []Change {
		t.Helper()
		changes, err := r.ChangedItems()
		if err != nil {
			t.Fatal(err)
		}
		r.Release()
		if _, err := r.Items(); err == nil {
			t.Fatal("returned partial history")
		}
		return changes
	}
	long := strings.Repeat("a", 1<<20)
	picture := `[{"type":"image","data":"` + base64.StdEncoding.EncodeToString([]byte(long)) + `"}]`
	addEvent(t, r, toolCall, `{"id":"t","title":"draw","input":{"prompt":"`+long+`"}}`)
	addEvent(t, r, thoughtDelta, `{"content":{"type":"image","data":"A"}}`)
	addEvent(t, r, messageDelta, `{"text":"a"}`)
	addEvent(t, r, planUpdate, `{"entries":["`+long+`"]}`)
	addEvent(t, r, SurfaceUpdate, `{"id":"s","message":{"n":1}}`)
	addEvent(t, r, messageDelta, `{"text":"b"}`)
	save()
	addEvent(t, r, toolUpdate, `{"id":"t","status":"completed","content":`+picture+`,"output":"`+long+`"}`)
	save()
	var held int
	for _, it := range r.items {
		if it != nil {
			for name, value := range it.fields {
				held += len(name) + len(value)
			}
		}
	}
	if held > 100 || r.items[1] != nil || r.items[2] != nil {
		t.Fatalf("a writer holds %d bytes of fields, and %+v", held, r.items)
	}

	// The same values again are no change, also one after another.
	for range 2 {
		addEvent(t, r, toolUpdate, `{"id":"t","title":"draw","output":"`+long+`"}`)
		addEvent(t, r, toolUpdate, `{"id":"t","content":`+picture+`,"input":{"prompt": "`+long+`"}}`)
		addEvent(t, r, planUpdate, `{"entries":["`+long+`"]}`)
	}
	if changes := save(); len(changes) != 0 {
		t.Fatalf("wrote what did not change: %d items", len(changes))
	}

	// Others are, also where only the bytes of a picture differ.
	addEvent(t, r, toolUpdate, `{"id":"t","content":[{"type":"image","data":"`+base64.StdEncoding.EncodeToString([]byte("b"+long[1:]))+`"}]}`)
	addEvent(t, r, planUpdate, `{"entries":[]}`)
	addEvent(t, r, SurfaceUpdate, `{"id":"s","message":{"n":2}}`)
	addEvent(t, r, messageDelta, `{"text":"c"}`)
	changes := save()
	if len(changes) != 4 || len(changes[0].Fields) != 2 || changes[0].Fields[blockData].Data[0] != 'b' || string(changes[1].Fields["entries"].Data) != "[]" ||
		string(changes[2].Fields["messages"].Data) != `[{"n":1},{"n":2}]` || changes[3].Seq != 6 || changes[3].Offset != 1 || string(changes[3].Fields["text"].Data) != "c" {
		t.Fatalf("changes = %+v", changes)
	}
	for _, content := range []string{`[{"type":"image","data":1048576}]`, `[]`, `[{"type":"text","text":"done"}]`} {
		addEvent(t, r, toolUpdate, `{"id":"t","content":`+content+`}`)
		if changes := save(); len(changes) != 1 || len(changes[0].Fields) != 1 {
			t.Fatalf("content without a picture = %+v", changes)
		}
	}
}
