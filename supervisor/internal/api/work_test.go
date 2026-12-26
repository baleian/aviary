package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/capacity"
	"aviary/supervisor/internal/events/memory"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

// The pieces of a message are one event, up to one of another message or
// another kind. What only repeats the state of a response is left out, but the
// page covers it.
func TestEventsShown(t *testing.T) {
	t.Parallel()
	events := []store.WorkEvent{
		{Seq: 4, Name: "parent.running", Data: json.RawMessage(`{}`)},
		{Seq: 5, Name: "thought.delta", Data: json.RawMessage(`{"text":"Look","message_id":"a"}`)},
		{Seq: 7, Name: "thought.delta", Data: json.RawMessage(`{"text":"ing","message_id":"a"}`)},
		{Seq: 8, Name: "message.delta", Data: json.RawMessage(`{"text":"<b>","message_id":"a"}`)},
		{Seq: 9, Name: "message.delta", Data: json.RawMessage(`{"text":"One","message_id":"b"}`)},
		{Seq: 10, Name: "message.delta", Data: json.RawMessage(`{"content":{"type":"image"},"message_id":"b"}`)},
		{Seq: 11, Name: "message.delta", Data: json.RawMessage(`{"text":"Two"}`)},
		{Seq: 12, Name: "message.delta", Data: json.RawMessage(`{"text":""}`)},
		{Seq: 13, Name: "tool.call", Data: json.RawMessage(`{"id":"1","input":"x","output":"ok"}`), Bodies: []v1.Body{{At: "/input", ID: "12", End: 9000}}},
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
		{13, `{"id":"1","input":"x","output":"ok"}`},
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
	if bodies := page.Events[5].Bodies; len(bodies) != 1 || bodies[0].ID != "12" {
		t.Errorf("bodies %v", bodies)
	}
	if empty, err := eventsShown(nil, false); err != nil || empty.Events == nil {
		t.Errorf("no events are %+v: %v", empty, err)
	}
}

// stalled is a client that does not read what it is sent until it goes on.
type stalled struct {
	*httptest.ResponseRecorder
	sent, goOn chan struct{}
	once       sync.Once
}

func (w *stalled) Write(p []byte) (int, error) {
	w.once.Do(func() { close(w.sent) })
	<-w.goOn
	return w.ResponseRecorder.Write(p)
}

// A client that reads a picture slowly takes a place among the downloads, and
// none of the room in which lists are read.
func TestWorkBodyStalled(t *testing.T) {
	t.Parallel()
	database := storetest.New(t)
	ctx, st, turn, _ := recordedTurnIn(t, database)
	stream, work := uuid.New(), uuid.New()
	storetest.Exec(t, database, `insert into session_work (session_id, stream_id, start_seq, charged_to, parent, cancellable, state, id)
		values ($1, $2, 1, $3, 's', false, 'running', $4)`, turn.SessionID, stream, turn.ID, work)
	picture := bytes.Repeat([]byte("robin"), 60<<10)
	encoded := base64.StdEncoding.EncodeToString(picture)
	storetest.Exec(t, database, `insert into session_bodies (session_id, owner, body, start_byte, data, digest)
		select $1, $2, '2', n, part, sha256(int8send(n) || convert_to('2', 'UTF8') || '\x00' || part)
		from generate_series(0::bigint, octet_length($3::bytea) - 1, 65536) n
		cross join lateral (select substring($3::bytea from n::integer + 1 for 65536)) f(part)`, turn.SessionID, stream, []byte(encoded))
	h := answerHandler(st, memory.New())
	h.admission = newAdmission(1 << 20)
	alice := store.Person{Issuer: "test", Subject: "alice"}
	req := httptest.NewRequestWithContext(fromPerson(ctx, alice), "GET", fmt.Sprintf("/?end=%d&decode=base64", len(encoded)), nil)
	for name, value := range map[string]string{"session": turn.SessionID.String(), "work": work.String(), "body": "2"} {
		req.SetPathValue(name, value)
	}
	w := &stalled{ResponseRecorder: httptest.NewRecorder(), sent: make(chan struct{}), goOn: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		handler(h.readWorkBody).ServeHTTP(w, req)
	}()
	<-w.sent
	all := func(limit *capacity.Limit[store.Person], cost int64) error {
		free, err := limit.Acquire(ctx, alice, cost, 0)
		if err == nil {
			free()
		}
		return err
	}
	if err := all(h.responses.pages, historyBytes); err != nil {
		t.Errorf("a stalled picture holds the room of lists: %v", err)
	}
	if err := all(h.downloads, 8); !errors.Is(err, capacity.ErrBusy) {
		t.Errorf("a stalled picture is not counted as a download: %v", err)
	}
	close(w.goOn)
	<-done
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), picture) {
		t.Errorf("sent %d bytes: %d", w.Body.Len(), w.Code)
	}
	if err := all(h.downloads, 8); err != nil {
		t.Errorf("a picture that was sent is still counted: %v", err)
	}
}
