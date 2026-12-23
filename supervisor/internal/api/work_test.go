package api

import (
	"encoding/json"
	"strings"
	"testing"

	"aviary/supervisor/internal/store"
)

// The pieces of a message are one event, up to one of another message or
// another kind. What only repeats the state of a response is left out, but the
// page covers it.
func TestEventsShown(t *testing.T) {
	t.Parallel()
	large := strings.Repeat("x", toolFieldBytes)
	events := []store.WorkEvent{
		{Seq: 4, Name: "parent.running", Data: json.RawMessage(`{}`)},
		{Seq: 5, Name: "thought.delta", Data: json.RawMessage(`{"text":"Look","message_id":"a"}`)},
		{Seq: 7, Name: "thought.delta", Data: json.RawMessage(`{"text":"ing","message_id":"a"}`)},
		{Seq: 8, Name: "message.delta", Data: json.RawMessage(`{"text":"<b>","message_id":"a"}`)},
		{Seq: 9, Name: "message.delta", Data: json.RawMessage(`{"text":"One","message_id":"b"}`)},
		{Seq: 10, Name: "message.delta", Data: json.RawMessage(`{"content":{"type":"image"},"message_id":"b"}`)},
		{Seq: 11, Name: "message.delta", Data: json.RawMessage(`{"text":"Two"}`)},
		{Seq: 12, Name: "message.delta", Data: json.RawMessage(`{"text":""}`)},
		{Seq: 13, Name: "tool.call", Data: json.RawMessage(`{"id":"1","input":"` + large + `","output":"ok","unknown":"` + large + `"}`)},
		{Seq: 14, Name: "message.delta", Data: json.RawMessage(`{"text":"Three"}`)},
		{Seq: 15, Name: "parent.idle", Data: json.RawMessage(`{"stopReason":"end_turn"}`)},
	}
	page, err := eventsShown(events, true)
	if err != nil {
		t.Fatal(err)
	}
	if page.First != 4 || page.Last != 15 || !page.More {
		t.Errorf("the page covers %d to %d, more %v", page.First, page.Last, page.More)
	}
	want := []struct {
		seq  int64
		data string
	}{
		{5, `{"text":"Looking","message_id":"a"}`},
		{8, `{"text":"\u003cb\u003e","message_id":"a"}`},
		{9, `{"text":"One","message_id":"b"}`},
		{10, `{"content":{"type":"image"},"message_id":"b"}`},
		{11, `{"text":"Two"}`},
		{13, `{"id":"1","output":"ok","unknown":"` + large + `"}`},
		{14, `{"text":"Three"}`},
	}
	if len(page.Events) != len(want) {
		t.Fatalf("shows %d events, want %d", len(page.Events), len(want))
	}
	for i, w := range want {
		if got := page.Events[i]; got.Seq != w.seq || string(got.Data) != w.data {
			t.Errorf("event %d is %d %s, want %d %s", i, got.Seq, got.Data, w.seq, w.data)
		}
	}
	if omitted := page.Events[5].Omitted; len(omitted) != 1 || omitted["input"] != toolFieldBytes+2 {
		t.Errorf("omitted %v", omitted)
	}
	if empty, err := eventsShown(nil, false); err != nil || empty.Events == nil {
		t.Errorf("no events are %+v: %v", empty, err)
	}
}
