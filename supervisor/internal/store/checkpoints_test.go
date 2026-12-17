package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

func (s supervisor) checkpoint(id uuid.UUID) (store.TurnCheckpoint, []store.TurnItem) {
	s.t.Helper()
	record, err := s.ReadTurnCheckpoint(ctx, id)
	if err != nil {
		s.t.Fatal(err)
	}
	return record.Checkpoint, record.Items
}

func (s supervisor) claim(id, writer uuid.UUID) store.TurnCheckpoint {
	s.t.Helper()
	from, _ := s.checkpoint(id)
	claimed, err := s.ClaimTurnWriter(ctx, from, writer)
	if err != nil {
		s.t.Fatal(err)
	}
	return claimed
}

func TestTurnCheckpoint(t *testing.T) {
	t.Parallel()
	st := open(t)
	turn := st.running(st.session())
	writer := uuid.New()
	first := st.claim(turn.ID, writer)
	record := events.NewRecord()
	add := func(kind, data string) {
		t.Helper()
		if _, err := record.Add(kind, data); err != nil {
			t.Fatal(err)
		}
	}
	add("tool.call", `{"id":"a\u0000b","input":{"n":9007199254740993}}`)
	add("tool.call", `{"id":"ab","title":"unchanged"}`)
	add("message.delta", `{"message_id":"m","text":"Hel"}`)
	changes, err := record.ChangedItems()
	if err != nil {
		t.Fatal(err)
	}
	// The last event only updated the session's resource usage.
	saved, err := st.SaveTurnCheckpoint(ctx, writer, first, 4, 3, changes)
	if err != nil {
		t.Fatal(err)
	}
	other := st.another()
	from, items := other.checkpoint(turn.ID)
	if from != saved || from.RecordedSeq != 4 || from.LastOutputSeq != 3 || !reflect.DeepEqual(items, changes) {
		t.Fatalf("checkpoint = %+v, items = %+v, want %+v, %+v", from, items, saved, changes)
	}
	record, err = events.RestoreRecord(items, nil)
	if err != nil {
		t.Fatal(err)
	}
	add("tool.update", `{"id":"a\u0000b","status":"completed"}`)
	add("message.delta", `{"message_id":"m","text":"lo"}`)
	add("thought.delta", `{"text":"done"}`)
	changes, err = record.ChangedItems()
	if err != nil || len(changes) != 3 || changes[0].Seq != 1 || changes[1].Seq != 3 || changes[2].Seq != 4 {
		t.Fatalf("changes = %+v, %v", changes, err)
	}
	// Fail the save if it rewrites an unchanged item.
	storetest.Exec(t, st.database, `alter table turn_items add constraint untouched check (seq <> 2) not valid`)
	next, err := other.SaveTurnCheckpoint(ctx, writer, from, 7, 7, changes)
	if err != nil {
		t.Fatal(err)
	}
	last, err := other.SaveTurnCheckpoint(ctx, writer, next, 8, 7, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, items := st.checkpoint(turn.ID)
	if got != last || got.RecordedSeq != 8 || got.LastOutputSeq != 7 || len(items) != 4 || items[2].MessageID != `"m"` {
		t.Fatalf("checkpoint = %+v, items = %+v", got, items)
	}
	want, err := record.Items()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := st.TurnItems(ctx, turn.ID); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("items = %s, %v, want %s", got, err, want)
	}
}

func TestTurnCheckpointRollbackAndRetry(t *testing.T) {
	t.Parallel()
	st := open(t)
	id := st.running(st.session()).ID
	writer := uuid.New()
	from := st.claim(id, writer)
	changes := []store.TurnItem{
		{Seq: 1, Item: json.RawMessage(`{"type":"message","text":"hello"}`)},
		{Seq: 2, Item: json.RawMessage(`{"type":"plan","entries":[]}`)},
	}
	storetest.Exec(t, st.database, `alter table turn_items add constraint fail_second check (seq <> 2)`)
	if _, err := st.SaveTurnCheckpoint(ctx, writer, from, 2, 2, changes); err == nil || errors.Is(err, store.ErrChanged) {
		t.Fatalf("save with rejected item: %v", err)
	}
	other := st.another()
	if got, items := other.checkpoint(id); got != from || len(items) != 0 {
		t.Fatalf("partial checkpoint = %+v, %+v", got, items)
	}
	storetest.Exec(t, st.database, `alter table turn_items drop constraint fail_second`)
	// If the reply is lost, even the same writer cannot use the old version.
	if _, err := st.SaveTurnCheckpoint(ctx, writer, from, 2, 2, changes); err != nil {
		t.Fatal(err)
	}
	if _, err := other.SaveTurnCheckpoint(ctx, writer, from, 2, 2, changes); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("repeated save: %v", err)
	}
	got, items := other.checkpoint(id)
	if got.RecordedSeq != 2 || !reflect.DeepEqual(items, changes) {
		t.Fatalf("recovered checkpoint = %+v, %+v", got, items)
	}
}

func TestTurnCheckpointWriterHandoff(t *testing.T) {
	t.Parallel()
	st := open(t)
	session, turn := st.begin("opencode")
	id, first := turn.ID, uuid.New()
	queued, _ := st.checkpoint(id)
	if _, err := st.ClaimTurnWriter(ctx, queued, first); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("claim queued turn: %v", err)
	}
	st.dispatch()
	if _, err := st.FollowTurn(ctx, id); err != nil {
		t.Fatal(err)
	}
	from := st.claim(id, first)
	other := st.another()
	seen, _ := other.checkpoint(id)
	// A save between the read and the claim invalidates the claim.
	saved, err := st.SaveTurnCheckpoint(ctx, first, from, 1, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.ClaimTurnWriter(ctx, seen, uuid.New()); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("claim from old snapshot: %v", err)
	}
	peers := st.supervisors(4)
	results := make([]error, len(peers))
	atOnce(len(peers), func(i int) {
		_, results[i] = peers[i].ClaimTurnWriter(ctx, saved, uuid.New())
	})
	won := 0
	for _, err := range results {
		if err == nil {
			won++
		} else if !errors.Is(err, store.ErrChanged) {
			t.Fatal(err)
		}
	}
	if won != 1 {
		t.Fatalf("%d claims succeeded, want 1", won)
	}
	current, _ := other.checkpoint(id)
	edit := func(text string) []store.TurnItem {
		return []store.TurnItem{{Seq: 1, Item: json.RawMessage(fmt.Sprintf(`{"type":"message","text":%q}`, text))}}
	}
	// Ownership changed, but the runner position is still the same.
	if _, err := st.SaveTurnCheckpoint(ctx, first, saved, 2, 2, edit("late")); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("late writer: %v", err)
	}
	if _, err := st.SaveTurnCheckpoint(ctx, first, current, 2, 2, edit("late")); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("old writer with new snapshot: %v", err)
	}
	if _, items := st.checkpoint(id); len(items) != 0 {
		t.Fatalf("a late writer added %+v", items)
	}
	last, err := other.SaveTurnCheckpoint(ctx, current.WriterID, current, 2, 2, edit("kept"))
	if err != nil {
		t.Fatal(err)
	}
	st.end(id, store.Outcome{StopReason: "end_turn"})
	if _, err := other.SaveTurnCheckpoint(ctx, last.WriterID, last, 3, 3, edit("late")); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("save after end: %v", err)
	}
	if _, err := st.EndSession(ctx, session, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteSession(ctx, session); err != nil {
		t.Fatal(err)
	}
	if _, err := other.SaveTurnCheckpoint(ctx, last.WriterID, last, 3, 3, edit("late")); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("save after deletion: %v", err)
	}
	if _, err := st.ReadTurnCheckpoint(ctx, id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("read after deletion: %v", err)
	}
}

func TestTurnCheckpointPositions(t *testing.T) {
	t.Parallel()
	st := open(t)
	id, writer := st.running(st.session()).ID, uuid.New()
	from := st.claim(id, writer)
	saved, err := st.SaveTurnCheckpoint(ctx, writer, from, 4, 2, nil)
	if err != nil {
		t.Fatal(err)
	}
	item := store.TurnItem{Seq: 1, Item: json.RawMessage(`{"type":"plan"}`)}
	gap := item
	gap.Seq = 2
	for _, test := range []struct {
		through, output uint64
		changes         []store.TurnItem
	}{
		{3, 2, nil}, {4, 2, nil}, {5, 1, nil}, {5, 3, nil}, {5, 6, nil},
		{math.MaxUint64, 2, nil}, {5, 5, []store.TurnItem{gap}}, {5, 5, []store.TurnItem{item, item}},
	} {
		if _, err := st.SaveTurnCheckpoint(ctx, writer, saved, test.through, test.output, test.changes); err == nil {
			t.Fatalf("accepted %+v", test)
		}
	}
	if got, items := st.checkpoint(id); got != saved || len(items) != 0 {
		t.Fatalf("invalid save changed the record: %+v, %+v", got, items)
	}
}

// A reader must not combine the position of one save with the text of the next.
func TestTurnCheckpointSnapshot(t *testing.T) {
	t.Parallel()
	st := open(t)
	id, writer := st.running(st.session()).ID, uuid.New()
	from := st.claim(id, writer)
	reader := st.another()
	item := func(seq uint64) store.TurnItem {
		return store.TurnItem{Seq: 1, Item: json.RawMessage(fmt.Sprintf(`{"type":"message","text":"%d"}`, seq))}
	}
	atOnce(2, func(i int) {
		if i == 0 {
			for seq := uint64(1); seq <= 40; seq++ {
				saved, err := st.SaveTurnCheckpoint(ctx, writer, from, seq, seq, []store.TurnItem{item(seq)})
				if err != nil {
					t.Error(err)
					return
				}
				from = saved
			}
			return
		}
		for range 40 {
			record, err := reader.ReadTurnCheckpoint(ctx, id)
			if err != nil {
				t.Error(err)
				return
			}
			got, items := record.Checkpoint, record.Items
			if got.RecordedSeq == 0 && len(items) == 0 {
				continue
			}
			if len(items) != 1 || !reflect.DeepEqual(items[0], item(got.RecordedSeq)) {
				t.Errorf("mixed snapshot: %+v, %+v", got, items)
				return
			}
		}
	})
}

func TestTurnCheckpointNotices(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.session()
	id, writer := st.running(session).ID, uuid.New()
	watching, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	listening := make(chan struct{}, 1)
	changes := make(chan store.Change, 10)
	go st.another().WatchChanges(watching, func(c store.Change) { changes <- c }, func() { listening <- struct{}{} })
	select {
	case <-listening:
	case <-watching.Done():
		t.Fatal(watching.Err())
	}
	from := st.claim(id, writer)
	if _, err := st.SaveTurnCheckpoint(ctx, writer, from, 1, 1, nil); err != nil {
		t.Fatal(err)
	}
	expect := func(id uuid.UUID) {
		t.Helper()
		select {
		case change := <-changes:
			if change.ID != id {
				t.Fatalf("change = %+v, want ID %s", change, id)
			}
		case <-watching.Done():
			t.Fatal(watching.Err())
		}
	}
	// The next notification bounds the silent writes without a sleep.
	expect(st.provider().ID)
	if _, err := st.BeginWaiting(ctx, id, 2, "1"); err != nil {
		t.Fatal(err)
	}
	expect(session)
	if _, _, err := st.CancelTurn(ctx, id, store.Person{}, ""); err != nil {
		t.Fatal(err)
	}
	expect(session)
	st.end(id, store.Outcome{})
	expect(session)
}
