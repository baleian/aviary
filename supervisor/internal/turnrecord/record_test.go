package turnrecord

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	v1 "aviary/api/v1"
)

func TestRecord(t *testing.T) {
	type event struct {
		kind string
		data any
	}
	apply := func(r *Record, seq int, e event) (Delta, error) {
		if answer, ok := e.data.(Answer); ok {
			return Delta{}, r.Accept(e.kind, answer)
		}
		return r.Add(uint64(seq), e.kind, e.data.(string))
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
			items: []string{`{"text":"Hello","type":"message"}`},
		},
		{
			name: "new message ID starts a new item",
			events: []event{
				{messageDelta, `{"text": "one", "message_id": "m1"}`},
				{messageDelta, `{"text": "two", "message_id": "m2"}`},
			},
			items: []string{`{"text":"one","type":"message"}`, `{"text":"two","type":"message"}`},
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
				`{"text":"Here:","type":"message"}`,
				`{"content":[{"type":"image","data":"AAAA","mimeType":"image/png"},{"type":"resource_link","uri":"file:///a.csv","name":"a.csv"}],"type":"message"}`,
				`{"text":"Done.","type":"message"}`,
				`{"content":[{"type":"image","data":"BBBB","mimeType":"image/png"}],"type":"thought"}`,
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
				`{"text":"hm","type":"thought"}`, `{"text":"yes","type":"message"}`, `{"text":"hm","type":"thought"}`,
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
				`{"text":"before","type":"message"}`,
				`{"id":"t1","title":"ls","type":"tool_call"}`,
				`{"text":"after","type":"message"}`,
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
				`{"text":"done","type":"message"}`,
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
				`{"text":"done","type":"message"}`,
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
				`{"text":"working","type":"message"}`,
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
				`{"text":"hello","type":"message"}`,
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
				`{"text":"Again.","type":"message"}`,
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
				`{"text":"Here it is.","type":"message"}`,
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
				`{"text":"Sent.","type":"message"}`,
			},
		},
		{
			name: "IDs survive JSON escaping",
			events: []event{
				{toolCall, `{"id":"t<1","title":"run"}`},
				{messageDelta, `{"text":"one","message_id":"<m>"}`},
				{toolUpdate, `{"id":"t\u003c1","status":"completed"}`},
				{messageDelta, `{"text":" two","message_id":"<m>"}`},
				{ApprovalRequested, `{"id":"\u0031","options":[]}`},
				{"1", Answer{OptionID: "once", Message: json.RawMessage(`{"messageId":"a"}`)}},
				{ApprovalResolved, `{"id":"1","outcome":"selected","option_id":"once"}`},
			},
			items: []string{
				`{"id":"t\u003c1","status":"completed","title":"run","type":"tool_call"}`,
				`{"text":"one two","type":"message"}`,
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
				`{"text":"one","type":"thought"}`,
				`{"text":"two","type":"thought"}`,
				`{"text":"three\u0000","type":"thought"}`,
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
			var database savedItems
			for n, event := range test.events {
				want, err := apply(turn, n+1, event)
				if err != nil {
					t.Fatalf("add %s %v: %v", event.kind, event.data, err)
				}
				for _, r := range []*Record{writer, resumed} {
					if got, err := apply(r, n+1, event); err != nil || !reflect.DeepEqual(got, want) {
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
				checkChanged(t, turn, database, changes)
				turn.MarkSaved()
				writer.Release()
				database.save(t, changes)
				resumed = database.resume(t, turn.Requests())
				if got := writer.Requests(); !reflect.DeepEqual(got, turn.Requests()) {
					t.Fatalf("requests of a writer = %+v, want %+v", got, turn.Requests())
				}
				shown, err := Restore(database.items(t), turn.Requests())
				if err != nil {
					t.Fatal(err)
				}
				checkRecord(t, turn, shown)
				checkRequests(t, turn, resumed)
			}
			items := []string{}
			for _, item := range itemsOf(t, turn) {
				items = append(items, string(item.Item))
			}
			if !slices.Equal(items, test.items) {
				t.Errorf("items =\n%q\nwant\n%q", items, test.items)
			}
		})
	}
}

// savedItems is what the store keeps of the items and of their bodies.
type savedItems struct {
	rows   []savedItem
	bodies map[string][]byte
}

type savedItem struct {
	header    []byte
	messageID string
	fields    map[string]Value
}

// bodies returns those that the item names. One that it no longer does is gone.
func (row savedItem) bodies() map[string]bool {
	named := map[string]bool{}
	for _, value := range row.fields {
		for _, b := range value.Bodies {
			named[b.ID] = true
		}
	}
	return named
}

func (s *savedItems) save(t *testing.T, changes []Change) {
	t.Helper()
	for _, c := range changes {
		if c.Seq == len(s.rows)+1 {
			s.rows = append(s.rows, savedItem{})
		}
		row := &s.rows[c.Seq-1]
		row.header, row.messageID = c.Header, c.MessageID
		before := row.bodies()
		if !c.Partial || row.fields == nil {
			row.fields = map[string]Value{}
		}
		maps.Copy(row.fields, c.Fields)
		for id := range before {
			if !row.bodies()[id] {
				delete(s.bodies, id)
			}
		}
		for _, piece := range c.Bodies {
			s.keep(t, piece)
		}
	}
}

func (s *savedItems) keep(t *testing.T, piece Body) {
	t.Helper()
	if s.bodies == nil {
		s.bodies = map[string][]byte{}
	}
	if piece.Start != int64(len(s.bodies[piece.ID])) {
		t.Fatalf("body %s goes on at %d after %d", piece.ID, piece.Start, len(s.bodies[piece.ID]))
	}
	s.bodies[piece.ID] = append(s.bodies[piece.ID], piece.Data...)
}

func (s savedItems) items(t *testing.T) []Item {
	t.Helper()
	items := make([]Item, len(s.rows))
	for i, row := range s.rows {
		var err error
		if items[i], err = Assemble(i+1, row.messageID, row.header, row.fields); err != nil {
			t.Fatal(err)
		}
	}
	return items
}

func (s savedItems) whole(t *testing.T, item Item) Item {
	t.Helper()
	whole, err := item.Whole(func(id string, end int64) ([]byte, error) {
		if int64(len(s.bodies[id])) < end {
			t.Fatalf("body %s has %d bytes, want %d", id, len(s.bodies[id]), end)
		}
		return s.bodies[id][:end], nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return whole
}

func (s savedItems) resume(t *testing.T, requests []Request) *Record {
	t.Helper()
	r := NewRestorer()
	for _, item := range s.items(t) {
		if item.IsSurface() {
			item = s.whole(t, item)
		}
		if err := r.Append(item); err != nil {
			t.Fatal(err)
		}
	}
	record, err := r.Finish(requests)
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func itemsOf(t *testing.T, r *Record) []Item {
	t.Helper()
	items, err := r.Items()
	if err != nil {
		t.Fatal(err)
	}
	return items
}

// checkChanged checks that the writes are of the items that differ from what
// is saved, and of no others.
func checkChanged(t *testing.T, record *Record, saved savedItems, changes []Change) {
	t.Helper()
	before := saved.items(t)
	var want, got []int
	for i, item := range itemsOf(t, record) {
		if i >= len(before) || !bytes.Equal(before[i].Item, item.Item) {
			want = append(want, i+1)
		}
	}
	for _, change := range changes {
		got = append(got, change.Seq)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("changes = %+v, want positions %v", changes, want)
	}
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
		t.Fatalf("restored items = %+v, %v, want %+v", got, err, want)
	}
}

func TestRecordPendingChanges(t *testing.T) {
	t.Parallel()
	r := New()
	add := func(kind, data string) {
		t.Helper()
		addEvent(t, r, kind, data)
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
	r.MarkSaved()
	before, _ := numbers.Load(r)
	r, err := Restore(itemsOf(t, r), nil)
	if err != nil {
		t.Fatal(err)
	}
	numbers.Store(r, before)

	// Updates arrive out of order. A failed write leaves the same batch
	// available for retry, with one value per position.
	add(toolUpdate, `{"id":"b","status":"completed"}`)
	add(toolUpdate, `{"id":"a","status":"running"}`)
	add(messageDelta, `{"text":"Hel"}`)
	add(toolUpdate, `{"id":"a","status":"completed","ended_at":"2026-12-01T09:00:06.3Z"}`)
	add(messageDelta, `{"text":"lo"}`)
	want := []Change{
		{Seq: 1, Header: json.RawMessage(`{"ended_at":"2026-12-01T09:00:06.3Z","id":"a","started_at":"2026-12-01T09:00:04.1Z","status":"completed","type":"tool_call"}`), Fields: map[string]Value{}, Partial: true},
		{Seq: 3, Header: json.RawMessage(`{"id":"b","status":"completed","type":"tool_call"}`), Fields: map[string]Value{}, Partial: true},
		{Seq: 4, Header: json.RawMessage(`{"type":"message"}`), Fields: map[string]Value{"text": {JSON: []byte(`"Hello"`), Bodies: []v1.Body{{At: "/text", ID: "6.said", End: 5}}}},
			Bodies: []Body{{ID: "6.said", Data: []byte("Hello")}}},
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
	if got := pending(); len(got) != 1 || got[0].Seq != 4 || !reflect.DeepEqual(got[0].Bodies, []Body{{ID: "6.said", Start: 5, Data: []byte("!")}}) {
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
		{"text without a body", []Item{row(1, `{"text":"x","type":"message"}`)}, nil},
		{"body without a place", []Item{{Seq: 1, Item: call.Item, Bodies: []v1.Body{{At: "/output", ID: "1", End: 1}}}}, nil},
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
	addEvent(t, turn, messageDelta, `{"text": "kept"}`)
	for _, data := range []string{`{"text": `, `{"text": 1}`, `{"text":"bad","message_id":1}`, `[]`} {
		if said, err := turn.Add(2, messageDelta, data); err == nil || !reflect.DeepEqual(said, Delta{}) {
			t.Errorf("add(%s) = %+v, %v, want an error", data, said, err)
		}
	}
	for _, data := range []string{`{"id": 1, "message": {}}`, `{"id": "s"}`} {
		if _, err := turn.Add(2, SurfaceUpdate, data); err == nil {
			t.Errorf("add surface.update %s: want an error", data)
		}
	}
	for _, data := range []string{
		`{"id":"t","output":"a","bodies":[{"at":"/content","body":"1","end":2}]}`,
		`{"id":"t","output":"a","bodies":[{"at":"output","body":"1","end":2}]}`,
		`{"id":"t","output":"a","bodies":[{"at":"/output","body":"../1","end":2}]}`,
		`{"id":"t","output":"a","bodies":[{"at":"/output","body":"1","end":0}]}`,
		`{"id":"t","output":{"a\u0000":"b"},"bodies":[{"at":"/output/a\u0000","body":"1","end":2}]}`,
		`{"id":"t","bodies":[{"at":"/id","body":"1","end":2}]}`,
		`{"id":"t","bodies":{}}`,
		`{"id":"t","output":"` + strings.Repeat("a", maxValue) + `"}`,
		`{"id":"t","text":"` + strings.Repeat("a", maxValue) + `"}`,
	} {
		if _, err := turn.Add(2, toolCall, data); !errors.Is(err, ErrConflict) {
			t.Errorf("add tool.call %.100s: %v", data, err)
		}
	}
	if _, err := turn.Add(2, messageDelta, `{"content":{"type":"image","data":"`+strings.Repeat("a", maxValue)+`"}}`); !errors.Is(err, ErrConflict) {
		t.Errorf("add a long block: %v", err)
	}
	if items := itemsOf(t, turn); len(items) != 1 || string(items[0].Item) != `{"text":"kept","type":"message"}` {
		t.Errorf("items = %+v", items)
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
		{toolCall, `{"id": "t1", "title": "ls"}`, Delta{ToolBoundary: true}},
		{messageDelta, `{"text": "Two", "message_id": "m1"}`, Delta{Text: "Two", Begins: true}},
		{toolUpdate, `{"id": "t1", "status": "completed"}`, Delta{ToolBoundary: true}},
		{messageDelta, `{"text": " files", "message_id": "m1"}`, Delta{Text: " files"}},
		{messageDelta, `{"text": "Next", "message_id": "m2"}`, Delta{Text: "Next", Begins: true}},
		{thoughtDelta, `{"text": "h"}`, Delta{Text: "h", Begins: true, Thought: true}},
		{thoughtDelta, `{"text": "m"}`, Delta{Text: "m", Thought: true}},
		{messageDelta, `{"text": "", "message_id": "m2"}`, Delta{}},
		{messageDelta, `{"text": "!", "message_id": "m2"}`, Delta{Text: "!", Begins: true}},
		{messageDelta, `{"content": {"type": "image"}, "message_id": "m2"}`, Delta{Block: json.RawMessage(`{"type":"image"}`), Begins: true}},
		{messageDelta, `{"content": {"type": "audio"}, "message_id": "m2"}`, Delta{Block: json.RawMessage(`{"type":"audio"}`)}},
		{"turn.completed", `{"stop_reason": "end_turn"}`, Delta{}},
	} {
		said, err := turn.Add(uint64(i+1), step.kind, step.data)
		if err != nil || !reflect.DeepEqual(said, step.said) {
			t.Errorf("event %d, %s %s: said %+v, %v, want %+v", i, step.kind, step.data, said, err, step.said)
		}
	}
	// The texts that begin a message are the items' first.
	var messages []string
	for _, item := range itemsOf(t, turn) {
		var decoded struct {
			Type, Text string
			Content    []json.RawMessage
		}
		if err := json.Unmarshal(item.Item, &decoded); err != nil {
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
// much its values had.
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
	short := strings.Repeat("a", 3000)
	picture := `[{"type":"image","data":""}]`
	first := `"bodies":[{"at":"/content/0/data","body":"7","end":4000000,"sha256":"aa"},{"at":"/output/0","body":"7","end":4000000,"sha256":"aa"}]`
	addEvent(t, r, toolCall, `{"id":"t","title":"draw","input":{"prompt":"`+short+`"}}`)
	addEvent(t, r, thoughtDelta, `{"content":{"type":"image","data":"A"}}`)
	addEvent(t, r, messageDelta, `{"text":"a"}`)
	addEvent(t, r, planUpdate, `{"entries":["`+short+`"]}`)
	addEvent(t, r, SurfaceUpdate, `{"id":"s","message":{"n":1}}`)
	addEvent(t, r, messageDelta, `{"text":"b"}`)
	save()
	addEvent(t, r, toolUpdate, `{"id":"t","status":"completed","content":`+picture+`,"output":[""],`+first+`}`)
	save()
	var held int
	for _, it := range r.items {
		if it != nil {
			for name, value := range it.fields {
				held += len(name) + len(value.JSON)
			}
		}
	}
	if held > 100 || r.items[1] != nil || r.items[2] != nil {
		t.Fatalf("a writer holds %d bytes of fields, and %+v", held, r.items)
	}

	// The same values again are no change, also one after another.
	for range 2 {
		addEvent(t, r, toolUpdate, `{"id":"t","title":"draw","output":[""],"content":`+picture+`,`+first+`}`)
		addEvent(t, r, toolUpdate, `{"id":"t","input":{"prompt":"`+short+`"}}`)
		addEvent(t, r, planUpdate, `{"entries":["`+short+`"]}`)
	}
	if changes := save(); len(changes) != 0 {
		t.Fatalf("wrote what did not change: %+v", changes)
	}

	// Others are, also where only the bytes of a picture differ.
	addEvent(t, r, toolUpdate, `{"id":"t","content":`+picture+`,"bodies":[{"at":"/content/0/data","body":"20","end":4000000,"sha256":"bb"}]}`)
	addEvent(t, r, planUpdate, `{"entries":[]}`)
	addEvent(t, r, SurfaceUpdate, `{"id":"s","message":{"n":2}}`)
	addEvent(t, r, messageDelta, `{"text":"c"}`)
	changes := save()
	if len(changes) != 4 || len(changes[0].Fields) != 1 || changes[0].Fields["content"].Bodies[0].ID != "20" || string(changes[1].Fields["entries"].JSON) != "[]" ||
		string(changes[2].Fields["messages"].JSON) != `[{"n":1},{"n":2}]` || changes[3].Seq != 6 || changes[3].Bodies[0].Start != 1 || string(changes[3].Bodies[0].Data) != "c" {
		t.Fatalf("changes = %+v", changes)
	}
	for _, content := range []string{picture, `[]`} {
		addEvent(t, r, toolUpdate, `{"id":"t","content":`+content+`}`)
		if changes := save(); len(changes) != 1 || changes[0].Fields["content"].Bodies != nil {
			t.Fatalf("content without a body = %+v", changes)
		}
	}
}

// A text has its beginning with the item once it is long, and only what is
// new is written.
func TestLongText(t *testing.T) {
	full, writer := New(), New()
	var database savedItems
	var said strings.Builder
	piece := "가🌙\x00\"\n" + strings.Repeat("a", 990)
	event, _ := json.Marshal(map[string]string{"message_id": "m", "text": piece})
	for i := range 20 {
		said.WriteString(piece)
		addEvent(t, full, messageDelta, string(event))
		addEvent(t, writer, messageDelta, string(event))
		changes, err := writer.ChangedItems()
		if err != nil || len(changes) != 1 || len(changes[0].Bodies) != 1 || changes[0].Bodies[0].Start != int64(i*len(piece)) || string(changes[0].Bodies[0].Data) != piece {
			t.Fatalf("checkpoint %d did not write just the new text: %+v, %v", i, changes, err)
		}
		full.MarkSaved()
		writer.Release()
		database.save(t, changes)
		item := database.items(t)[0]
		var shown struct{ Text string }
		if err := json.Unmarshal(item.Item, &shown); err != nil {
			t.Fatal(err)
		}
		excerpts, source := item.Excerpts("turn")
		if long := said.Len() > Inline; !strings.HasPrefix(said.String(), shown.Text) || (len(shown.Text) < said.Len()) != long || (len(excerpts) == 1) != long || long && len(shown.Text) > headBytes ||
			source == nil || source.End != int64(said.Len()) || Continues([]Item{item}) == long {
			t.Fatalf("after %d bytes the item has %d, excerpts %+v, source %+v", said.Len(), len(shown.Text), excerpts, source)
		}
		if whole := database.whole(t, item); string(whole.Item) != string(itemsOf(t, full)[0].Item) {
			t.Fatalf("checkpoint %d lost a part", i)
		}
		if i%2 == 1 {
			writer = database.resume(t, nil)
		}
	}
}

// The blocks of a message each have a place in its content, and so have their
// bodies. A message of many goes on in another item.
func TestMessageOfBlocks(t *testing.T) {
	turn, resumed := New(), New()
	var database savedItems
	for n := range 100 {
		data := `{"message_id":"m","content":{"type":"image","mimeType":"image/png","data":""},"bodies":[{"at":"/content/data","body":"` + strconv.Itoa(n) + `","end":` + strconv.Itoa(n+1) + `}]}`
		for _, r := range []*Record{turn, resumed} {
			if delta, err := r.Add(uint64(n), messageDelta, data); err != nil || !delta.Names {
				t.Fatal(delta, err)
			}
		}
		changes, err := resumed.ChangedItems()
		if err != nil || len(changes) != 1 {
			t.Fatal(changes, err)
		}
		database.save(t, changes)
		resumed = database.resume(t, nil)
	}
	turn.MarkSaved()
	items := itemsOf(t, turn)
	if got := database.items(t); !reflect.DeepEqual(got, items) {
		t.Fatalf("saved %+v, want %+v", got, items)
	}
	n := 0
	for _, item := range items {
		if len(item.Item) > Inline+200 {
			t.Fatalf("an item of %d bytes", len(item.Item))
		}
		for at, b := range item.Bodies {
			if b.At != "/content/"+strconv.Itoa(at)+"/data" || b.ID != strconv.Itoa(n) {
				t.Fatalf("body %d of item %d is %+v", at, item.Seq, b)
			}
			n++
		}
	}
	if n != 100 || len(items) < 2 {
		t.Fatalf("%d blocks in %d items", n, len(items))
	}
}

// What the Supervisor itself puts into an item has no runner to cut it.
func TestLongValuesOfTheSupervisor(t *testing.T) {
	long := strings.Repeat("가", maxValue/2)
	turn, writer := New(), New()
	var database savedItems
	step := func(do func(r *Record) error) []Change {
		t.Helper()
		if err := errors.Join(do(turn), do(writer)); err != nil {
			t.Fatal(err)
		}
		changes, err := writer.ChangedItems()
		if err != nil {
			t.Fatal(err)
		}
		database.save(t, changes)
		turn.MarkSaved()
		writer = database.resume(t, writer.Requests())
		return changes
	}
	add := func(seq uint64, kind, data string) func(r *Record) error {
		return func(r *Record) error { _, err := r.Add(seq, kind, data); return err }
	}
	step(add(1, SurfaceUpdate, `{"id":"s","message":{"text":"`+long+`"}}`))
	step(add(2, SurfaceUpdate, `{"id":"s","message":{"n":2}}`))
	step(add(3, SurfaceWaiting, `{"id":"s","request":"1"}`))
	action := `"action":{"name":"send","context":{"note":"` + long + `"}}`
	reply := json.RawMessage(`{"text":"` + long + `",` + action + `,"data":{"note":"` + long + `"}}`)
	answer := Answer{Reply: reply, Message: json.RawMessage(`{"messageId":"m","text":"` + long + `"}`), By: &Person{Issuer: "i", Subject: "s"}}
	step(func(r *Record) error { return r.Accept("1", answer) })
	step(add(4, SurfaceAnswered, `{"id":"s","request":"1","text":"`+long+`",`+action+`,"data":{"note":"`+long+`"}}`))
	step(add(5, ApprovalRequested, `{"id":"2","options":[{"id":"once"}]}`))
	step(func(r *Record) error {
		return r.Accept("2", Answer{OptionID: "once", Message: json.RawMessage(`{"messageId":"n","text":"` + long + `"}`)})
	})
	step(add(6, ApprovalResolved, `{"id":"2","outcome":"selected","option_id":"once"}`))
	items := database.items(t)
	bodies := map[string]string{}
	for i, item := range items {
		if len(item.Item) > 2*headBytes {
			t.Errorf("item %d has %d bytes", item.Seq, len(item.Item))
		}
		for _, b := range item.Bodies {
			bodies[b.At+" "+b.ID] = item.Kind()
		}
		want := itemsOf(t, turn)[i]
		if got := database.whole(t, item); !sameJSON(got.Item, database.whole(t, want).Item) {
			t.Errorf("item %d = %.200s", item.Seq, got.Item)
		}
	}
	if want := map[string]string{"/messages 4.messages": "surface", "/text 4.text": "answer", "/action 4.action": "answer", "/answer 3.answer": "answer", "/answer 5.answer": "approval"}; !maps.Equal(bodies, want) {
		t.Errorf("bodies = %v, want %v", bodies, want)
	}
}

// The runner's tests read the same examples.
func TestBodiesOfTheContract(t *testing.T) {
	raw, err := os.ReadFile("../../../test/turn-control/examples.json")
	if err != nil {
		t.Fatal(err)
	}
	var examples struct {
		Bodies struct {
			Events []struct {
				Name string
				Data json.RawMessage
			}
			Whole []json.RawMessage
		}
	}
	if err := json.Unmarshal(raw, &examples); err != nil {
		t.Fatal(err)
	}
	record, database := New(), savedItems{}
	want := examples.Bodies.Whole
	for n, event := range examples.Bodies.Events {
		if event.Name == BodyPiece {
			piece, err := PieceOf(event.Data)
			if err != nil {
				t.Fatal(err)
			}
			database.keep(t, piece)
			continue
		}
		if _, err := record.Add(uint64(n+1), event.Name, string(event.Data)); err != nil {
			t.Fatal(err)
		}
		changes, err := record.ChangedItems()
		if err != nil {
			t.Fatal(err)
		}
		database.save(t, changes)
		record.MarkSaved()
		var got, whole map[string]any
		items := database.items(t)
		if err := json.Unmarshal(database.whole(t, items[len(items)-1]).Item, &got); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(want[0], &whole); err != nil {
			t.Fatal(err)
		}
		// A tool also has what the event leaves out, and a plan does not.
		if len(items) == 2 && len(got) != len(whole)+1 {
			t.Errorf("the plan is %v, want %v", got, whole)
		}
		for name := range whole {
			if !reflect.DeepEqual(got[name], whole[name]) {
				t.Errorf("%s = %v, want %v", name, got[name], whole[name])
			}
		}
		want = want[1:]
	}
	if len(want) > 0 {
		t.Errorf("%d updates are missing", len(want))
	}
}

func TestPieceOf(t *testing.T) {
	if piece, err := PieceOf([]byte(`{"body":"12","start":3,"text":"가\u0000"}`)); err != nil || !reflect.DeepEqual(piece, Body{ID: "12", Start: 3, Data: []byte("가\x00")}) {
		t.Fatal(piece, err)
	}
	for _, data := range []string{`{}`, `{"body":"","text":"a"}`, `{"body":"1.said","text":"a"}`, `{"body":"1","start":-1,"text":"a"}`, `{"body":"1","text":""}`, `[]`} {
		if _, err := PieceOf([]byte(data)); !errors.Is(err, ErrConflict) {
			t.Errorf("took %s: %v", data, err)
		}
	}
}
