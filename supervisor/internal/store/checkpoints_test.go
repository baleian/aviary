package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
	"aviary/supervisor/internal/turnrecord"
)

func changesOf(items ...turnrecord.Item) []turnrecord.Change {
	var changes []turnrecord.Change
	for _, item := range items {
		change, err := item.Change()
		if err != nil {
			panic(err)
		}
		changes = append(changes, change)
	}
	return changes
}

func textChange(offset int64, id, text string) turnrecord.Change {
	return turnrecord.Change{Seq: 1, Header: json.RawMessage(`{"type":"message"}`), Offset: offset, MessageID: id,
		Fields: map[string]turnrecord.Field{"text": {Format: turnrecord.UTF8, Data: []byte(text)}}}
}

func progress(through, output uint64, items []turnrecord.Change) store.TurnProgress {
	return store.TurnProgress{Through: through, LastOutput: output, Items: items}
}

func (s supervisor) checkpoint(id uuid.UUID) (store.TurnCheckpoint, []turnrecord.Item) {
	s.t.Helper()
	record, err := storetest.ReadRecord(ctx, s.Store, id)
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

func (s supervisor) finishRecord(id, writer uuid.UUID, outcome store.Outcome, items ...json.RawMessage) store.Turn {
	s.t.Helper()
	cp := s.record(id).Checkpoint
	var final *store.TurnProgress
	if len(items) > 0 {
		final = &store.TurnProgress{Through: uint64(len(items) + 1), LastOutput: uint64(len(items))}
		for i, item := range items {
			final.Items = append(final.Items, changesOf(turnrecord.Item{Seq: i + 1, Item: item})...)
		}
	}
	ended, err := s.FinishTurnRecord(ctx, writer, cp, final, outcome)
	if err != nil {
		s.t.Fatal(err)
	}
	return ended
}

func TestTurnCheckpoint(t *testing.T) {
	t.Parallel()
	st := open(t)
	turn := st.running(st.session())
	writer := uuid.New()
	first := st.claim(turn.ID, writer)
	record := turnrecord.New()
	add := func(kind, data string) {
		t.Helper()
		if _, err := record.Add(kind, data); err != nil {
			t.Fatal(err)
		}
	}
	add("tool.call", `{"id":"a\u0000b","input":{"n":9007199254740993}}`)
	add("tool.call", `{"id":"ab","title":"unchanged"}`)
	add("message.delta", `{"message_id":"m","text":"`+strings.Repeat("x", 1024)+`Hel"}`)
	changes, err := record.ChangedItems()
	if err != nil {
		t.Fatal(err)
	}
	// The last event only updated the session's resource usage.
	saved, err := st.SaveTurnCheckpoint(ctx, writer, first, progress(4, 3, changes))
	if err != nil {
		t.Fatal(err)
	}
	if got := st.turn(turn.ID).StatusChangedAt; !got.Equal(turn.StatusChangedAt) {
		t.Fatalf("checkpoint changed task status time to %v", got)
	}
	other := st.another()
	from, items := other.checkpoint(turn.ID)
	if from != saved || from.RecordedSeq != 4 || from.LastOutputSeq != 3 || !reflect.DeepEqual(changesOf(items...), changes) {
		t.Fatalf("checkpoint = %+v, items = %+v, want %+v, %+v", from, items, saved, changes)
	}
	record, err = turnrecord.Restore(items, nil)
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
	// The large prefix and the second tool must not be rewritten.
	storetest.Exec(t, st.database, `alter table turn_segments add constraint untouched check (seq <> 2 and (seq <> 3 or start_byte > 0) and (seq <> 1 or field <> 'input')) not valid`)
	next, err := other.SaveTurnCheckpoint(ctx, writer, from, progress(7, 7, changes))
	if err != nil {
		t.Fatal(err)
	}
	last, err := other.SaveTurnCheckpoint(ctx, writer, next, progress(8, 7, nil))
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
	changes := []turnrecord.Item{
		{Seq: 1, Item: json.RawMessage(`{"type":"message","text":"hello"}`)},
		{Seq: 2, Item: json.RawMessage(`{"entries":[],"type":"plan"}`)},
	}
	storetest.Exec(t, st.database, `alter table turn_items add constraint fail_second check (seq <> 2)`)
	if _, err := st.SaveTurnCheckpoint(ctx, writer, from, progress(2, 2, changesOf(changes...))); err == nil || errors.Is(err, store.ErrChanged) {
		t.Fatalf("save with rejected item: %v", err)
	}
	other := st.another()
	if got, items := other.checkpoint(id); got != from || len(items) != 0 {
		t.Fatalf("partial checkpoint = %+v, %+v", got, items)
	}
	storetest.Exec(t, st.database, `alter table turn_items drop constraint fail_second`)
	// If the reply is lost, even the same writer cannot use the old version.
	if _, err := st.SaveTurnCheckpoint(ctx, writer, from, progress(2, 2, changesOf(changes...))); err != nil {
		t.Fatal(err)
	}
	if _, err := other.SaveTurnCheckpoint(ctx, writer, from, progress(2, 2, changesOf(changes...))); !errors.Is(err, store.ErrChanged) {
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
	from, err := st.GrantTurn(ctx, first, st.claim(id, first), st.grant(id), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	other := st.another()
	seen, _ := other.checkpoint(id)
	// A save between the read and the claim invalidates the claim.
	saved, err := st.SaveTurnCheckpoint(ctx, first, from, progress(1, 0, nil))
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
	edit := func(text string) []turnrecord.Change {
		return []turnrecord.Change{textChange(0, "", text)}
	}
	// Ownership changed, but the runner position is still the same.
	if _, err := st.SaveTurnCheckpoint(ctx, first, saved, progress(2, 2, edit("late"))); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("late writer: %v", err)
	}
	if _, err := st.SaveTurnCheckpoint(ctx, first, current, progress(2, 2, edit("late"))); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("old writer with new snapshot: %v", err)
	}
	if _, items := st.checkpoint(id); len(items) != 0 {
		t.Fatalf("a late writer added %+v", items)
	}
	last, err := other.SaveTurnCheckpoint(ctx, current.WriterID, current, progress(2, 2, edit("kept")))
	if err != nil {
		t.Fatal(err)
	}
	st.finishRecord(id, last.WriterID, store.Outcome{StopReason: "end_turn"})
	if _, err := other.SaveTurnCheckpoint(ctx, last.WriterID, last, progress(3, 3, nil)); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("save after end: %v", err)
	}
	if _, err := st.EndSession(ctx, session, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteSession(ctx, session); err != nil {
		t.Fatal(err)
	}
	if _, err := other.SaveTurnCheckpoint(ctx, last.WriterID, last, progress(3, 3, nil)); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("save after deletion: %v", err)
	}
	if _, err := storetest.ReadRecord(ctx, st.Store, id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("read after deletion: %v", err)
	}
}

func TestTurnCheckpointPositions(t *testing.T) {
	t.Parallel()
	st := open(t)
	id, writer := st.running(st.session()).ID, uuid.New()
	from := st.claim(id, writer)
	saved, err := st.SaveTurnCheckpoint(ctx, writer, from, progress(4, 2, nil))
	if err != nil {
		t.Fatal(err)
	}
	item := turnrecord.Item{Seq: 1, Item: json.RawMessage(`{"type":"plan"}`)}
	gap := item
	gap.Seq = 2
	for _, test := range []struct {
		through, output uint64
		changes         []turnrecord.Item
	}{
		{3, 2, nil}, {4, 2, nil}, {5, 1, nil}, {5, 3, nil}, {5, 6, nil},
		{math.MaxUint64, 2, nil}, {5, 5, []turnrecord.Item{gap}}, {5, 5, []turnrecord.Item{item, item}},
	} {
		if _, err := st.SaveTurnCheckpoint(ctx, writer, saved, progress(test.through, test.output, changesOf(test.changes...))); err == nil {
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
	piece := strings.Repeat("x", 32)
	item := func(seq uint64) turnrecord.Item {
		return turnrecord.Item{Seq: 1, Item: json.RawMessage(`{"type":"message","text":"` + strings.Repeat(piece, int(seq)) + `"}`)}
	}
	atOnce(2, func(i int) {
		if i == 0 {
			for seq := uint64(1); seq <= 40; seq++ {
				change := textChange(int64(seq-1)*int64(len(piece)), "", piece)
				saved, err := st.SaveTurnCheckpoint(ctx, writer, from, progress(seq, seq, []turnrecord.Change{change}))
				if err != nil {
					t.Error(err)
					return
				}
				from = saved
			}
			return
		}
		for range 40 {
			record, err := storetest.ReadRecord(ctx, reader.Store, id)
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
	if _, err := st.FollowTurn(ctx, id); err != nil {
		t.Fatal(err)
	}
	from := st.claim(id, writer)
	if _, err := st.SaveTurnCheckpoint(ctx, writer, from, progress(1, 1, nil)); err != nil {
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
	st.request(id, writer, "approval.requested", `{"id":"1"}`)
	expect(session)
	if _, _, err := st.CancelTurn(ctx, id, store.Person{}, ""); err != nil {
		t.Fatal(err)
	}
	expect(session)
	st.finishRecord(id, writer, store.Outcome{})
	expect(session)
}

func TestHandoffDuringPreparation(t *testing.T) {
	t.Parallel()
	st := open(t)
	session, turn := st.begin("opencode")
	st.dispatch()
	id := turn.ID
	if _, err := st.FinishTurnRecord(ctx, uuid.Nil, st.record(id).Checkpoint, nil, store.Outcome{}); !errors.Is(err, store.ErrChanged) {
		t.Fatal(err)
	}
	claimed := st.claim(id, st.writer)
	if _, _, err := st.StartTurnRecord(ctx, st.writer, claimed, progress(1, 1, nil), nil); !errors.Is(err, store.ErrChanged) {
		t.Fatal(err)
	}
	if _, err := st.SaveTurnCheckpoint(ctx, st.writer, claimed, progress(1, 0, nil)); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("checkpoint before authorization: %v", err)
	}
	other := st.another()
	current := other.claim(id, other.writer)
	if _, err := st.GrantTurn(ctx, st.writer, claimed, st.grant(id), time.Minute); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("late start: %v", err)
	}
	if _, err := st.RunningTurn(ctx, session); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("sandbox may act before authorization: %v", err)
	}
	if _, err := other.GrantTurn(ctx, other.writer, current, st.grant(id), time.Minute); err != nil {
		t.Fatal(err)
	}
	if running, err := st.RunningTurn(ctx, session); err != nil || running.ID != id || running.StartedAt != nil {
		t.Fatalf("authorized turn = %+v, %v", running, err)
	}
	if _, _, err := st.CancelTurn(ctx, id, store.Person{}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := other.RunningTurn(ctx, session); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("sandbox may act after cancellation: %v", err)
	}
}

func TestGrantRequiresTheSameActorAndDeadline(t *testing.T) {
	t.Parallel()
	st := open(t)
	st.begin("opencode")
	id := st.dispatch().TurnID
	claimed := st.claim(id, st.writer)
	g := st.grant(id)
	wrong := g
	wrong.SandboxUID = uuid.NewString()
	if _, err := st.GrantTurn(ctx, st.writer, claimed, wrong, time.Minute); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("Grant to a replacement: %v", err)
	}
	storetest.Age(t, st.database, 2*time.Minute, id)
	if _, err := st.GrantTurn(ctx, st.writer, claimed, g, time.Minute); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("Grant past deadline: %v", err)
	}
	if turn := st.turn(id); turn.State != store.TurnDispatching || turn.ExecutionID != uuid.Nil {
		t.Fatalf("unexpected grant: %+v", turn)
	}
}

func TestRunnerStartHandoff(t *testing.T) {
	t.Parallel()
	st := open(t)
	_, queued := st.begin("opencode")
	storetest.Age(t, st.database, time.Second, queued.ID)
	queued = st.turn(queued.ID)
	id, first, second := st.dispatch().TurnID, uuid.New(), uuid.New()
	dispatched := st.turn(id)
	if !dispatched.StatusChangedAt.After(queued.StatusChangedAt) || !dispatched.StatusChangedAt.Equal(dispatched.DispatchedAt.Truncate(time.Millisecond)) {
		t.Fatalf("queued at %v, dispatched at %v", queued.StatusChangedAt, dispatched.StatusChangedAt)
	}
	claimed := st.claim(id, first)
	g := st.grant(id)
	requested, err := st.GrantTurn(ctx, first, claimed, g, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	other := st.another()
	if _, err := other.ClaimTurnWriter(ctx, claimed, second); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("claim from before Start: %v", err)
	}
	followed, err := other.FollowTurn(ctx, id)
	if err != nil || followed.State != store.TurnRunning || followed.ExecutionID != g.ExecutionID || followed.SandboxUID != g.SandboxUID || followed.Checkpoint != requested || followed.StartedAt != nil {
		t.Fatalf("followed after Start = %+v, %v", followed, err)
	}
	next, err := other.ClaimTurnWriter(ctx, followed.Checkpoint, second)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := st.CanActivate(ctx, claimed, g, time.Minute); err != nil || ok {
		t.Fatalf("late activation: %t %v", ok, err)
	}
	if _, err := other.GrantTurn(ctx, second, next, st.grant(id), time.Minute); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("duplicate Start: %v", err)
	}
	if _, _, err := st.StartTurnRecord(ctx, first, requested, progress(1, 1, nil), nil); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("late readiness: %v", err)
	}
	if _, err := st.FinishTurnRecord(ctx, first, requested, nil, store.Outcome{StopReason: "end_turn"}); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("late end: %v", err)
	}
	if _, _, err := other.StartTurnRecord(ctx, second, next, progress(1, 1, nil), nil); err != nil {
		t.Fatal(err)
	}
	if got := other.turn(id).StatusChangedAt; !got.Equal(dispatched.StatusChangedAt) {
		t.Fatalf("handoff or harness readiness moved working status to %v", got)
	}
	if cleared, err := st.ClearSandbox(ctx, g.SessionID, g.Sandbox, g.SandboxUID); err != nil || cleared {
		t.Fatalf("cleared a running actor: %t %v", cleared, err)
	}
	other.finishRecord(id, second, store.Outcome{StopReason: "end_turn"})
}

func TestRunnerStartCancellation(t *testing.T) {
	t.Parallel()
	st := open(t)
	st.begin("opencode")
	id, writer := st.dispatch().TurnID, uuid.New()
	claimed := st.claim(id, writer)
	if _, _, err := st.another().CancelTurn(ctx, id, store.Person{}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GrantTurn(ctx, writer, claimed, st.grant(id), time.Minute); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("Start after cancel: %v", err)
	}
	if st.turn(id).State != store.TurnDispatching {
		t.Fatal("cancelled turn marked as sent")
	}
}

func TestConcurrentGrantAndCancel(t *testing.T) {
	t.Parallel()
	st := open(t)
	st.begin("opencode")
	id := st.dispatch().TurnID
	from := st.claim(id, st.writer)
	grant := st.grant(id)
	other := st.another()
	var grantErr error
	var cancelled store.Turn
	atOnce(2, func(i int) {
		if i == 0 {
			_, grantErr = st.GrantTurn(ctx, st.writer, from, grant, time.Minute)
			return
		}
		var err error
		cancelled, _, err = other.CancelTurn(ctx, id, store.Person{}, "")
		if err != nil {
			t.Error(err)
		}
	})

	// Cancellation sees the committed grant or prevents it altogether.
	final := st.turn(id)
	if final.CancelRequestedAt == nil || cancelled.ExecutionID != final.ExecutionID || cancelled.State != final.State {
		t.Fatalf("cancellation saw %+v, final turn %+v", cancelled, final)
	}
	switch {
	case grantErr == nil:
		if final.State != store.TurnRunning || final.ExecutionID != grant.ExecutionID {
			t.Fatalf("lost grant: %+v", final)
		}
	case errors.Is(grantErr, store.ErrChanged):
		if final.State != store.TurnDispatching || final.ExecutionID != uuid.Nil {
			t.Fatalf("grant after cancellation: %+v", final)
		}
	default:
		t.Fatal(grantErr)
	}
	if ok, err := st.CanActivate(ctx, from, grant, time.Minute); err != nil || ok {
		t.Fatalf("activation after cancellation: %t, %v", ok, err)
	}
	if _, err := other.RunningTurn(ctx, grant.SessionID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("turn still authorized after cancellation: %v", err)
	}
}

// Loss of control must revoke access even when nobody requested cancellation.
func TestQuarantineRevokesTurnAccess(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.session()
	server, err := st.CreateMcpServer(ctx, store.McpServer{Name: "tools", Transport: store.TransportHTTP, URL: "https://tools.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetSessionMcpServer(ctx, session, server.ID, true); err != nil {
		t.Fatal(err)
	}
	other := st.another()
	check := func(phase string, want error) {
		t.Helper()
		_, a2a := other.RunningTurn(ctx, session)
		_, _, provider := other.RunningProvider(ctx, session)
		_, _, mcp := other.RunningMcpServer(ctx, session, server.ID)
		if !errors.Is(a2a, want) || !errors.Is(provider, want) || !errors.Is(mcp, want) {
			t.Fatalf("%s: A2A %v, provider %v, MCP %v, want %v", phase, a2a, provider, mcp, want)
		}
	}
	turn := st.running(session)
	check("granted", nil)
	stop, err := st.RequestStop(ctx, turn.Checkpoint, store.StopDecision{
		Failure:  store.Failure{Reason: store.FailureRunner, Message: "lost contact"},
		Deadline: time.Now().Add(time.Minute), ControlSeq: turn.Checkpoint.Revision(),
	})
	if err != nil {
		t.Fatal(err)
	}
	check("stopping", store.ErrNotFound)
	if err := st.QuarantineTurn(ctx, stop); err != nil {
		t.Fatal(err)
	}
	check("quarantined", store.ErrNotFound)
}

func TestStoppingRetainsTheGrantAndUnknownOutcome(t *testing.T) {
	t.Parallel()
	st := open(t)
	turn := st.running(st.session())
	failure := store.Failure{Reason: store.FailureRunner, Message: "stop unconfirmed"}
	if _, err := st.RequestStop(ctx, turn.Checkpoint, store.StopDecision{Failure: failure, Deadline: time.Now().Add(time.Minute), ControlSeq: turn.Checkpoint.Revision()}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RunningTurn(ctx, turn.SessionID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("access while stopping: %v", err)
	}
	if _, err := st.RequestStop(ctx, turn.Checkpoint, store.StopDecision{Failure: failure, Deadline: time.Now().Add(time.Minute), ControlSeq: turn.Checkpoint.Revision()}); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("stale stop: %v", err)
	}
	if _, _, err := st.CancelTurn(ctx, turn.ID, store.Person{}, ""); err != nil {
		t.Fatal(err)
	}
	other := st.another()
	other.claim(turn.ID, other.writer)
	seen, err := other.FollowTurn(ctx, turn.ID)
	if err != nil || seen.ExecutionID != turn.ExecutionID || seen.Failure == nil || !reflect.DeepEqual(*seen.Failure, failure) {
		t.Fatalf("stop decision lost: %+v %v", seen, err)
	}
	ended := other.end(turn.ID, store.Outcome{Failure: failure, Unknown: true})
	if ended.State != store.TurnCancelled || !ended.OutcomeUnknown || ended.RecordIncomplete {
		t.Fatalf("lost warning on cancellation: %+v", ended)
	}
}

func TestTurnCheckpointContinuation(t *testing.T) {
	t.Parallel()
	st := open(t)
	session, turn := st.begin("opencode")
	st.dispatch()
	st.authorize(turn.ID)
	cp, _ := st.checkpoint(turn.ID)
	prefix := strings.Repeat("가", 200)
	initial := []turnrecord.Item{{Seq: 1, Item: json.RawMessage(`{"type":"message","text":"` + prefix + `"}`), MessageID: `"m"`}}
	from, err := st.SaveTurnCheckpoint(ctx, st.writer, cp, progress(1, 1, changesOf(initial...)))
	if err != nil {
		t.Fatal(err)
	}
	more := progress(2, 2, []turnrecord.Change{textChange(int64(len(prefix)), `"m"`, "b")})
	storetest.Exec(t, st.database, `alter table turn_segments add constraint reject_part check (false) not valid`)
	if _, err := st.SaveTurnCheckpoint(ctx, st.writer, from, more); err == nil || errors.Is(err, store.ErrChanged) {
		t.Fatalf("rejected continuation: %v", err)
	}
	if got, items := st.checkpoint(turn.ID); got != from || !reflect.DeepEqual(items, initial) {
		t.Fatalf("partial write: %+v, %+v", got, items)
	}
	storetest.Exec(t, st.database, `alter table turn_segments drop constraint reject_part`)
	next, err := st.SaveTurnCheckpoint(ctx, st.writer, from, more)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveTurnCheckpoint(ctx, st.writer, from, more); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("repeated continuation: %v", err)
	}
	final := progress(4, 3, []turnrecord.Change{textChange(int64(len(prefix)+1), `"m"`, "c")})
	if _, err := st.FinishTurnRecord(ctx, st.writer, next, &final, store.Outcome{StopReason: "end_turn"}); err != nil {
		t.Fatal(err)
	}
	if err := store.MigrateTo(ctx, st.database, 24); err == nil {
		t.Fatal("downgrade discarded saved continuations")
	}
	// Simulate a pre-preview manifest, including the two continuations.
	storetest.Exec(t, st.database, `update turn_items set sources=sources #- '{text,head}' where turn_id=$1`, turn.ID)
	if err := store.Migrate(ctx, st.database); err != nil {
		t.Fatal(err)
	}

	fork, err := st.ForkSession(ctx, session, store.Fork{ID: uuid.New(), Seq: 1, Sandbox: "copy", SandboxUID: uuid.NewString()})
	if err != nil {
		t.Fatal(err)
	}
	turns, err := st.Turns(ctx, fork.ID, math.MaxInt32, 10)
	if err != nil || len(turns) != 1 {
		t.Fatalf("fork: %+v, %v", turns, err)
	}
	copied := turns[0].ID
	want := []json.RawMessage{json.RawMessage(`{"type":"message","text":"` + prefix + `bc"}`)}
	original := st.source(turn.ID, 1, "text", "utf8", []byte(prefix+"bc"))
	child := st.source(copied, 1, "text", "utf8", []byte(prefix+"bc"))
	if original.CanRead(child, 0, original.End) {
		t.Fatal("fork shared source identity")
	}
	items, err := st.ItemsOf(ctx, []uuid.UUID{copied, turn.ID})
	if err != nil || !reflect.DeepEqual(items[turn.ID], want) || !reflect.DeepEqual(items[copied], want) {
		t.Fatalf("items of both turns: %v, %v", items, err)
	}
	if _, err := st.EndSession(ctx, session, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteSession(ctx, session); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ReadSource(ctx, original, 0, original.End); !errors.Is(err, store.ErrSourceExpired) {
		t.Fatal("deleted parent", err)
	}
	cards, err := st.Cards(ctx, fork.ID, math.MaxInt32, 10)
	if err != nil || len(cards) != 1 || len(cards[0].Items) != 1 || !reflect.DeepEqual(cards[0].Items[0].Item, want[0]) || len(cards[0].Sources) != 1 || cards[0].Sources[0] != child {
		t.Fatal("fork preview", err)
	}
	st.readBytes(child, 3, child.End, []byte(prefix[3:]+"bc"))
	if left := rows(t, st.database, "select count(*) from turn_segments"); !reflect.DeepEqual(left, []string{"3"}) {
		t.Fatalf("parts after deleting source: %v", left)
	}
	if got, err := st.TurnItems(ctx, copied); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("fork after deleting source: %s, %v", got, err)
	}
}

func TestTurnCheckpointChecksContinuationBeforeCommit(t *testing.T) {
	t.Parallel()
	st := open(t)
	id := st.running(st.session()).ID
	cp := st.claim(id, st.writer)
	first := turnrecord.Item{Seq: 1, Item: json.RawMessage(`{"type":"message","text":"Hello"}`), MessageID: `"id"`}
	from, err := st.SaveTurnCheckpoint(ctx, st.writer, cp, progress(1, 1, changesOf(first)))
	if err != nil {
		t.Fatal(err)
	}
	continuation := func(offset int64, data string) store.TurnProgress {
		change := textChange(offset, first.MessageID, data)
		if data == "blocks" {
			change.Fields = map[string]turnrecord.Field{"content": {Format: turnrecord.Blocks, Data: []byte("{}\n")}}
		}
		p := progress(2, 2, []turnrecord.Change{change})
		p.Digest[0] = 42
		return p
	}
	for _, bad := range []store.TurnProgress{
		continuation(8, " World"), continuation(3, " World"), continuation(-1, " World"),
		continuation(5, "blocks"), continuation(5, ""), continuation(5, "\xff"),
	} {
		if _, err := st.SaveTurnCheckpoint(ctx, st.writer, from, bad); !errors.Is(err, turnrecord.ErrConflict) {
			t.Fatalf("accepted continuation %+v: %v", bad, err)
		}
		if _, err := st.FinishTurnRecord(ctx, st.writer, from, &bad, store.Outcome{StopReason: "end_turn"}); !errors.Is(err, turnrecord.ErrConflict) {
			t.Fatalf("finished with invalid continuation: %v", err)
		}
	}
	if got, items := st.checkpoint(id); got != from || !reflect.DeepEqual(items, []turnrecord.Item{first}) {
		t.Fatalf("rejected write advanced checkpoint: %+v, %+v", got, items)
	}
	next, err := st.SaveTurnCheckpoint(ctx, st.writer, from, continuation(5, " World"))
	if err != nil {
		t.Fatal(err)
	}
	got, items := st.checkpoint(id)
	if got != next || got.Digest[0] != 42 || len(items) != 1 || items[0].MessageID != first.MessageID || string(items[0].Item) != `{"type":"message","text":"Hello World"}` {
		t.Fatalf("valid retry: %+v, %+v", got, items)
	}
	if len(rows(t, st.database, "select start_byte from turn_segments")) != 2 {
		t.Fatal("short messages must use the same immutable segments")
	}
}

func TestTurnCheckpointBlockOffsets(t *testing.T) {
	t.Parallel()
	st := open(t)
	id := st.running(st.session()).ID
	from := st.claim(id, st.writer)
	save := func(seq uint64, at int64, content string) (store.TurnCheckpoint, error) {
		return st.SaveTurnCheckpoint(ctx, st.writer, from, progress(seq, seq, []turnrecord.Change{{Seq: 1, Offset: at, Header: json.RawMessage(`{"type":"thought"}`), Fields: map[string]turnrecord.Field{"content": {Format: turnrecord.Blocks, Data: []byte(content)}}}}))
	}
	var err error
	from, err = save(1, 0, "{\"id\":1}\n")
	if err != nil {
		t.Fatal(err)
	}
	from, err = save(2, 9, "{\"id\":2}\n{\"id\":3}\n")
	if err != nil {
		t.Fatal(err)
	}
	st = st.another()
	from = st.claim(id, st.writer)
	for _, at := range []int64{3, 26, 28} {
		if _, err := save(3, at, "{}\n"); !errors.Is(err, turnrecord.ErrConflict) {
			t.Fatalf("accepted offset %d: %v", at, err)
		}
	}
	for _, data := range []string{`"text"`, `[]`, `[broken`} {
		if _, err := save(3, 27, data); !errors.Is(err, turnrecord.ErrConflict) {
			t.Fatalf("accepted content %s: %v", data, err)
		}
	}
	next, err := save(3, 27, "{\"id\":4}\n")
	if err != nil {
		t.Fatal(err)
	}
	got, items := st.checkpoint(id)
	if got != next || len(items) != 1 || string(items[0].Item) != `{"type":"thought","content":[{"id":1},{"id":2},{"id":3},{"id":4}]}` {
		t.Fatalf("continued blocks: %+v, %+v", got, items)
	}
}

func TestHistoryByteBudget(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.session()
	for seq := 2; seq <= 4; seq++ {
		turn := st.running(session)
		cp, err := st.SaveTurnCheckpoint(ctx, st.writer, turn.Checkpoint, progress(1, 1, []turnrecord.Change{textChange(0, "", "가")}))
		if err != nil {
			t.Fatal(err)
		}
		final := progress(3, 2, []turnrecord.Change{textChange(3, "", fmt.Sprint(seq))})
		if _, err := st.FinishTurnRecord(ctx, st.writer, cp, &final, store.Outcome{StopReason: "end_turn"}); err != nil {
			t.Fatal(err)
		}
	}
	storetest.Exec(t, st.database, `insert into turn_messages (turn_id,message) select id,'{"text":"a"}'::jsonb from turns where seq>1`)
	size := len(`{"text": "a"}`) + len(`{"type":"message","text":"가4"}`)
	for _, test := range []struct {
		before, limit, budget int
		want                  []int
	}{
		{5, 100, 2 * size, []int{4, 3}},
		{5, 100, 2*size - 1, []int{4}},
		{4, 100, 1, []int{3}},
		{3, 100, 2 * size, []int{2, 1}},
		{5, 1, 3 * size, []int{4}},
		{1, 100, 3 * size, nil},
	} {
		page, err := st.History(ctx, session, store.HistoryQuery{Before: test.before, Limit: test.limit, Budget: test.budget, Messages: true, Items: true, Details: true})
		if err != nil {
			t.Fatal(err)
		}
		var got []int
		for _, turn := range page.Turns {
			got = append(got, turn.Seq)
			if turn.Seq > 1 {
				want := fmt.Sprintf(`{"type":"message","text":"가%d"}`, turn.Seq)
				items := page.Cards[turn.ID].Items
				if len(page.Cards[turn.ID].Message) == 0 || len(items) != 1 || string(items[0].Item) != want {
					t.Fatalf("turn %d: %s, %v", turn.Seq, page.Cards[turn.ID].Message, items)
				}
			}
		}
		if !reflect.DeepEqual(got, test.want) {
			t.Fatalf("page %+v: got %v", test, got)
		}
	}
}

func TestHistoryFailureBudget(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent := st.agentOf("opencode")
	session := st.sessionOf(agent.ID)
	storetest.Exec(t, st.database, `insert into turns
		(id, session_id, seq, state, ended_at, failure_reason, failure_message, failure_data)
		select gen_random_uuid(), $1, n, 'failed', now(), 'harness_error', '오류', '{"info":"detail"}'::jsonb
		from generate_series(2, 4) n`, session)

	for _, details := range []bool{false, true} {
		size := len("오류")
		if details {
			size += len(`{"info": "detail"}`)
		}
		exact := store.HistoryQuery{Before: 5, Limit: 1, Budget: size, RequireFit: true, Details: details}
		if page, err := st.History(ctx, session, exact); err != nil || len(page.Turns) != 1 {
			t.Fatalf("exact budget: %+v, %v", page, err)
		}
		exact.Budget--
		if _, err := st.History(ctx, session, exact); !errors.Is(err, store.ErrHistoryBudget) {
			t.Fatalf("one byte over budget: %v", err)
		}
		for _, test := range []struct {
			budget, count int
		}{{1, 1}, {2*size - 1, 1}, {2 * size, 2}, {2*size + 1, 2}, {3 * size, 3}} {
			query := store.HistoryQuery{Limit: 100, Budget: test.budget, Details: details,
				Tasks: &store.TaskList{AgentID: agent.ID, States: []string{store.TurnFailed}}}
			page, err := st.History(ctx, session, query)
			if err != nil || len(page.Turns) != test.count || page.Total != 3 || page.More != (test.count < 3) {
				t.Fatalf("query %+v: %+v, %v", query, page, err)
			}
			for i, turn := range page.Turns {
				f := turn.Failure
				if turn.Seq != 4-i || f == nil || f.Message != "오류" || (f.Data != nil) != details {
					t.Fatalf("query %+v: turn %d: %+v", query, turn.Seq, f)
				}
			}
		}
	}
}

func TestHistoryRejectsPartialRead(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent := st.agentOf("opencode")
	session := st.sessionOf(agent.ID)
	id := st.running(session).ID
	var batch []turnrecord.Change
	for seq := 1; seq <= 3; seq++ {
		change := textChange(0, "", "a")
		change.Seq = seq
		batch = append(batch, change)
	}
	if _, err := st.SaveTurnCheckpoint(ctx, st.writer, st.claim(id, st.writer), progress(3, 3, batch)); err != nil {
		t.Fatal(err)
	}
	storetest.Exec(t, st.database, `delete from turn_segments where turn_id=$1 and seq=2`, id)

	// The queued turn fits. The next card has its own verified prefix.
	queued := st.queue(session)
	query := store.HistoryQuery{Limit: 100, Budget: 1, Items: true, Tasks: &store.TaskList{AgentID: agent.ID}}
	page, err := st.History(ctx, session, query)
	if err != nil || len(page.Turns) != 1 || page.Turns[0].ID != queued.ID || !page.More || page.Total != 3 {
		t.Fatalf("page before the gap = %+v, %v", page, err)
	}
	query.Tasks.Before = &store.TaskCursor{At: queued.CreatedAt.Truncate(time.Millisecond), Session: session, Seq: queued.Seq}
	query.RequireFit = true
	if _, err := st.History(ctx, session, query); !errors.Is(err, store.ErrHistoryBudget) {
		t.Fatalf("oversized turn read before admission: %v", err)
	}
	query.RequireFit = false
	if page, err := st.History(ctx, session, query); err != nil || len(page.Cards[id].Items) != len(batch) {
		t.Fatal("display prefix read a segment", err)
	}
	storetest.Exec(t, st.database, `update turn_items set sources=jsonb_set(sources,'{text,head}','"eA=="') where turn_id=$1 and seq=2`, id)
	if _, err := st.History(ctx, session, query); !errors.Is(err, turnrecord.ErrConflict) {
		t.Fatalf("selected gap: %v", err)
	}
	query.Items = false
	if page, err := st.History(ctx, session, query); err != nil || len(page.Turns) != 2 || page.More {
		t.Fatalf("status-only page = %+v, %v", page, err)
	}

	// The first item has already been consumed when the gap is found.
	if items, err := st.TurnItems(ctx, id); !errors.Is(err, turnrecord.ErrConflict) || items != nil {
		t.Fatalf("items = %s, %v", items, err)
	}
	if saved, err := storetest.ReadRecord(ctx, st.Store, id); !errors.Is(err, turnrecord.ErrConflict) || saved.Items != nil {
		t.Fatalf("checkpoint = %+v, %v", saved, err)
	}
	if _, record, err := st.RestoreTurn(ctx, id); !errors.Is(err, turnrecord.ErrConflict) || record != nil {
		t.Fatalf("restored = %+v, %v", record, err)
	}
}
