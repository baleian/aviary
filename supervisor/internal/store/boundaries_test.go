package store_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
	"aviary/supervisor/internal/turnrecord"
)

func TestStartTurnRecord(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.session()
	before := st.running(session)
	if _, _, err := st.StartTurnRecord(ctx, st.writer, before.Checkpoint, store.TurnProgress{Through: 1, LastOutput: 1}, nil); err != nil {
		t.Fatal(err)
	}
	st.finishRecord(before.ID, st.writer, store.Outcome{StopReason: "end_turn"})
	turn := st.running(session)
	// A resource report was committed before the harness was ready.
	from, err := st.SaveTurnCheckpoint(ctx, st.writer, turn.Checkpoint, progress(1, 0, nil))
	if err != nil {
		t.Fatal(err)
	}
	prefix := store.TurnProgress{Through: 3, LastOutput: 3, Items: []turnrecord.Item{
		{Seq: 1, Item: json.RawMessage(`{"type":"message","text":"before"}`), MessageID: `"m"`},
	}}
	other := st.another()
	storetest.Exec(t, st.database, "alter table turns add constraint refuse_forget check (forgotten_at is null)")
	if _, _, err := st.StartTurnRecord(ctx, st.writer, from, prefix, nil); err == nil || errors.Is(err, store.ErrChanged) {
		t.Fatalf("rejected memory correction: %v", err)
	}
	if got := other.record(turn.ID); got.Checkpoint != from || got.Turn.StartedAt != nil || len(got.Items) != 0 || other.turn(before.ID).ForgottenAt != nil {
		t.Fatalf("partial start: %+v", got)
	}
	storetest.Exec(t, st.database, "alter table turns drop constraint refuse_forget")
	next, startup, err := st.StartTurnRecord(ctx, st.writer, from, prefix, nil)
	if err != nil || startup <= 0 || next.Revision() != from.Revision()+1 || next.RecordedSeq != 3 || next.LastOutputSeq != 3 {
		t.Fatalf("start: %+v, %v, %v", next, startup, err)
	}
	saved := other.record(turn.ID)
	if saved.Checkpoint != next || saved.Turn.StartedAt == nil || !reflect.DeepEqual(saved.Items, prefix.Items) || other.turn(before.ID).ForgottenAt == nil {
		t.Fatalf("read back start: %+v", saved)
	}
	for _, cp := range []store.TurnCheckpoint{from, next} {
		if _, _, err := other.StartTurnRecord(ctx, st.writer, cp, store.TurnProgress{Through: 4, LastOutput: 4}, &store.Remembered{Turn: before.ID}); !errors.Is(err, store.ErrChanged) {
			t.Fatalf("repeated start: %v", err)
		}
	}
	if _, err := st.SaveTurnCheckpoint(ctx, st.writer, next, progress(4, 3, nil)); err != nil {
		t.Fatal(err)
	}
}

func TestStartTurnRecordIgnoresNonPredecessors(t *testing.T) {
	t.Parallel()
	for _, future := range []bool{false, true} {
		st := open(t)
		turn := st.running(st.session())
		id := turn.ID
		if future {
			id = st.queue(turn.SessionID).ID
		}
		_, _, err := st.StartTurnRecord(ctx, st.writer, turn.Checkpoint, store.TurnProgress{Through: 1, LastOutput: 1}, &store.Remembered{Turn: id, Left: true, Waiting: "1"})
		if err != nil || st.turn(id).ForgottenAt != nil {
			t.Fatalf("invalid memory report %s: %v", id, err)
		}
	}
}

func TestFinishTurnRecord(t *testing.T) {
	t.Parallel()
	st := open(t)
	turn := st.running(st.session())
	start, _, err := st.StartTurnRecord(ctx, st.writer, turn.Checkpoint, store.TurnProgress{Through: 1, LastOutput: 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	from, err := st.SaveTurnCheckpoint(ctx, st.writer, start, progress(2, 2, []turnrecord.Item{
		{Seq: 1, Item: json.RawMessage(`{"type":"message","text":"a"}`), MessageID: `"m"`},
	}))
	if err != nil {
		t.Fatal(err)
	}
	final := store.TurnProgress{Through: 6, LastOutput: 4, Items: []turnrecord.Item{
		{Seq: 1, Item: json.RawMessage(`{"type":"message","text":"ab\u0000"}`), MessageID: `"m"`},
		{Seq: 2, Item: json.RawMessage(`{"type":"plan","entries":[]}`)},
	}}
	usage := store.Usage{TotalTokens: 10, InputTokens: 6, OutputTokens: 4, ThoughtTokens: new(int64(0))}
	outcome := store.Outcome{StopReason: "end_turn", Usage: &usage}
	checkUsage := func(want store.Usage) {
		t.Helper()
		session, err := st.Session(ctx, turn.SessionID)
		if err != nil || !reflect.DeepEqual(session.Usage, want) {
			t.Fatalf("session usage: %+v %v", session.Usage, err)
		}
		agent, err := st.AgentUsage(ctx, turn.AgentID)
		if err != nil || !reflect.DeepEqual(agent, want) {
			t.Fatalf("agent usage: %+v %v", agent, err)
		}
	}
	other := st.another()
	if _, changed, err := other.EndTurn(ctx, turn.ID, st.writer, outcome); err != nil || changed {
		t.Fatalf("legacy end: %t %v", changed, err)
	}
	behind := st.queue(turn.SessionID)
	before := st.record(turn.ID)
	storetest.Exec(t, st.database, "alter table turn_items add constraint reject_last check (seq <> 2)")
	if _, err := st.FinishTurnRecord(ctx, st.writer, from, &final, outcome); err == nil || errors.Is(err, store.ErrChanged) {
		t.Fatalf("rejected item: %v", err)
	}
	if got := other.record(turn.ID); !reflect.DeepEqual(got, before) {
		t.Fatalf("partial end: %+v", got)
	}
	if next, err := other.NextTurns(ctx, 1); err != nil || len(next) != 0 {
		t.Fatalf("early dispatch: %v %v", next, err)
	}
	checkUsage(store.Usage{})
	storetest.Exec(t, st.database, "alter table turn_items drop constraint reject_last")
	peers := st.supervisors(4)
	results := make([]error, len(peers))
	atOnce(len(peers), func(i int) {
		_, results[i] = peers[i].FinishTurnRecord(ctx, st.writer, from, &final, outcome)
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
		t.Fatalf("%d successful finishes", won)
	}
	got := other.record(turn.ID)
	ended, cp := got.Turn, got.Checkpoint
	if ended.State != store.TurnCompleted || ended.EndedAt == nil || ended.RecordedAt == nil || !ended.EndedAt.Equal(*ended.RecordedAt) || !reflect.DeepEqual(ended.Usage, &usage) ||
		cp.WriterID != uuid.Nil || cp.Revision() != from.Revision()+1 || cp.RecordedSeq != 6 || cp.LastOutputSeq != 4 || !reflect.DeepEqual(got.Items, final.Items) {
		t.Fatalf("read back end: %+v", got)
	}
	if _, err := other.FinishTurnRecord(ctx, st.writer, from, &final, outcome); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("repeated end: %v", err)
	}
	if written, err := other.RecordTurn(ctx, turn.ID, []json.RawMessage{final.Items[0].Item}, true); err != nil || written {
		t.Fatalf("legacy record: %t %v", written, err)
	}
	if after := other.record(turn.ID); !reflect.DeepEqual(after, got) {
		t.Fatal("a retry changed the record")
	}
	checkUsage(usage)
	if next := other.dispatch(); next.TurnID != behind.ID {
		t.Fatal("next turn was not released")
	}
}

func TestFinishTurnRecordResolutions(t *testing.T) {
	t.Parallel()
	st := open(t)
	turn := st.running(st.session())
	id, writer := turn.ID, st.writer
	st.request(id, writer, turnrecord.ApprovalRequested, `{"id":"a","options":[{"id":"once"}]}`)
	beforeAnswer := st.request(id, writer, turnrecord.ApprovalRequested, `{"id":"b"}`)
	if _, err := st.AnswerTurnRequest(ctx, id, "a", choice("m")); err != nil {
		t.Fatal(err)
	}
	storetest.Age(t, st.database, time.Hour, id)
	before := st.record(id)
	record, err := turnrecord.Restore(before.Items, before.Requests)
	if err != nil {
		t.Fatal(err)
	}
	resolve := func(seq uint64, data string) store.TurnResolution {
		t.Helper()
		delta, err := record.Add(turnrecord.ApprovalResolved, data)
		if err != nil || delta.Request == nil {
			t.Fatalf("resolution: %v, %v", delta, err)
		}
		return store.TurnResolution{Seq: seq, Request: *delta.Request}
	}
	a := resolve(3, `{"id":"a","outcome":"selected","option_id":"once"}`)
	b := resolve(4, `{"id":"b","outcome":"cancelled"}`)
	changes, err := record.ChangedItems()
	if err != nil {
		t.Fatal(err)
	}
	final := store.TurnProgress{Through: 5, LastOutput: 4, Items: changes}
	outcome := store.Outcome{StopReason: "end_turn"}
	if _, err := st.FinishTurnRecord(ctx, writer, beforeAnswer, &final, outcome, a, b); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("stale end after answer: %v", err)
	}
	wrong := b
	wrong.Request.ID = "missing"
	if _, err := st.FinishTurnRecord(ctx, writer, before.Checkpoint, &final, outcome, a, wrong); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("missing request: %v", err)
	}
	if got := st.record(id); !reflect.DeepEqual(got, before) {
		t.Fatalf("partial settlement: %+v", got)
	}
	ended, err := st.FinishTurnRecord(ctx, writer, before.Checkpoint, &final, outcome, a, b)
	if err != nil || ended.WaitingSince != nil || len(st.openRequests(id)) != 0 {
		t.Fatalf("finish: %+v, %v", ended, err)
	}
	got := st.record(id)
	if !reflect.DeepEqual(got.Requests, record.Requests()) || !reflect.DeepEqual(got.Items, changes) {
		t.Fatalf("final requests: %+v", got)
	}
	if _, err := turnrecord.Restore(got.Items, got.Requests); err != nil {
		t.Fatal(err)
	}
	if waited, err := st.Waited(ctx, id); err != nil || waited < time.Hour || waited > 2*time.Hour {
		t.Fatalf("waited: %v, %v", waited, err)
	}
}

func TestFinishTurnRecordAfterStop(t *testing.T) {
	t.Parallel()
	st := open(t)
	turn := st.running(st.session())
	id, writer := turn.ID, st.writer
	st.request(id, writer, turnrecord.ApprovalRequested, `{"id":"a","options":[{"id":"once"}]}`)
	if _, err := st.AnswerTurnRequest(ctx, id, "a", choice("m")); err != nil {
		t.Fatal(err)
	}
	failure := store.Failure{Reason: store.FailureRunner, Message: "runner lost", Data: json.RawMessage(`{"status":503}`)}
	stopping, err := st.RequestStop(ctx, st.record(id).Checkpoint, store.StopDecision{Failure: failure, Deadline: time.Now().Add(time.Minute), ControlSeq: turn.Checkpoint.Revision()})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CancelTurn(ctx, id, store.Person{}, ""); err != nil {
		t.Fatal(err)
	}
	outcome := store.Outcome{Unknown: true}
	if _, err := st.FinishTurnRecord(ctx, writer, stopping, nil, outcome); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("stale end after cancellation: %v", err)
	}
	other := st.another()
	current := other.claim(id, other.writer)
	if _, err := st.FinishTurnRecord(ctx, writer, current, nil, outcome); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("old writer: %v", err)
	}
	ended := other.finishRecord(id, other.writer, outcome)
	if ended.State != store.TurnCancelled || !ended.OutcomeUnknown || ended.RecordIncomplete || ended.Failure == nil || !sameFailure(*ended.Failure, failure) {
		t.Fatalf("unknown cancelled outcome: %+v", ended)
	}
	after := st.record(id)
	if !reflect.DeepEqual(after.Turn, ended) || after.Checkpoint.RecordedSeq != 1 || after.Checkpoint.LastOutputSeq != 1 || !after.Requests[0].Pending() || len(st.openRequests(id)) != 0 {
		t.Fatalf("unconfirmed answer: %+v", after)
	}
	if stopping, err := st.SessionStopping(ctx, turn.SessionID); err != nil || stopping {
		t.Fatalf("still stopping: %t %v", stopping, err)
	}
}

func TestFinishTurnRecordWithoutEvents(t *testing.T) {
	t.Parallel()
	st := open(t)
	session, turn := st.begin("opencode")
	st.dispatch()
	from := st.claim(turn.ID, st.writer)
	progress := store.TurnProgress{Through: 1, LastOutput: 1}
	if _, _, err := st.StartTurnRecord(ctx, st.writer, from, progress, nil); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("start before grant: %v", err)
	}
	if _, err := st.FinishTurnRecord(ctx, st.writer, from, &progress, store.Outcome{StopReason: "end_turn"}); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("output before grant: %v", err)
	}
	failed := st.finishRecord(turn.ID, st.writer, store.Outcome{Failure: store.Failure{Reason: store.FailureStartup}})
	if failed.State != store.TurnFailed || failed.RecordedAt == nil || failed.OutcomeUnknown || failed.RecordIncomplete || failed.Usage != nil {
		t.Fatalf("before grant: %+v", failed)
	}
	running := st.running(session)
	incomplete := st.finishRecord(running.ID, st.writer, store.Outcome{StopReason: "end_turn", Incomplete: true})
	if incomplete.State != store.TurnCompleted || !incomplete.RecordIncomplete || incomplete.OutcomeUnknown || incomplete.Failure != nil {
		t.Fatalf("known outcome with incomplete history: %+v", incomplete)
	}
}

func TestTurnRecordWriterHandoff(t *testing.T) {
	t.Parallel()
	st := open(t)
	turn := st.running(st.session())
	other := st.another()
	next := other.claim(turn.ID, other.writer)
	start := store.TurnProgress{Through: 1, LastOutput: 1}
	end := store.Outcome{StopReason: "end_turn"}
	for _, stale := range []store.TurnCheckpoint{turn.Checkpoint, next} {
		if _, _, err := st.StartTurnRecord(ctx, st.writer, stale, start, nil); !errors.Is(err, store.ErrChanged) {
			t.Fatalf("late start: %v", err)
		}
		if _, err := st.FinishTurnRecord(ctx, st.writer, stale, nil, end); !errors.Is(err, store.ErrChanged) {
			t.Fatalf("late end: %v", err)
		}
	}
	if _, _, err := other.StartTurnRecord(ctx, other.writer, next, start, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CancelTurn(ctx, turn.ID, store.Person{}, ""); err != nil {
		t.Fatal(err)
	}
	failure := store.Failure{Reason: store.FailureSandboxLost, Message: "lost the actor"}
	ended := other.finishRecord(turn.ID, other.writer, store.Outcome{Unknown: true, Incomplete: true, Failure: failure})
	if ended.State != store.TurnCancelled || !ended.OutcomeUnknown || !ended.RecordIncomplete || ended.Failure == nil || !sameFailure(*ended.Failure, failure) {
		t.Fatalf("unknown outcome after handoff: %+v", ended)
	}
}
