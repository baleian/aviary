package storetest

import (
	"encoding/json"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/store"
)

func (suite suite) testConcurrentAnswerApproval(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	dispatch := st.running(st.session())
	if err := st.AddApproval(ctx, dispatch.TurnID, "1", store.AskedApproval, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	supervisors := st.supervisors(8)
	var kept atomic.Int32
	atOnce(len(supervisors), func(i int) {
		answered, err := supervisors[i].AnswerApproval(ctx, dispatch.TurnID, "1", strconv.Itoa(i), uuid.Nil)
		if err != nil {
			t.Error(err)
		}
		if answered {
			kept.Add(1)
		}
	})
	if answers, err := st.Answers(ctx, &dispatch.TurnID); err != nil || len(answers) != 1 || kept.Load() != 1 {
		t.Errorf("%d of 8 concurrent answers accepted, Answers = %v, want one: %v", kept.Load(), answers, err)
	}
}

// WaitedForAnswers counts the time during which at least one of the turn's
// requests waited for an answer, so requests that wait at once count once.
func (suite suite) testWaitedForAnswers(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	turn := st.running(st.session()).TurnID
	waited := func() time.Duration {
		t.Helper()
		waited, err := st.WaitedForAnswers(ctx, turn)
		if err != nil {
			t.Fatal(err)
		}
		return waited
	}
	// about reports whether waited is the hours, give or take how long the
	// test takes.
	about := func(waited time.Duration, hours int) bool {
		want := time.Duration(hours) * time.Hour
		return waited >= want && waited < want+time.Minute
	}
	if waited := waited(); waited != 0 {
		t.Errorf("WaitedForAnswers of a turn that asked nothing = %v, want 0", waited)
	}
	ask := func(id, kind string) {
		t.Helper()
		if err := st.AddApproval(ctx, turn, id, kind, []byte(`{"id": "`+id+`"}`)); err != nil {
			t.Fatal(err)
		}
	}
	answer := func(id string) {
		t.Helper()
		if answered, err := st.AnswerApproval(ctx, turn, id, "once", uuid.Nil); err != nil || !answered {
			t.Fatalf("AnswerApproval(%s) = %t, %v", id, answered, err)
		}
	}
	resolve := func(id string) {
		t.Helper()
		if _, _, resolved, err := st.ResolveApproval(ctx, turn, id, "cancelled"); err != nil || !resolved {
			t.Fatalf("ResolveApproval(%s) = %t, %v", id, resolved, err)
		}
	}
	later := func() { st.database.Age(t, time.Hour, turn) }

	// Requests 1 to 3 wait from 5, 4 and 4 hours ago until 3, 3 and 2 hours
	// ago: the last is a call on a surface, resolved without an answer.
	// Request 4 waits from an hour ago on.
	ask("1", store.AskedApproval)
	later()
	ask("2", store.AskedApproval)
	ask("3", store.AskedSurface)
	later()
	answer("1")
	answer("2")
	later()
	resolve("3")
	later()
	ask("4", store.AskedApproval)
	later()
	if waited := waited(); !about(waited, 4) {
		t.Errorf("WaitedForAnswers = %v, want 4h: 3h of requests 1 to 3 and 1h of request 4", waited)
	}
	// The request that waits goes on.
	later()
	if waited := waited(); !about(waited, 5) {
		t.Errorf("WaitedForAnswers an hour later = %v, want 5h", waited)
	}
	// None waits once the last is resolved.
	resolve("4")
	resolved := waited()
	later()
	if again := waited(); again != resolved {
		t.Errorf("WaitedForAnswers after the last request was resolved = %v and an hour later %v, want no change", resolved, again)
	}
}

func (suite suite) testApprovals(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	dispatch := st.running(st.session())
	turn := dispatch.TurnID
	waiting := func() []json.RawMessage {
		t.Helper()
		requests, err := st.WaitingApprovals(ctx, turn)
		if err != nil {
			t.Fatal(err)
		}
		return requests
	}
	answers := func(of *store.QueuedTurn) []store.Answer {
		t.Helper()
		var answers []store.Answer
		var err error
		if of == nil {
			answers, err = st.Answers(ctx, nil)
		} else {
			answers, err = st.Answers(ctx, &of.TurnID)
		}
		if err != nil {
			t.Fatal(err)
		}
		return answers
	}

	// The input of a tool call may contain U+0000, which a database may be
	// unable to store.
	const first, second = `{"id": "1", "note": "a\u0000b"}`, `{"id": "2"}`
	if err := st.AddApproval(ctx, turn, "1", store.AskedApproval, []byte(first)); err != nil {
		t.Fatal(err)
	}
	if err := st.AddApproval(ctx, turn, "2", store.AskedApproval, []byte(second)); err != nil {
		t.Fatal(err)
	}
	// A Supervisor that takes the turn over reads the request again.
	if err := st.AddApproval(ctx, turn, "1", store.AskedApproval, []byte(`{"id": "another"}`)); err != nil {
		t.Fatal(err)
	}
	if waiting := waiting(); !keepsAll(t, waiting, first, second) {
		t.Errorf("WaitingApprovals = %s, want requests 1 and 2", waiting)
	}
	asked, err := st.Approval(ctx, turn, "1")
	if err != nil || !keeps(t, asked.Request, first) || asked.Answered || asked.Resolved {
		t.Errorf("waiting request = %+v: %v", asked, err)
	}
	// A request is as old as when it was first stored.
	if next, err := st.Approval(ctx, turn, "2"); err != nil || asked.RequestedAt.IsZero() || next.RequestedAt.Before(asked.RequestedAt) {
		t.Errorf("requests 1 and 2 were stored at %v and %v: %v", asked.RequestedAt, next.RequestedAt, err)
	}
	if _, err := st.Approval(ctx, turn, "3"); err != store.ErrNotFound {
		t.Errorf("Approval of an unreported request = %v, want ErrNotFound", err)
	}
	if err := st.AddApproval(ctx, uuid.New(), "1", store.AskedApproval, []byte(`{}`)); err == nil {
		t.Error("AddApproval succeeded for a nonexistent turn")
	}

	// The first answer stands, and records the user who gave it.
	user, err := st.UserOf(ctx, "subject-a", "alice@example.com", "Alice")
	if err != nil {
		t.Fatal(err)
	}
	if asked, err := st.Approval(ctx, turn, "1"); err != nil || asked.Answered || asked.AnsweredBy != uuid.Nil {
		t.Errorf("unanswered request = %+v: %v", asked, err)
	}
	if answered, err := st.AnswerApproval(ctx, turn, "1", "once", user.ID); err != nil || !answered {
		t.Fatalf("AnswerApproval = %t, want true: %v", answered, err)
	}
	if answered, err := st.AnswerApproval(ctx, turn, "1", "never", uuid.Nil); err != nil || answered {
		t.Errorf("second AnswerApproval = %t, want false: %v", answered, err)
	}
	if answered, err := st.AnswerApproval(ctx, turn, "3", "once", uuid.Nil); err != nil || answered {
		t.Errorf("AnswerApproval of a nonexistent request = %t, want false: %v", answered, err)
	}
	if asked, err := st.Approval(ctx, turn, "1"); err != nil || !asked.Answered || asked.Resolved || asked.AnsweredBy != user.ID {
		t.Errorf("request answered by %s = %+v: %v", user.ID, asked, err)
	}
	// An answered request no longer waits, and its answer is pending delivery.
	if waiting := waiting(); !keepsAll(t, waiting, second) {
		t.Errorf("WaitingApprovals after an answer = %s, want request 2", waiting)
	}
	other := st.running(st.session())
	on := []store.Answer{{TurnID: turn, ID: "1", Kind: store.AskedApproval, OptionID: "once"}}
	if all, mine, others := answers(nil), answers(&dispatch), answers(&other); !slices.Equal(all, on) || !slices.Equal(mine, on) || len(others) != 0 {
		t.Errorf("Answers = %v, for the turn %v, for another turn %v", all, mine, others)
	}

	// The harness receives the answer. Resolving again changes nothing.
	resolved, waited, once, err := st.ResolveApproval(ctx, turn, "1", "selected")
	if err != nil || !once || waited < 0 || waited > time.Minute || !keeps(t, resolved.Request, first) {
		t.Fatalf("ResolveApproval = %s, waited %s, first %t: %v", resolved.Request, waited, once, err)
	}
	if _, _, once, err := st.ResolveApproval(ctx, turn, "1", "cancelled"); err != nil || once {
		t.Errorf("request resolved twice: %v", err)
	}
	if _, _, once, err := st.ResolveApproval(ctx, turn, "3", "selected"); err != nil || once {
		t.Errorf("nonexistent request resolved: %v", err)
	}
	if asked, err := st.Approval(ctx, turn, "1"); err != nil || !asked.Resolved {
		t.Errorf("resolved request = %+v: %v", asked, err)
	}
	if answers := answers(nil); len(answers) != 0 {
		t.Errorf("Answers after ResolveApproval = %v, want none", answers)
	}
	// A resolved request takes no answer.
	if _, _, _, err := st.ResolveApproval(ctx, turn, "2", "cancelled"); err != nil {
		t.Fatal(err)
	}
	if answered, err := st.AnswerApproval(ctx, turn, "2", "once", uuid.Nil); err != nil || answered {
		t.Errorf("AnswerApproval of a resolved request = %t, want false: %v", answered, err)
	}

	// Nor does a request of an ended turn, and the turn's undelivered answers
	// are no longer listed.
	if err := st.AddApproval(ctx, other.TurnID, "1", store.AskedApproval, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if err := st.AddApproval(ctx, other.TurnID, "2", store.AskedApproval, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if answered, err := st.AnswerApproval(ctx, other.TurnID, "1", "once", uuid.Nil); err != nil || !answered {
		t.Fatalf("AnswerApproval for the other turn = %t, want true: %v", answered, err)
	}
	st.end(other.TurnID, false, store.Failure{Reason: store.FailureSandboxLost})
	if answered, err := st.AnswerApproval(ctx, other.TurnID, "2", "once", uuid.Nil); err != nil || answered {
		t.Errorf("AnswerApproval for an ended turn = %t, want false: %v", answered, err)
	}
	if answers := answers(nil); len(answers) != 0 {
		t.Errorf("Answers after the turn ended = %v, want none", answers)
	}
}

// The agent's call that waits on a surface is a request of the turn, which a
// person answers with what they said there.
func (suite suite) testSurfaces(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	dispatch := st.running(st.session())
	turn := dispatch.TurnID
	waiting := func() []string {
		t.Helper()
		surfaces, err := st.WaitingSurfaces(ctx, turn)
		if err != nil {
			t.Fatal(err)
		}
		return surfaces
	}
	if surfaces := waiting(); surfaces == nil || len(surfaces) != 0 {
		t.Errorf("WaitingSurfaces of a turn that waits on none = %#v, want []", surfaces)
	}
	if _, _, err := st.AnswerSurface(ctx, turn, "mail", []byte(`{"text": "Send"}`), uuid.Nil); err != store.ErrNotFound {
		t.Errorf("AnswerSurface of a surface that no call waited on = %v, want ErrNotFound", err)
	}
	for _, call := range [][2]string{{"1", "figures"}, {"2", "mail"}} {
		request := `{"id": "` + call[1] + `", "request": "` + call[0] + `"}`
		if err := st.AddApproval(ctx, turn, call[0], store.AskedSurface, []byte(request)); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.AddApproval(ctx, turn, "3", store.AskedApproval, []byte(`{"id": "3"}`)); err != nil {
		t.Fatal(err)
	}
	// Approval requests and surfaces wait apart.
	if surfaces := waiting(); !slices.Equal(surfaces, []string{"figures", "mail"}) {
		t.Errorf("WaitingSurfaces = %v, want figures and mail", surfaces)
	}
	if requests, err := st.WaitingApprovals(ctx, turn); err != nil || !keepsAll(t, requests, `{"id": "3"}`) {
		t.Errorf("WaitingApprovals = %s, want request 3: %v", requests, err)
	}

	// The first answer stands, and records the user who gave it.
	user, err := st.UserOf(ctx, "subject-a", "alice@example.com", "Alice")
	if err != nil {
		t.Fatal(err)
	}
	const said = `{"text": "Send", "action": {"name": "send", "context": {"to": "kim@example.com"}}, "data": {"note": "a\u0000b"}}`
	if id, answered, err := st.AnswerSurface(ctx, turn, "mail", []byte(said), user.ID); err != nil || !answered || id != "2" {
		t.Fatalf("AnswerSurface = %q, %t, want 2, true: %v", id, answered, err)
	}
	if id, answered, err := st.AnswerSurface(ctx, turn, "mail", []byte(`{"text": "No"}`), uuid.Nil); err != nil || answered || id != "2" {
		t.Errorf("second AnswerSurface = %q, %t, want 2, false: %v", id, answered, err)
	}
	if asked, err := st.Approval(ctx, turn, "2"); err != nil || !asked.Answered || asked.AnsweredBy != user.ID {
		t.Errorf("answered call = %+v: %v", asked, err)
	}
	if surfaces := waiting(); !slices.Equal(surfaces, []string{"figures"}) {
		t.Errorf("WaitingSurfaces after an answer = %v, want figures", surfaces)
	}
	answers, err := st.Answers(ctx, &turn)
	if err != nil || len(answers) != 1 || answers[0].Kind != store.AskedSurface || answers[0].ID != "2" ||
		answers[0].OptionID != "" || !keeps(t, json.RawMessage(answers[0].Said), said) {
		t.Fatalf("Answers = %+v, want the answer on mail: %v", answers, err)
	}

	// The harness has the answer, and the agent waits on the surface again.
	if _, _, first, err := st.ResolveApproval(ctx, turn, "2", "answered"); err != nil || !first {
		t.Fatalf("ResolveApproval = %t: %v", first, err)
	}
	if _, answered, err := st.AnswerSurface(ctx, turn, "mail", []byte(`{"text": "Late"}`), uuid.Nil); err != nil || answered {
		t.Errorf("AnswerSurface of a resolved call = %t, want false: %v", answered, err)
	}
	if err := st.AddApproval(ctx, turn, "4", store.AskedSurface, []byte(`{"id": "mail", "request": "4"}`)); err != nil {
		t.Fatal(err)
	}
	if id, answered, err := st.AnswerSurface(ctx, turn, "mail", []byte(`{"text": "Shorter"}`), uuid.Nil); err != nil || !answered || id != "4" {
		t.Errorf("AnswerSurface of the next call = %q, %t, want 4, true: %v", id, answered, err)
	}

	// A call of an ended turn takes no answer.
	st.end(turn, false, store.Failure{Reason: store.FailureSandboxLost})
	if _, answered, err := st.AnswerSurface(ctx, turn, "figures", []byte(`{"text": "Ok"}`), uuid.Nil); err != nil || answered {
		t.Errorf("AnswerSurface for an ended turn = %t, want false: %v", answered, err)
	}
}

// The requests of a turn that wait for a person are listed oldest first, of
// either kind, until they are answered or resolved.
func (suite suite) testWaiting(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	turn := st.running(st.session()).TurnID
	waiting := func() []store.Approval {
		t.Helper()
		waiting, err := st.Waiting(ctx, turn)
		if err != nil {
			t.Fatal(err)
		}
		return waiting
	}
	named := func(requests []store.Approval) []string {
		named := []string{}
		for _, request := range requests {
			named = append(named, request.Kind+" "+request.ID)
		}
		return named
	}
	if none := waiting(); len(none) != 0 {
		t.Errorf("a turn without requests has the waiting requests %+v", none)
	}
	for _, request := range []struct{ id, kind, request string }{
		{"1", store.AskedApproval, `{"id": "1"}`},
		{"2", store.AskedSurface, `{"id": "mail", "request": "2"}`},
		{"3", store.AskedApproval, `{"id": "3"}`},
	} {
		if err := st.AddApproval(ctx, turn, request.id, request.kind, []byte(request.request)); err != nil {
			t.Fatal(err)
		}
	}
	all := waiting()
	if want := []string{"approval 1", "surface 2", "approval 3"}; !slices.Equal(named(all), want) {
		t.Fatalf("waiting requests = %v, want %v", named(all), want)
	}
	if !keeps(t, all[1].Request, `{"id": "mail", "request": "2"}`) || all[0].RequestedAt.IsZero() ||
		all[1].RequestedAt.Before(all[0].RequestedAt) || all[2].RequestedAt.Before(all[1].RequestedAt) || all[0].Answered || all[0].Resolved {
		t.Errorf("waiting requests = %+v", all)
	}

	// An answer, or an end without one, ends the wait.
	if answered, err := st.AnswerApproval(ctx, turn, "1", "once", uuid.Nil); err != nil || !answered {
		t.Fatalf("AnswerApproval = %v, %v", answered, err)
	}
	if _, _, _, err := st.ResolveApproval(ctx, turn, "3", "cancelled"); err != nil {
		t.Fatal(err)
	}
	if left, want := named(waiting()), []string{"surface 2"}; !slices.Equal(left, want) {
		t.Errorf("waiting requests after an answer and a cancellation = %v, want %v", left, want)
	}
	if _, answered, err := st.AnswerSurface(ctx, turn, "mail", []byte(`{"text": "Send it"}`), uuid.Nil); err != nil || !answered {
		t.Fatalf("AnswerSurface = %v, %v", answered, err)
	}
	if left := waiting(); len(left) != 0 {
		t.Errorf("waiting requests after the last answer = %+v", left)
	}
	if other, err := st.Waiting(ctx, uuid.New()); err != nil || len(other) != 0 {
		t.Errorf("waiting requests of a turn that does not exist = %+v, %v", other, err)
	}
}
