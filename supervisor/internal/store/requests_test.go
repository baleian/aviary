package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
	"aviary/supervisor/internal/turnrecord"
)

func (s supervisor) record(id uuid.UUID) storetest.Record {
	s.t.Helper()
	record, err := storetest.ReadRecord(ctx, s.Store, id)
	if err != nil {
		s.t.Fatal(err)
	}
	return record
}

// Resume from the database at each request boundary, without an event log.
func (s supervisor) request(id, writer uuid.UUID, input ...string) store.TurnCheckpoint {
	s.t.Helper()
	saved := s.record(id)
	record, err := turnrecord.Restore(saved.Items, saved.Requests)
	if err != nil {
		s.t.Fatal(err)
	}
	seq := saved.Checkpoint.RecordedSeq
	var delta turnrecord.Delta
	for i := 0; i < len(input); i += 2 {
		delta, err = record.Add(input[i], input[i+1])
		if err != nil {
			s.t.Fatal(err)
		}
		seq++
	}
	if delta.Request == nil {
		s.t.Fatal("no request transition")
	}
	changes, err := record.ChangedItems()
	if err != nil {
		s.t.Fatal(err)
	}
	next, _, err := s.SaveTurnRequest(ctx, writer, saved.Checkpoint, progress(seq, seq, changes), *delta.Request)
	if err != nil {
		s.t.Fatal(err)
	}
	return next
}

func (s supervisor) openRequests(id uuid.UUID) []turnrecord.Request {
	s.t.Helper()
	requests, err := s.OpenTurnRequests(ctx, id)
	if err != nil {
		s.t.Fatal(err)
	}
	return requests
}

func choice(messageID string) turnrecord.Answer {
	return turnrecord.Answer{
		OptionID: "once",
		Message:  json.RawMessage(fmt.Sprintf(`{"messageId":%q,"parts":[{"text":"once"}]}`, messageID)),
	}
}

var requestOwner = store.Person{Issuer: "issuer", Subject: "ada"}

func namedChoice(messageID string) turnrecord.Answer {
	a := choice(messageID)
	a.By = &turnrecord.Person{Issuer: requestOwner.Issuer, Subject: requestOwner.Subject, Name: "Ada"}
	return a
}

func TestSessionOwnerAtAnswer(t *testing.T) {
	t.Parallel()
	st := open(t)
	owner := requestOwner
	_, turn, _, err := st.CreateSession(ctx, st.agentOf("opencode").ID, uuid.New(), nil, 0, nil, owner, "")
	if err != nil {
		t.Fatal(err)
	}
	st.dispatch()
	st.authorize(turn.ID)
	st.request(turn.ID, st.writer, turnrecord.ApprovalRequested, `{"id":"1","options":[{"id":"once"}]}`)
	for _, by := range []*turnrecord.Person{nil, {Issuer: "other", Subject: owner.Subject}, {Issuer: owner.Issuer, Subject: "other"}} {
		wrong := namedChoice("answer")
		wrong.By = by
		if _, _, err := st.AnswerTurnRequest(ctx, turn.ID, "1", wrong); !errors.Is(err, store.ErrNotOwner) {
			t.Errorf("accepted answer from %+v", by)
		}
	}
	if got := st.openRequests(turn.ID); len(got) != 1 || !got[0].Waiting() {
		t.Fatal("request changed after refusal", got)
	}
	if _, _, err := st.AnswerTurnRequest(ctx, turn.ID, "1", namedChoice("answer")); err != nil {
		t.Fatal(err)
	}
}

func TestSleepSkipsAnswerInProgress(t *testing.T) {
	t.Parallel()
	st := open(t)
	turn := st.running(st.session())
	st.request(turn.ID, st.writer, turnrecord.ApprovalRequested, `{"id":"1","options":[{"id":"once"}]}`)

	// Pause acceptance after it has claimed the turn, before the answer is visible.
	tx := st.hold("select request_id from turn_requests where turn_id = $1 for update", turn.ID)
	_, accepted := blockedBy(t, tx, tx.Conn().PgConn().PID(), func() error {
		_, _, err := st.AnswerTurnRequest(t.Context(), turn.ID, "1", choice("answer"))
		return err
	})
	check, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if until, err := st.BeginReclaim(check, turn.SessionID, turn.SandboxUID, time.Minute); err != nil || !until.IsZero() {
		t.Fatalf("sleep during acceptance: %v, %v", until, err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-accepted; err != nil {
		t.Fatal(err)
	}
}

func TestAnswerDuringSleepRelease(t *testing.T) {
	t.Parallel()
	st := open(t)
	turn := st.running(st.session())
	saved := st.request(turn.ID, st.writer, turnrecord.ApprovalRequested, `{"id":"1","options":[{"id":"once"}]}`)
	until, err := st.BeginReclaim(ctx, turn.SessionID, turn.SandboxUID, time.Minute)
	if err != nil || until.IsZero() {
		t.Fatal("reserve sleep", err)
	}

	// The answer commits after release took its snapshot. Its own notice can
	// arrive while the reservation is still visible.
	tx := st.hold("select id from sessions where id = $1 for no key update", turn.SessionID)
	var next store.SessionHead
	_, released := blockedBy(t, tx, tx.Conn().PgConn().PID(), func() error {
		var err error
		next, err = st.EndSandboxSleep(t.Context(), turn.SessionID, turn.SandboxUID, until)
		return err
	})
	check, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if _, _, err := st.AnswerTurnRequest(check, turn.ID, "1", choice("answer")); err != nil {
		t.Fatal(err)
	}
	input, err := st.ReadTurnInput(check, saved, turn.ExecutionID)
	if err != nil || input.SleepRemaining <= 0 || len(input.Requests) != 1 || !input.Requests[0].Pending() {
		t.Fatal("expected a held answer", input, err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-released; err != nil || next.ID != turn.ID || next.State != store.TurnRunning {
		t.Fatal("missing input check on release", next, err)
	}
}

func TestTurnRequests(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.sessionAs(requestOwner)
	id, writer := st.running(session).ID, uuid.New()
	st.claim(id, writer)
	first := st.request(id, writer,
		"message.delta", `{"text":"Ready"}`,
		turnrecord.ApprovalRequested, `{"id":"9","options":[{"id":"once"}],"tool_call":{"n":9007199254740993}}`)
	if first.RecordedSeq != 2 || first.LastOutputSeq != 2 {
		t.Fatalf("first checkpoint = %+v", first)
	}
	storetest.Age(t, st.database, 48*time.Hour, id)
	since := st.turn(id).WaitingSince
	seen := st.request(id, writer,
		turnrecord.SurfaceUpdate, `{"id":"mail","message":{"version":"1.0"}}`,
		turnrecord.SurfaceWaiting, `{"id":"mail","request":"10"}`)
	other := st.another()
	requests := other.openRequests(id)
	if len(requests) != 2 || requests[0].ID != "9" || requests[1].Surface != "mail" || requests[1].ItemSeq != 3 {
		t.Fatalf("requests = %+v", requests)
	}
	if got := st.turn(id).StatusChangedAt; since == nil || !got.Equal(since.Truncate(time.Millisecond)) {
		t.Fatalf("a second question displaced the first at %v", got)
	}
	if _, duration, err := other.AnswerTurnRequest(ctx, id, "9", namedChoice("m1")); err != nil || duration != 0 {
		t.Fatalf("overlapping wait = %v, %v", duration, err)
	}
	if got := st.turn(id).WaitingSince; got == nil || since == nil || !got.Equal(*since) {
		t.Fatalf("second wait began at %v, want %v", got, since)
	}
	visible, changed, err := other.FirstWaitingRequest(ctx, id)
	if err != nil || visible == nil || visible.ID != "10" || !changed.After(*since) || !changed.Equal(st.turn(id).StatusChangedAt) {
		t.Fatalf("next question = %+v at %v, %v", visible, changed, err)
	}
	// Acceptance advances the revision without consuming a runner event.
	if _, err := st.SaveTurnCheckpoint(ctx, writer, seen, progress(5, 5, nil)); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("stale save after answer: %v", err)
	}
	if got := st.record(id); got.Checkpoint.RecordedSeq != 4 || got.Requests[0].OptionID != "once" || got.Requests[0].Resolved {
		t.Fatalf("accepted approval = %+v", got)
	}
	reply := turnrecord.Answer{
		Message: json.RawMessage(`{"messageId":"m2","parts":[{"text":"Send"}]}`),
		Reply:   json.RawMessage(`{"text":"Send","data":{"body":"Hi"}}`), By: namedChoice("m1").By,
	}
	if _, duration, err := other.AnswerTurnRequest(ctx, id, "10", reply); err != nil || duration < 48*time.Hour {
		t.Fatalf("last wait = %v, %v", duration, err)
	}
	resumed := st.turn(id).StatusChangedAt
	if resumed.Before(changed) {
		t.Fatalf("resumed at %v before the question at %v", resumed, changed)
	}
	if _, duration, err := other.AnswerTurnRequest(ctx, id, "10", reply); err != nil || duration != 0 {
		t.Fatalf("duplicated wait = %v, %v", duration, err)
	}
	waited, err := st.Waited(ctx, id)
	if err != nil || waited < 48*time.Hour || waited >= 49*time.Hour || st.turn(id).WaitingSince != nil {
		t.Fatalf("wait after answers = %v, %v", waited, err)
	}
	requests = other.openRequests(id)
	if len(requests) != 2 || !reflect.DeepEqual(requests[1].Answer, reply) {
		t.Fatalf("answers to deliver = %+v", requests)
	}
	writer = uuid.New()
	other.claim(id, writer)
	other.request(id, writer, turnrecord.SurfaceAnswered, `{"id":"mail","request":"10","text":"Send","data":{"body":"Hi"}}`)
	if pending := st.openRequests(id); len(pending) != 1 || pending[0].ID != "9" {
		t.Fatalf("still to deliver = %+v", pending)
	}
	other.request(id, writer, turnrecord.ApprovalResolved, `{"id":"9","outcome":"selected","option_id":"once"}`)
	if pending := st.openRequests(id); len(pending) != 0 {
		t.Fatalf("still to deliver = %+v", pending)
	}
	if got, err := other.Waited(ctx, id); err != nil || got != waited {
		t.Fatalf("wait after confirmation = %s, %v, want %s", got, err, waited)
	}
	if got := st.turn(id).StatusChangedAt; !got.Equal(resumed) {
		t.Fatalf("retry, handoff or confirmation moved status from %v to %v", resumed, got)
	}
	got := st.record(id)
	if a := got.Requests[1]; !a.Answered() || !a.Resolved || a.Reply != nil || a.Message != nil {
		t.Fatalf("confirmed surface reply = %+v", a)
	}
	if len(got.Items) != 4 || string(got.Items[1].Item) != `{"answer":{"messageId":"m1","parts":[{"text":"once"}]},"answered_by":{"issuer":"issuer","subject":"ada","name":"Ada"},"id":"9","option_id":"once","options":[{"id":"once"}],"outcome":"selected","tool_call":{"n":9007199254740993},"type":"approval"}` ||
		string(got.Items[3].Item) != `{"answer":{"messageId":"m2","parts":[{"text":"Send"}]},"answered_by":{"issuer":"issuer","subject":"ada","name":"Ada"},"request":"10","surface":"mail","text":"Send","type":"answer"}` {
		t.Fatalf("items = %+v", got.Items)
	}
	other.request(id, writer, turnrecord.SurfaceWaiting, `{"id":"mail","request":"11"}`)
	other.request(id, writer, turnrecord.SurfaceCancelled, `{"id":"mail","request":"11"}`)
	if got := st.record(id); !got.Requests[2].Cancelled || !got.Requests[2].Resolved || st.turn(id).WaitingSince != nil {
		t.Fatalf("cancelled surface = %+v", got)
	}
}

// A list tells in short what a turn asks first, and what it asks next once
// that has an answer.
func TestWhatATurnAsks(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.sessionAs(requestOwner)
	id, writer := st.running(session).ID, uuid.New()
	st.claim(id, writer)
	asks := func(when string, want *store.Asked) {
		t.Helper()
		last, err := st.LastTurns(ctx, []uuid.UUID{session})
		if err != nil {
			t.Fatal(err)
		}
		if got := last[session].Asked; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: asks %+v, want %+v", when, got, want)
		}
	}
	asks("before it asked", nil)
	// PostgreSQL has no NUL in a text, and the title is of any length.
	st.request(id, writer, turnrecord.ApprovalRequested,
		`{"id":"1","tool_call":{"kind":"exe\u0000cute","title":"`+strings.Repeat("새", 300)+`","input":{"description":"Count the birds"}},"options":[{"id":"once"}]}`)
	first := &store.Asked{ToolKind: "execute", Title: strings.Repeat("새", 200), Description: "Count the birds"}
	asks("an approval", first)
	st.request(id, writer,
		turnrecord.SurfaceUpdate, `{"id":"mail","message":{"version":"1.0"}}`,
		turnrecord.SurfaceWaiting, `{"id":"mail","request":"2"}`)
	asks("another request", first)
	// An older release saves a request without what it asks in short.
	storetest.Exec(t, st.database, "update turn_requests set tool_kind = null, title = null, description = null")
	asks("an approval of an older release", &store.Asked{})
	if _, _, err := st.AnswerTurnRequest(ctx, id, "1", namedChoice("m1")); err != nil {
		t.Fatal(err)
	}
	asks("the first answered", &store.Asked{Surface: true})
	reply := turnrecord.Answer{Message: json.RawMessage(`{"messageId":"m2"}`), Reply: json.RawMessage(`{"text":"Send"}`), By: namedChoice("m1").By}
	if _, _, err := st.AnswerTurnRequest(ctx, id, "2", reply); err != nil {
		t.Fatal(err)
	}
	asks("both answered", nil)
}

func TestTurnRequestRetries(t *testing.T) {
	t.Parallel()
	st := open(t)
	id, writer := st.running(st.sessionAs(requestOwner)).ID, uuid.New()
	st.claim(id, writer)
	st.request(id, writer, turnrecord.ApprovalRequested, `{"id":"A"}`)
	st.request(id, writer, turnrecord.ApprovalRequested, `{"id":"B"}`)
	if accepted, _, err := st.AnswerTurnRequest(ctx, id, "A", namedChoice("m")); err != nil || accepted != "A" {
		t.Fatalf("answer = %q, %v", accepted, err)
	}
	st.request(id, writer, turnrecord.ApprovalResolved, `{"id":"A","outcome":"selected","option_id":"once"}`)
	before := st.record(id)
	// B is now the oldest unanswered request. The user's display name and
	// JSON formatting can change between attempts.
	retry := namedChoice("m")
	retry.By.Name = "New name"
	retry.Message = json.RawMessage(`{"parts":[{"text":"once"}], "messageId":"\u006d"}`)
	other := st.another()
	if got, err := other.AnsweredRequest(ctx, id, retry.Message, retry.By); err != nil || got != "A" {
		t.Fatalf("lookup after confirmation = %q, %v", got, err)
	}
	if got, _, err := other.AnswerTurnRequest(ctx, id, "B", retry); err != nil || got != "A" {
		t.Fatalf("retry = %q, %v", got, err)
	}
	different := namedChoice("m")
	different.Message = json.RawMessage(`{"messageId":"m","parts":[{"text":"never"}]}`)
	someone := namedChoice("m")
	someone.By.Subject = "bob"
	if _, _, err := other.AnswerTurnRequest(ctx, id, "B", different); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("conflicting message: %v", err)
	}
	if _, _, err := other.AnswerTurnRequest(ctx, id, "B", someone); !errors.Is(err, store.ErrNotOwner) {
		t.Fatalf("different caller: %v", err)
	}
	if got := st.record(id); !reflect.DeepEqual(got, before) || got.Requests[1].Answered() {
		t.Fatalf("retry changed the record: %+v", got)
	}
	if _, _, err := st.AnswerTurnRequest(ctx, id, "B", namedChoice("new")); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentTurnAnswers(t *testing.T) {
	t.Parallel()
	st := open(t)
	id, writer := st.running(st.session()).ID, uuid.New()
	st.claim(id, writer)
	st.request(id, writer, turnrecord.ApprovalRequested, `{"id":"A"}`)
	st.request(id, writer, turnrecord.ApprovalRequested, `{"id":"B"}`)
	peers := st.supervisors(6)
	accepted := make([]string, len(peers))
	// The same unaddressed message arrives at several Supervisors with
	// different views of the oldest request.
	atOnce(len(peers), func(i int) {
		var err error
		accepted[i], _, err = peers[i].AnswerTurnRequest(ctx, id, []string{"A", "B"}[i%2], choice("same"))
		if err != nil {
			t.Error(err)
		}
	})
	for _, got := range accepted {
		if got == "" || got != accepted[0] {
			t.Fatalf("one message answered several requests: %v", accepted)
		}
	}
	left := "A"
	if accepted[0] == "A" {
		left = "B"
	}
	// Distinct messages compete for the last request.
	results := make([]error, len(peers))
	atOnce(len(peers), func(i int) {
		_, _, results[i] = peers[i].AnswerTurnRequest(ctx, id, left, choice(fmt.Sprint(i)))
	})
	won := 0
	for _, err := range results {
		if err == nil {
			won++
		} else if !errors.Is(err, store.ErrChanged) {
			t.Fatal(err)
		}
	}
	if won != 1 || st.turn(id).WaitingSince != nil {
		t.Fatalf("%d answers accepted for the last request", won)
	}
}

func TestTurnRequestStopTime(t *testing.T) {
	t.Parallel()
	for _, cancel := range []bool{false, true} {
		st := open(t)
		id := st.running(st.session()).ID
		cp := st.request(id, st.writer, turnrecord.ApprovalRequested, `{"id":"1"}`)
		storetest.Age(t, st.database, time.Second, id)
		waiting := st.turn(id)
		if cancel {
			if _, _, err := st.CancelTurn(ctx, id, store.Person{}, ""); err != nil {
				t.Fatal(err)
			}
		} else if _, err := st.RequestStop(ctx, cp, store.StopDecision{
			Failure: store.Failure{Reason: store.FailureRunner}, ControlSeq: 1, Deadline: time.Now().Add(time.Minute),
		}); err != nil {
			t.Fatal(err)
		}
		stopping := st.turn(id)
		if !stopping.StatusChangedAt.After(waiting.StatusChangedAt) || stopping.WaitingSince == nil || !stopping.WaitingSince.Equal(*waiting.WaitingSince) {
			t.Fatalf("cancel %t: stopping at %v, waiting since %v", cancel, stopping.StatusChangedAt, waiting.WaitingSince)
		}
		st.request(id, st.writer, turnrecord.ApprovalResolved, `{"id":"1","outcome":"cancelled"}`)
		if settled := st.turn(id); settled.WaitingSince != nil || !settled.StatusChangedAt.Equal(stopping.StatusChangedAt) {
			t.Fatalf("settlement changed stopping status: %+v", settled)
		}
	}
}

func TestTurnRequestCancellation(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.session()
	id, writer := st.running(session).ID, uuid.New()
	st.claim(id, writer)
	st.request(id, writer, turnrecord.ApprovalRequested, `{"id":"1"}`)
	other := st.another()
	var accepted, cancelled error
	atOnce(2, func(i int) {
		if i == 0 {
			_, _, accepted = st.AnswerTurnRequest(ctx, id, "1", choice("m"))
		} else {
			_, _, cancelled = other.CancelTurn(ctx, id, store.Person{}, "")
		}
	})
	if cancelled != nil || accepted != nil && !errors.Is(accepted, store.ErrChanged) {
		t.Fatalf("cancel = %v, answer = %v", cancelled, accepted)
	}
	got := st.record(id)
	if got.Requests[0].Answered() != (accepted == nil) || len(st.openRequests(id)) != 0 {
		t.Fatalf("answer after cancellation = %+v", got.Requests)
	}
	if _, _, err := other.AnswerTurnRequest(ctx, id, "1", choice("late")); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("late answer: %v", err)
	}
	st.request(id, writer, turnrecord.ApprovalResolved, `{"id":"1","outcome":"cancelled"}`)
	if got := st.record(id); !got.Requests[0].Cancelled || st.turn(id).WaitingSince != nil {
		t.Fatalf("cancelled approval = %+v", got)
	}
	// A request already in flight can be recorded but cannot restart the wait.
	st.request(id, writer, turnrecord.ApprovalRequested, `{"id":"2"}`)
	if st.turn(id).WaitingSince != nil || len(st.openRequests(id)) != 0 {
		t.Fatal("a cancelled turn began waiting again")
	}
	st.finishRecord(id, writer, store.Outcome{})
	if _, err := st.EndSession(ctx, session, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteSession(ctx, session); err != nil {
		t.Fatal(err)
	}
	if left := rows(t, st.database, "select request_id from turn_requests"); len(left) != 0 {
		t.Fatalf("orphaned requests = %v", left)
	}
}

func TestTurnRequestRollback(t *testing.T) {
	t.Parallel()
	st := open(t)
	id, writer := st.running(st.session()).ID, uuid.New()
	st.claim(id, writer)
	before := st.request(id, writer, turnrecord.ApprovalRequested, `{"id":"1"}`)
	original := st.record(id)
	// An item failure must roll back acceptance, delivery and the version.
	storetest.Exec(t, st.database, `alter table turn_items add constraint reject_answer check (seq <> 1) not valid`)
	if _, _, err := st.AnswerTurnRequest(ctx, id, "1", choice("m")); err == nil || errors.Is(err, store.ErrChanged) {
		t.Fatalf("answer with rejected item: %v", err)
	}
	if got := st.record(id); !reflect.DeepEqual(got, original) || st.turn(id).WaitingSince == nil {
		t.Fatalf("partially accepted answer: %+v", got)
	}
	// A duplicate request ID must also roll back a new item and cursor.
	item := turnrecord.Item{Seq: 2, Item: original.Items[0].Item}
	duplicate := original.Requests[0]
	duplicate.ItemSeq = 2
	if _, _, err := st.SaveTurnRequest(ctx, writer, before, progress(2, 2, changesOf(item)), duplicate); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("duplicate request: %v", err)
	}
	if got := st.record(id); !reflect.DeepEqual(got, original) {
		t.Fatalf("partially saved request: %+v", got)
	}
}
