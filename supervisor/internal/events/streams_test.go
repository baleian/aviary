package events_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/events/memory"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

var ctx = context.Background()

// said returns the data of a message.delta event.
func said(text string) any {
	return map[string]string{"text": text}
}

// all returns the events of the turn that the log holds.
func all(t *testing.T, streams *events.Streams, turn uuid.UUID) []events.Event {
	t.Helper()
	var all []events.Event
	after := events.Start
	for {
		batch, err := streams.Read(ctx, turn, after, time.Millisecond)
		if err != nil {
			t.Fatal(err)
		}
		if len(batch) == 0 {
			return all
		}
		all = append(all, batch...)
		after = batch[len(batch)-1].ID
	}
}

// texts returns the type and the data of each event.
func texts(batch []events.Event) []string {
	texts := []string{}
	for _, event := range batch {
		texts = append(texts, event.Type+" "+event.Data)
	}
	return texts
}

// words returns "w<i> " for each i from from to to.
func words(from, to int) []string {
	var words []string
	for i := from; i <= to; i++ {
		words = append(words, fmt.Sprintf("w%d ", i))
	}
	return words
}

// itemsOf returns the turn's items, as its events amount to them.
func itemsOf(t *testing.T, streams *events.Streams, turn uuid.UUID) ([]json.RawMessage, error) {
	t.Helper()
	record, _, err := streams.Record(ctx, turn)
	if err != nil {
		return nil, err
	}
	return record.Items()
}

// A session's stream tells the turns that are queued in the session, after a
// position, and a reader after its last event waits for the next.
func TestSessionStream(t *testing.T) {
	t.Parallel()
	streams, session := events.New(memory.New(), time.Hour), uuid.New()
	ada := store.Person{Issuer: "https://idp.example.com", Subject: "ada"}
	first := events.SessionTold{Turn: uuid.New(), Sender: &ada, SenderName: "Ada"}
	if err := streams.TellSession(ctx, session, first); err != nil {
		t.Fatal(err)
	}
	read, err := streams.ReadSession(ctx, session, events.Start, 0)
	if err != nil || len(read) != 1 || read[0].Type != events.SessionTurn {
		t.Fatalf("ReadSession = %+v, %v, want the turn", read, err)
	}
	var told events.SessionTold
	if err := json.Unmarshal([]byte(read[0].Data), &told); err != nil || told.Turn != first.Turn || told.Sender == nil ||
		*told.Sender != ada || told.SenderName != "Ada" {
		t.Errorf("the event tells %+v, %v, want %+v", told, err, first)
	}
	second := uuid.New()
	go func() {
		time.Sleep(50 * time.Millisecond)
		if err := streams.TellSession(context.Background(), session, events.SessionTold{Turn: second}); err != nil {
			t.Error(err)
		}
	}()
	next, err := streams.ReadSession(ctx, session, read[0].ID, 5*time.Second)
	if err != nil || len(next) != 1 || !strings.Contains(next[0].Data, second.String()) {
		t.Errorf("ReadSession after the first = %+v, %v, want the second turn", next, err)
	}
}

// A rewound turn has only the TurnRewound event, and accepts its runner's
// messages from the first again.
func TestRewind(t *testing.T) {
	t.Parallel()
	streams, turn := events.New(memory.New(), time.Hour), uuid.New()
	for seq, text := range []string{"one", "two"} {
		if err := streams.Receive(ctx, turn, uint64(seq+1), "message.delta", said(text)); err != nil {
			t.Fatal(err)
		}
	}
	if err := streams.Rewind(ctx, turn); err != nil {
		t.Fatal(err)
	}
	if received, err := streams.Received(ctx, turn); err != nil || received != 0 {
		t.Errorf("Received = %d, %v; want 0", received, err)
	}
	if err := streams.Receive(ctx, turn, 1, "message.delta", said("one")); err != nil {
		t.Errorf("Receive of the first message after Rewind: %v", err)
	}
	expected := []string{`turn.rewound {}`, `message.delta {"text":"one"}`}
	if recorded := all(t, streams, turn); !slices.Equal(texts(recorded), expected) {
		t.Errorf("events = %q, want %q", texts(recorded), expected)
	}
	// Rewinding a turn that the log does not hold is not an error.
	if err := streams.Rewind(ctx, uuid.New()); err != nil {
		t.Errorf("Rewind of an unknown turn: %v", err)
	}
}

// Events are stored as JSON, in the order of their sequence numbers.
func TestReceive(t *testing.T) {
	t.Parallel()
	streams, turn := events.New(memory.New(), time.Hour), uuid.New()
	for seq, step := range []struct {
		eventType string
		data      any
	}{
		{"message.delta", said("one")},
		// A message without an event, such as the one that ends the turn.
		{"", nil},
		{"tool.call", map[string]any{"id": "t1", "title": "ls"}},
	} {
		if err := streams.Receive(ctx, turn, uint64(seq+1), step.eventType, step.data); err != nil {
			t.Fatalf("message %d: %v", seq+1, err)
		}
	}
	if err := streams.Receive(ctx, turn, 5, "message.delta", said("five")); !errors.Is(err, events.ErrGap) {
		t.Errorf("Receive after a gap = %v, want ErrGap", err)
	}
	if received, err := streams.Received(ctx, turn); err != nil || received != 3 {
		t.Errorf("Received = %d, %v; want 3", received, err)
	}
	if err := streams.Append(ctx, turn, events.TurnStarted, struct{}{}); err != nil {
		t.Fatal(err)
	}
	recorded := all(t, streams, turn)
	expected := []string{`message.delta {"text":"one"}`, `tool.call {"id":"t1","title":"ls"}`, `turn.started {}`}
	if !slices.Equal(texts(recorded), expected) {
		t.Errorf("events = %q, want %q", texts(recorded), expected)
	}
	// Data that cannot be encoded as JSON is refused.
	if err := streams.Receive(ctx, turn, 4, "message.delta", func() {}); err == nil {
		t.Error("Receive of data that cannot be encoded as JSON succeeded")
	}
}

func TestItems(t *testing.T) {
	t.Parallel()
	log := memory.New()
	streams, turn := events.New(log, time.Hour), uuid.New()
	// More events than one read returns, with a tool call in between.
	before, after := words(1, 1200), words(1201, 2500)
	seq := uint64(0)
	receive := func(eventType string, data any) {
		seq++
		if err := streams.Receive(ctx, turn, seq, eventType, data); err != nil {
			t.Fatal(err)
		}
	}
	for _, word := range before {
		receive("message.delta", said(word))
	}
	receive("tool.call", map[string]string{"id": "t1", "title": "ls"})
	// An event that cannot be decoded, which Items skips.
	if err := log.Append(ctx, turn, "message.delta", `{"text": `); err != nil {
		t.Fatal(err)
	}
	for _, word := range after {
		receive("message.delta", said(word))
	}

	items, err := itemsOf(t, streams, turn)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 {
		t.Fatalf("got %d items, want a message, a tool call and a message", len(items))
	}
	for i, expected := range []map[string]string{
		{"type": "message", "text": strings.Join(before, "")},
		{"type": "tool_call", "id": "t1", "title": "ls"},
		{"type": "message", "text": strings.Join(after, "")},
	} {
		var item map[string]string
		if err := json.Unmarshal(items[i], &item); err != nil {
			t.Fatal(err)
		}
		if len(item) != len(expected) || item["type"] != expected["type"] || item["text"] != expected["text"] ||
			item["id"] != expected["id"] || item["title"] != expected["title"] {
			t.Errorf("unexpected item %d: %.200s", i+1, items[i])
		}
	}

	if items, err := itemsOf(t, streams, uuid.New()); err != nil || len(items) != 0 {
		t.Errorf("Items of a turn without events = %s, %v", items, err)
	}

	// The record of the events so far comes with the position after which the
	// later events follow.
	record, position, err := streams.Record(ctx, turn)
	if err != nil {
		t.Fatal(err)
	}
	receive("message.delta", said("next"))
	if later, err := streams.Read(ctx, turn, position, 0); err != nil || len(later) != 1 || later[0].Data != `{"text":"next"}` {
		t.Errorf("events after the record's position = %+v, %v", later, err)
	}
	if recorded, err := record.Items(); err != nil || len(recorded) != 3 {
		t.Errorf("the record has %d items, %v; want the three of the events before", len(recorded), err)
	}
}

// The events of a turn that was rewound while they were read follow again
// from the first, so its record has only what follows the rewinding.
func TestRecordOfARewoundTurn(t *testing.T) {
	t.Parallel()
	log := memory.New()
	streams, turn := events.New(log, time.Hour), uuid.New()
	for _, event := range [][2]string{
		{"message.delta", `{"text": "lost"}`}, {"tool.call", `{"id": "t1"}`},
		{events.TurnRewound, `{}`}, {"message.delta", `{"text": "again"}`},
	} {
		if err := log.Append(ctx, turn, event[0], event[1]); err != nil {
			t.Fatal(err)
		}
	}
	items, err := itemsOf(t, streams, turn)
	if err != nil || len(items) != 1 || string(items[0]) != `{"type":"message","text":"again"}` {
		t.Errorf("items = %s, %v; want the message that follows the rewinding", items, err)
	}
}

// expiring is a log that records the durations passed to Expire.
type expiring struct {
	events.Log
	mu   sync.Mutex
	kept map[uuid.UUID]time.Duration
}

func (e *expiring) Expire(ctx context.Context, turnID uuid.UUID, after time.Duration) error {
	e.mu.Lock()
	e.kept[turnID] = after
	e.mu.Unlock()
	return e.Log.Expire(ctx, turnID, after)
}

func TestAppendLast(t *testing.T) {
	t.Parallel()
	log := &expiring{Log: memory.New(), kept: map[uuid.UUID]time.Duration{}}
	streams := events.New(log, time.Hour)

	reason := "end_turn"
	ran := store.Turn{ID: uuid.New(), State: store.TurnCompleted, StopReason: &reason}
	if err := streams.Receive(ctx, ran.ID, 1, "message.delta", said("hello")); err != nil {
		t.Fatal(err)
	}
	if err := streams.AppendLast(ctx, ran, ""); err != nil {
		t.Fatal(err)
	}
	expected := []string{`message.delta {"text":"hello"}`, `turn.completed {"stop_reason":"end_turn"}`}
	if recorded := texts(all(t, streams, ran.ID)); !slices.Equal(recorded, expected) {
		t.Errorf("events = %q, want %q", recorded, expected)
	}
	// A turn that never ran has only its last event.
	waited := store.Turn{ID: uuid.New(), State: store.TurnExpired}
	if err := streams.AppendLast(ctx, waited, ""); err != nil {
		t.Fatal(err)
	}
	if recorded := texts(all(t, streams, waited.ID)); !slices.Equal(recorded, []string{`turn.expired {}`}) {
		t.Errorf("events of a turn that never ran = %q", recorded)
	}
	// A cancelled turn tells who cancelled it.
	stopped := store.Turn{ID: uuid.New(), State: store.TurnCancelled, CancelledBy: store.Person{Issuer: "https://idp.example.com", Subject: "ada"}}
	if err := streams.AppendLast(ctx, stopped, "Ada"); err != nil {
		t.Fatal(err)
	}
	expected = []string{`turn.cancelled {"by":{"issuer":"https://idp.example.com","subject":"ada","name":"Ada"}}`}
	if recorded := texts(all(t, streams, stopped.ID)); !slices.Equal(recorded, expected) {
		t.Errorf("events of a cancelled turn = %q, want %q", recorded, expected)
	}
	// The turn's data is kept until the store has the turn's record, and
	// then for a grace period for its readers.
	if _, expiring := log.kept[ran.ID]; expiring {
		t.Error("the data of a turn whose record the store does not have expires")
	}
	for _, turn := range []uuid.UUID{ran.ID, waited.ID} {
		if err := streams.Retire(ctx, turn); err != nil {
			t.Fatal(err)
		}
		if kept := log.kept[turn]; kept <= 0 || kept > time.Hour {
			t.Errorf("Expire after %s, want a positive duration of at most an hour", kept)
		}
	}
}

// Cancels and answers are announced to the other Supervisors on separate
// channels.
func TestAnnounce(t *testing.T) {
	t.Parallel()
	log := memory.New()
	asked, connected := events.New(log, time.Hour), events.New(log, time.Hour)
	watching, stop := context.WithCancel(ctx)
	defer stop()
	cancelled, answered := make(chan uuid.UUID, 10), make(chan uuid.UUID, 10)
	go connected.WatchCancels(watching, func(turn uuid.UUID) { cancelled <- turn })
	go connected.WatchAnswers(watching, func(turn uuid.UUID) { answered <- turn })

	// Announcements made before the watcher subscribes are lost, so the ID
	// is announced until it is heard.
	heard := func(announce func(context.Context, uuid.UUID) error, on, other chan uuid.UUID) {
		t.Helper()
		id := uuid.New()
		deadline := time.After(10 * time.Second)
		for {
			if err := announce(ctx, id); err != nil {
				t.Fatal(err)
			}
			select {
			case got := <-on:
				if got != id {
					t.Errorf("unexpected announced ID %s", got)
				}
				select {
				case got := <-other:
					t.Fatalf("%s announced on the wrong channel", got)
				default:
				}
				return
			case <-time.After(20 * time.Millisecond):
			case <-deadline:
				t.Fatal("announcement not received")
			}
		}
	}
	heard(asked.AnnounceCancel, cancelled, answered)
	heard(func(ctx context.Context, turn uuid.UUID) error { return asked.Answer(ctx, turn, "1", "once", nil, nil) }, answered, cancelled)
}

// An answer to an approval request is kept in the turn's events, where the
// Supervisor that follows the turn finds it.
func TestAnswer(t *testing.T) {
	t.Parallel()
	streams, turn := events.New(memory.New(), time.Hour), uuid.New()
	request := map[string]any{"id": "1", "options": []any{}}
	if err := streams.Receive(ctx, turn, 1, turnrecord.ApprovalRequested, request); err != nil {
		t.Fatal(err)
	}
	for _, option := range []string{"once", "never"} {
		if err := streams.Answer(ctx, turn, "1", option, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	record, _, err := streams.Record(ctx, turn)
	if err != nil {
		t.Fatal(err)
	}
	if asked := record.Requests(); len(asked) != 1 || asked[0].OptionID != "once" || asked[0].Resolved {
		t.Errorf("asked = %+v, want the request with its first answer", asked)
	}
}
