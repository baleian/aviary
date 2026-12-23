package store_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
	"aviary/supervisor/internal/turnrecord"
)

// Compare an uninterrupted record, a restart after every transaction,
// and the runner's replay without the independently accepted messages.
func TestTurnRequestRestore(t *testing.T) {
	t.Parallel()
	st := open(t)
	id, writer := st.running(st.sessionAs(requestOwner)).ID, uuid.New()
	cp := st.claim(id, writer)
	live, resumed, replay := turnrecord.New(), turnrecord.New(), turnrecord.New()
	restore := func(seq, output uint64) {
		t.Helper()
		saved := st.record(id)
		if saved.Checkpoint.RecordedSeq != seq || saved.Checkpoint.LastOutputSeq != output || !reflect.DeepEqual(saved.Requests, live.Requests()) {
			t.Fatalf("at %d: checkpoint %+v requests %+v, want %+v", seq, saved.Checkpoint, saved.Requests, live.Requests())
		}
		cp = saved.Checkpoint
		var err error
		resumed, err = turnrecord.Restore(saved.Items, saved.Requests)
		if err != nil {
			t.Fatal(err)
		}
		if err := resumed.CheckReplay(replay); err != nil {
			t.Fatalf("at %d: %v", seq, err)
		}
		if edits, err := resumed.ChangedItems(); err != nil || len(edits) != 0 {
			t.Fatalf("restored edits: %+v, %v", edits, err)
		}
		want, err := live.Items()
		if err != nil {
			t.Fatal(err)
		}
		if got, err := resumed.Items(); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("at %d: items %s, %v, want %s", seq, got, err, want)
		}
	}
	event := func(kind, data string) {
		t.Helper()
		for _, r := range []*turnrecord.Record{live, replay} {
			if _, err := r.Add(kind, data); err != nil {
				t.Fatal(err)
			}
		}
		delta, err := resumed.Add(kind, data)
		if err != nil {
			t.Fatal(err)
		}
		edits, err := resumed.ChangedItems()
		if err != nil {
			t.Fatal(err)
		}
		seq := cp.RecordedSeq + 1
		output := seq
		if kind == "resources.update" {
			output = cp.LastOutputSeq
		}
		if delta.Request != nil {
			_, _, err = st.SaveTurnRequest(ctx, writer, cp, progress(seq, seq, edits), *delta.Request)
		} else {
			_, err = st.SaveTurnCheckpoint(ctx, writer, cp, progress(seq, output, edits))
		}
		if err != nil {
			t.Fatal(err)
		}
		restore(seq, output)
	}
	accept := func(request string, a turnrecord.Answer) {
		t.Helper()
		if err := live.Accept(request, a); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.AnswerTurnRequest(ctx, id, request, a); err != nil {
			t.Fatal(err)
		}
		restore(cp.RecordedSeq, cp.LastOutputSeq)
	}
	event("message.delta", `{"text":"a\u0000b"}`)
	event("message.delta", `{"message_id":null,"text":"c"}`)
	event("message.delta", `{"message_id":"","text":"d"}`)
	event("message.delta", `{"message_id":"m\u0000","text":"e"}`)
	event("message.delta", `{"message_id":"m\u0000","text":"f"}`)
	event("message.delta", `{"message_id":"m\u0000","text":"별🌙\u0000"}`)
	event("thought.delta", `{"content":{"n":9007199254740993}}`)
	event("thought.delta", `{"content":{"text":"\u0000"}}`)
	event("thought.delta", `{"content":{"type":"image","data":"A"}}`)
	event("plan.update", `{"entries":[{"content":"first","status":"pending"}]}`)
	event("tool.call", `{"id":"t","input":{"n":9007199254740993}}`)
	event(turnrecord.ApprovalRequested, `{"id":"1","tool_call":{"id":"t","title":"a\u0000b","n":9007199254740993},"options":[{"id":"once"}]}`)
	event(turnrecord.SurfaceUpdate, `{"id":"s","message":{"version":"1.0"}}`)
	event(turnrecord.SurfaceWaiting, `{"id":"s","request":"2"}`)
	event(turnrecord.ApprovalRequested, `{"id":"3","options":[{"id":"once"}]}`)
	answer := namedChoice("m1")
	answer.Message = json.RawMessage(`{"messageId":"m1","parts":[{"text":"a\u0000b"}],"n":9007199254740993}`)
	event("resources.update", `{"cpu":0.5}`)
	accept("1", answer)
	accept("2", turnrecord.Answer{By: answer.By, Reply: json.RawMessage(`{"text":"Send","data":{"n":9007199254740993}}`), Message: json.RawMessage(`{"messageId":"m2"}`)})
	event("plan.update", `{"entries":[{"content":"replacement","status":"completed"}]}`)
	event("tool.update", `{"id":"t","status":"completed"}`)
	event(turnrecord.SurfaceAnswered, `{"id":"s","request":"2","text":"Send","data":{"n":9007199254740993}}`)
	event(turnrecord.SurfaceWaiting, `{"id":"s","request":"4"}`)
	accept("4", turnrecord.Answer{Reply: json.RawMessage(`{"text":"Again"}`), Message: json.RawMessage(`{"messageId":"m4"}`), By: answer.By})
	event(turnrecord.SurfaceCancelled, `{"id":"s","request":"4"}`)
	event(turnrecord.ApprovalResolved, `{"id":"1","outcome":"selected","option_id":"once"}`)
	accept("3", namedChoice("m3"))
	event(turnrecord.ApprovalResolved, `{"id":"3","outcome":"cancelled"}`)
	requests := resumed.Requests()
	if q := requests[3]; !q.Cancelled || q.Reply != nil || q.Message == nil || q.By == nil || q.Pending() {
		t.Fatalf("lost receipt or deliverable after cancellation: %+v", q)
	}
	if q := requests[2]; !q.Cancelled || q.Message != nil || q.By != nil || q.AnswerMessageID != "m3" {
		t.Fatalf("cancelled approval: %+v", q)
	}
}

func TestTurnRequestConstraints(t *testing.T) {
	t.Parallel()
	st := open(t)
	id, writer := st.running(st.session()).ID, uuid.New()
	st.claim(id, writer)
	st.request(id, writer, turnrecord.ApprovalRequested, `{"id":"1"}`)
	conn, err := pgx.Connect(ctx, st.database)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	reject := func(fields, code string) {
		t.Helper()
		_, err := conn.Exec(ctx, "update turn_requests set "+fields+" where turn_id = $1", id)
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != code {
			t.Fatalf("%s: %v, want %s", fields, err, code)
		}
	}
	reject("item_seq=2", "23503")
	for _, fields := range []string{
		"request=null", "request='null'", "surface_id=''", "surface_id='s'",
		"cancelled=true", "resolved_seq=request_seq, cancelled=true, request=null",
		"resolved_seq=request_seq+1, request=null", "answered_at=now()",
		"answer_message_id='m'", "answered_by='{}'", "option_id='once'", "reply='{}'",
	} {
		reject(fields, "23514")
	}
	if _, _, err := st.AnswerTurnRequest(ctx, id, "1", choice("m")); err != nil {
		t.Fatal(err)
	}
	for _, fields := range []string{"message=null", "answer_hash=null", "answer_hash='short'", "option_id=''", "option_id=null", "reply='{}'", "resolved_seq=2,request=null"} {
		reject(fields, "23514")
	}
}

func TestTurnRequestDivergentApproval(t *testing.T) {
	t.Parallel()
	st := open(t)
	id, writer := st.running(st.session()).ID, uuid.New()
	st.claim(id, writer)
	st.request(id, writer, turnrecord.ApprovalRequested, `{"id":"1","options":[{"id":"once"}]}`)
	storetest.Exec(t, st.database, `update turn_items set item='{"type":"approval","id":"1","options":[]}' where turn_id=$1`, id)
	before := st.turn(id)
	if _, _, err := st.RestoreTurn(ctx, id); !errors.Is(err, turnrecord.ErrConflict) {
		t.Fatalf("restored a different question: %v", err)
	}
	if _, _, err := st.AnswerTurnRequest(ctx, id, "1", choice("m")); !errors.Is(err, turnrecord.ErrConflict) {
		t.Fatalf("accepted a different question: %v", err)
	}
	if after := st.turn(id); !reflect.DeepEqual(before, after) || len(st.openRequests(id)) != 1 || !st.openRequests(id)[0].Waiting() {
		t.Fatal("partially accepted a conflicting answer")
	}
}

func TestTurnRequestStop(t *testing.T) {
	t.Parallel()
	st := open(t)
	id, writer := st.running(st.session()).ID, uuid.New()
	st.claim(id, writer)
	st.request(id, writer, turnrecord.ApprovalRequested, `{"id":"1"}`)
	if _, _, err := st.AnswerTurnRequest(ctx, id, "1", choice("m")); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RequestStop(ctx, st.record(id).Checkpoint, store.StopDecision{Failure: store.Failure{Reason: store.FailureRunner, Message: "stop"}, Deadline: time.Now().Add(time.Minute), ControlSeq: 1}); err != nil {
		t.Fatal(err)
	}
	st.request(id, writer, turnrecord.ApprovalRequested, `{"id":"2"}`)
	if len(st.openRequests(id)) != 0 || st.turn(id).WaitingSince != nil {
		t.Fatal("stopped turn resumed input")
	}
	if _, _, err := st.AnswerTurnRequest(ctx, id, "2", choice("late")); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("late answer: %v", err)
	}
}
