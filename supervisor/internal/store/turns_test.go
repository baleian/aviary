package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

func TestCreateTurn(t *testing.T) {
	t.Parallel()
	st := open(t)
	session, first := st.begin("opencode")
	id := uuid.New()
	bob := store.Person{Issuer: "https://idp.example.com", Subject: "bob"}
	// The session's first turn has not ended.
	second, queued, err := st.CreateTurn(ctx, id, session, nil, bob, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if second.ID != id || second.Seq != first.Seq+1 || second.State != store.TurnQueued || second.EndedAt != nil || second.Sender != bob || queued != 2 {
		t.Errorf("second turn = %+v, queued = %d", second, queued)
	}
	if kept := st.turn(id); kept.ID != id || kept.SessionID != session || kept.Sender != bob {
		t.Errorf("Turn = %+v", kept)
	}
	if _, _, err := st.CreateTurn(ctx, uuid.New(), uuid.New(), nil, store.Person{}, "", 0); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("CreateTurn in no session: %v, want ErrNotFound", err)
	}
	if _, err := st.Turn(ctx, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Turn of none: %v, want ErrNotFound", err)
	}
}

// The messages that reach a session at the same time are all accepted, and
// numbered one after another.
func TestConcurrentCreateTurn(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.session()
	supervisors := st.supervisors(8)
	numbers := make([]int, len(supervisors))
	atOnce(len(supervisors), func(i int) {
		turn, _, err := supervisors[i].CreateTurn(ctx, uuid.New(), session, nil, store.Person{}, "", 0)
		if err != nil {
			t.Error(err)
		}
		numbers[i] = turn.Seq
	})
	slices.Sort(numbers)
	if want := []int{2, 3, 4, 5, 6, 7, 8, 9}; !slices.Equal(numbers, want) {
		t.Errorf("the numbers of the concurrent turns = %v, want %v", numbers, want)
	}
}

// A session runs one turn at a time: a turn leaves the queue once the turns
// before it in its session have ended, in their order.
func TestTurnsOfASessionTakeTurns(t *testing.T) {
	t.Parallel()
	st := open(t)
	session, first := st.begin("opencode")
	second, third := st.queue(session), st.queue(session)
	next := func() []uuid.UUID {
		t.Helper()
		queued, err := st.NextTurns(ctx, 10)
		if err != nil {
			t.Fatal(err)
		}
		var ids []uuid.UUID
		for _, turn := range queued {
			ids = append(ids, turn.TurnID)
		}
		return ids
	}
	if ids := next(); !slices.Equal(ids, []uuid.UUID{first.ID}) {
		t.Errorf("NextTurns = %v, want only the first turn %s", ids, first.ID)
	}
	st.dispatch()
	if ids := next(); len(ids) != 0 {
		t.Errorf("NextTurns while the first turn runs = %v, want none", ids)
	}
	if _, err := st.DispatchTurn(ctx, third.ID); err == nil {
		t.Error("DispatchTurn dispatched a second turn of a session")
	}
	// A turn that is cancelled in the queue holds up none.
	if _, _, err := st.CancelTurn(ctx, second.ID, store.Person{}, ""); err != nil {
		t.Fatal(err)
	}
	if ids := next(); len(ids) != 0 {
		t.Errorf("NextTurns while the first turn runs = %v, want none", ids)
	}
	st.end(first.ID, store.Outcome{StopReason: "end_turn"})
	if ids := next(); !slices.Equal(ids, []uuid.UUID{third.ID}) {
		t.Errorf("NextTurns after the first turn ended = %v, want the third turn %s", ids, third.ID)
	}
}

// The queue limit holds when messages arrive at several Supervisors at once.
func TestQueueLimit(t *testing.T) {
	t.Parallel()
	st := open(t)
	const limit = 3
	sessions := make([]uuid.UUID, 8)
	for i := range sessions {
		sessions[i] = st.session()
	}
	supervisors := st.supervisors(len(sessions))
	var accepted atomic.Int32
	atOnce(len(sessions), func(i int) {
		switch _, queued, err := supervisors[i].CreateTurn(ctx, uuid.New(), sessions[i], nil, store.Person{}, "", limit); {
		case err == nil:
			accepted.Add(1)
			if queued < 1 || queued > limit {
				t.Errorf("queued = %d, want between 1 and %d", queued, limit)
			}
		case !errors.Is(err, store.ErrQueueFull):
			t.Error(err)
		}
	})
	if accepted.Load() != limit {
		t.Errorf("%d of 8 concurrent messages were accepted, want %d", accepted.Load(), limit)
	}
	// A turn that leaves the queue makes room for another.
	st.dispatch()
	if _, _, err := st.CreateTurn(ctx, uuid.New(), st.session(), nil, store.Person{}, "", limit); err != nil {
		t.Errorf("CreateTurn after a turn left the queue: %v", err)
	}
	if _, _, err := st.CreateTurn(ctx, uuid.New(), st.session(), nil, store.Person{}, "", limit); !errors.Is(err, store.ErrQueueFull) {
		t.Errorf("CreateTurn into a full queue: %v, want ErrQueueFull", err)
	}
}

func TestNextTurns(t *testing.T) {
	t.Parallel()
	st := open(t)
	first, _ := st.begin("codex")
	st.sandbox(first, "one", store.SandboxAwake)
	second, _ := st.begin("opencode")
	next, err := st.NextTurns(ctx, 10)
	if err != nil || len(next) != 2 {
		t.Fatalf("NextTurns = %+v, %v, want the two queued turns", next, err)
	}
	if next[0].SessionID != first || next[0].Harness != "codex" || next[0].Sandbox != "one" ||
		next[0].SandboxState != store.SandboxAwake || next[0].Waited < 0 {
		t.Errorf("the oldest = %+v, want the first session's, with its sandbox", next[0])
	}
	if next[1].SessionID != second || next[1].Harness != "opencode" || next[1].Sandbox != "" || next[1].SandboxState != "" {
		t.Errorf("the next = %+v, want the second session's, without a sandbox", next[1])
	}
	if one, err := st.NextTurns(ctx, 1); err != nil || len(one) != 1 || one[0].TurnID != next[0].TurnID {
		t.Errorf("NextTurns up to 1 = %+v, %v, want the oldest", one, err)
	}
}

// Of the Supervisors that dispatch a turn at the same time, one does. A turn
// that is cancelled at the same time is either dispatched and asked to stop,
// or ends in the queue.
func TestConcurrentDispatchTurn(t *testing.T) {
	t.Parallel()
	st := open(t)
	_, turn := st.begin("opencode")
	supervisors := st.supervisors(8)
	var dispatched atomic.Int32
	atOnce(len(supervisors), func(i int) {
		if i == 0 {
			if _, _, err := supervisors[i].CancelTurn(ctx, turn.ID, store.Person{}, ""); err != nil {
				t.Error(err)
			}
			return
		}
		switch taken, err := supervisors[i].DispatchTurn(ctx, turn.ID); {
		case err != nil:
			t.Error(err)
		case taken:
			dispatched.Add(1)
		}
	})
	kept := st.turn(turn.ID)
	switch dispatched.Load() {
	case 0:
		if kept.State != store.TurnCancelled || kept.EndedAt == nil {
			t.Errorf("turn = %+v, want cancelled in the queue", kept)
		}
	case 1:
		if kept.State != store.TurnDispatching || kept.EndedAt != nil || kept.CancelRequestedAt == nil {
			t.Errorf("turn = %+v, want dispatched and asked to stop", kept)
		}
	default:
		t.Errorf("%d Supervisors dispatched the turn, want at most 1", dispatched.Load())
	}
}

func TestFollowTurn(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent, err := st.CreateAgent(ctx, store.Agent{
		Name: "an agent", Harness: "codex", Instructions: "Be brief.", Provider: st.provider().ID, Model: "a-model",
	})
	if err != nil {
		t.Fatal(err)
	}
	message := json.RawMessage(`{"messageId": "m-1", "parts": [{"text": "hello,\nagent"}], "role": "ROLE_USER"}`)
	session, turn, _, err := st.CreateSession(ctx, agent.ID, uuid.New(), message, 0, nil, store.Person{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.FollowTurn(ctx, turn.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("FollowTurn of a queued turn: %v, want ErrNotFound", err)
	}
	st.sandbox(session.ID, "one", store.SandboxAwake)
	st.dispatch()
	followed, err := st.FollowTurn(ctx, turn.ID)
	if err != nil {
		t.Fatal(err)
	}
	if followed.ID != turn.ID || followed.State != store.TurnRunning || followed.AgentID != agent.ID ||
		followed.Harness != "codex" || followed.Instructions != "Be brief." || followed.Model != "a-model" ||
		followed.Sandbox != "one" || followed.SandboxState != store.SandboxAwake || followed.Dispatched < 0 {
		t.Errorf("followed = %+v", followed)
	}
	var kept struct {
		MessageID string `json:"messageId"`
		Parts     []struct{ Text string }
	}
	if err := json.Unmarshal(followed.Message, &kept); err != nil || kept.MessageID != "m-1" || len(kept.Parts) != 1 || kept.Parts[0].Text != "hello,\nagent" {
		t.Errorf("the message of the followed turn = %s, %v", followed.Message, err)
	}
	// Another Supervisor that takes the turn over follows it too.
	if again, err := st.another().FollowTurn(ctx, turn.ID); err != nil || again.State != store.TurnRunning {
		t.Errorf("second FollowTurn = %+v, %v", again, err)
	}
	st.end(turn.ID, store.Outcome{StopReason: "end_turn"})
	if _, err := st.FollowTurn(ctx, turn.ID); !errors.Is(err, store.ErrTurnEnded) {
		t.Errorf("FollowTurn of an ended turn: %v, want ErrTurnEnded", err)
	}
	if _, err := st.FollowTurn(ctx, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("FollowTurn of none: %v, want ErrNotFound", err)
	}
}

// A turn whose message the store does not have is followed without it.
func TestFollowTurnWithoutItsMessage(t *testing.T) {
	t.Parallel()
	st := open(t)
	session, turn := st.begin("opencode")
	storetest.Exec(t, st.database, "delete from turn_messages where turn_id = $1", turn.ID)
	st.sandbox(session, "one", store.SandboxAwake)
	st.dispatch()
	if followed, err := st.FollowTurn(ctx, turn.ID); err != nil || followed.Message != nil {
		t.Errorf("followed = %+v, %v, want no message", followed, err)
	}
}

// The record of an ended turn is written once, with its items in order. The
// ended turns whose records are not written are listed, the earliest ended
// first.
func TestRecordTurn(t *testing.T) {
	t.Parallel()
	st := open(t)
	session, turn := st.begin("opencode")
	st.dispatch()
	if _, err := st.FollowTurn(ctx, turn.ID); err != nil {
		t.Fatal(err)
	}
	items := []json.RawMessage{
		json.RawMessage(`{"type": "thought", "text": "Greet back."}`),
		json.RawMessage(`{"type": "message", "text": "Hi!"}`),
	}
	if recorded, err := st.RecordTurn(ctx, turn.ID, items, false); err != nil || recorded {
		t.Errorf("RecordTurn of a running turn = %t, %v, want nothing written", recorded, err)
	}
	st.end(turn.ID, store.Outcome{StopReason: "end_turn"})
	other := st.running(session)
	st.end(other.ID, store.Outcome{Failure: store.Failure{Reason: store.FailureHarness}})
	unrecorded, err := st.UnrecordedTurns(ctx, time.Now().Add(time.Minute), 10)
	if err != nil || len(unrecorded) != 2 || unrecorded[0] != (store.UnrecordedTurn{ID: turn.ID, Started: false}) || unrecorded[1].ID != other.ID {
		t.Errorf("UnrecordedTurns = %+v, %v, want both turns, the earliest ended first", unrecorded, err)
	}
	if none, err := st.UnrecordedTurns(ctx, time.Now().Add(-time.Minute), 10); err != nil || len(none) != 0 {
		t.Errorf("UnrecordedTurns that ended a minute ago = %+v, %v, want none", none, err)
	}

	if recorded, err := st.RecordTurn(ctx, turn.ID, items, false); err != nil || !recorded {
		t.Fatalf("RecordTurn = %t, %v", recorded, err)
	}
	if again, err := st.another().RecordTurn(ctx, turn.ID, items[:1], true); err != nil || again {
		t.Errorf("RecordTurn of a recorded turn = %t, %v, want nothing written", again, err)
	}
	written, err := st.TurnItems(ctx, turn.ID)
	if err != nil || len(written) != 2 || !strings.Contains(string(written[0]), "Greet back.") || !strings.Contains(string(written[1]), "Hi!") {
		t.Errorf("TurnItems = %s, %v", written, err)
	}
	if read := st.turn(turn.ID); read.RecordedAt == nil || read.RecordIncomplete {
		t.Errorf("the recorded turn = %+v", read)
	}
	if recorded, err := st.RecordTurn(ctx, other.ID, nil, true); err != nil || !recorded {
		t.Fatalf("RecordTurn without items = %t, %v", recorded, err)
	}
	if read := st.turn(other.ID); read.RecordedAt == nil || !read.RecordIncomplete {
		t.Errorf("the turn recorded as incomplete = %+v", read)
	}
	if unrecorded, err := st.UnrecordedTurns(ctx, time.Now().Add(time.Minute), 10); err != nil || len(unrecorded) != 0 {
		t.Errorf("UnrecordedTurns after both were written = %+v, %v", unrecorded, err)
	}
}

// What a tool printed may hold NUL characters, which the record leaves out.
func TestRecordTurnWithNUL(t *testing.T) {
	t.Parallel()
	st := open(t)
	_, turn := st.begin("opencode")
	st.dispatch()
	if _, err := st.FollowTurn(ctx, turn.ID); err != nil {
		t.Fatal(err)
	}
	st.end(turn.ID, store.Outcome{StopReason: "end_turn"})
	items := []json.RawMessage{
		json.RawMessage(`{"type": "tool_call", "output": "<\u0000h\u0000t\u0000m\u0000l\u0000>\u0000", "\u0000": "\\u0000"}`),
	}
	if recorded, err := st.RecordTurn(ctx, turn.ID, items, false); err != nil || !recorded {
		t.Fatalf("RecordTurn = %t, %v", recorded, err)
	}
	written, err := st.TurnItems(ctx, turn.ID)
	if err != nil || len(written) != 1 {
		t.Fatalf("TurnItems = %s, %v", written, err)
	}
	var item map[string]string
	if err := json.Unmarshal(written[0], &item); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"type": "tool_call", "output": "<html>", "": `\u0000`}
	if !maps.Equal(item, want) {
		t.Errorf("item = %q, want %q", item, want)
	}
}

// The messages and the items of many turns are read at once, by turn.
func TestMessagesAndItemsOfTurns(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.session()
	said := json.RawMessage(`{"role": "user", "parts": [{"text": "hello"}]}`)
	first, _, err := st.CreateTurn(ctx, uuid.New(), session, said, store.Person{}, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	st.dispatch()
	if _, err := st.FollowTurn(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	st.end(first.ID, store.Outcome{Failure: store.Failure{Reason: store.FailureHarness}})
	items := []json.RawMessage{json.RawMessage(`{"type": "thought", "text": "Greet back."}`), json.RawMessage(`{"type": "message", "text": "Hi!"}`)}
	if _, err := st.RecordTurn(ctx, first.ID, items, false); err != nil {
		t.Fatal(err)
	}
	second := st.queue(session)
	ids := []uuid.UUID{first.ID, second.ID}

	messages, err := st.MessagesOf(ctx, ids)
	if err != nil || len(messages) != 1 || !sameJSON(messages[first.ID], said) {
		t.Errorf("MessagesOf = %s, %v, want the first turn's message only", messages, err)
	}
	read, err := st.ItemsOf(ctx, ids)
	if err != nil || len(read) != 1 || len(read[first.ID]) != 2 || !sameJSON(read[first.ID][0], items[0]) || !sameJSON(read[first.ID][1], items[1]) {
		t.Errorf("ItemsOf = %s, %v, want the first turn's items in order", read, err)
	}
}

// sameJSON reports whether the two JSON values are equal, whatever the order
// of their objects' fields.
func sameJSON(a, b json.RawMessage) bool {
	var decodedA, decodedB any
	return json.Unmarshal(a, &decodedA) == nil && json.Unmarshal(b, &decodedB) == nil && reflect.DeepEqual(decodedA, decodedB)
}

// The store records which turns of a session the agent no longer remembers,
// as the runner tells when a turn starts: those that its harness had after
// the turn that it remembers, and the part of a left turn after the approval
// request that it waited for.
func TestForget(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.session()
	// ran runs the session's next turn to its end: as it starts, its harness
	// has the message, unless it is told not to.
	ran := func(started bool) store.Turn {
		t.Helper()
		turn := st.running(session)
		if started {
			if _, _, err := st.StartTurn(ctx, turn.ID); err != nil {
				t.Fatal(err)
			}
		}
		return st.end(turn.ID, store.Outcome{Failure: store.Failure{Reason: store.FailureHarness}})
	}
	first, second, unstarted, third := ran(true), ran(true), ran(false), ran(true)
	next := st.queue(session)
	forgotten := func() map[uuid.UUID]string {
		t.Helper()
		forgotten := map[uuid.UUID]string{}
		for _, turn := range []store.Turn{first, second, unstarted, third} {
			if read := st.turn(turn.ID); read.ForgottenAt != nil {
				forgotten[turn.ID] = "all"
				if read.ForgottenAfter != nil {
					forgotten[turn.ID] = "after " + *read.ForgottenAfter
				}
			}
		}
		return forgotten
	}

	if err := st.Forget(ctx, next, &store.Remembered{Turn: third.ID}); err != nil || len(forgotten()) != 0 {
		t.Errorf("Forget with the last turn remembered: %v, forgotten %v", err, forgotten())
	}
	if err := st.Forget(ctx, next, &store.Remembered{Turn: uuid.New()}); err != nil || len(forgotten()) != 0 {
		t.Errorf("Forget with a turn of another session remembered: %v, forgotten %v", err, forgotten())
	}
	if err := st.Forget(ctx, next, &store.Remembered{Turn: first.ID, Left: true, Waiting: "2"}); err != nil {
		t.Fatal(err)
	}
	want := map[uuid.UUID]string{first.ID: "after 2", second.ID: "all", third.ID: "all"}
	if got := forgotten(); !maps.Equal(got, want) {
		t.Errorf("forgotten after the first turn was left = %v, want %v", got, want)
	}
	// A harness that remembers nothing has forgotten every turn that it had.
	if err := st.Forget(ctx, next, nil); err != nil {
		t.Fatal(err)
	}
	want[first.ID] = "all"
	if got := forgotten(); !maps.Equal(got, want) {
		t.Errorf("forgotten by a harness that remembers nothing = %v, want %v", got, want)
	}
}

// The store keeps each sender's name as the sender's latest message gives
// it.
func TestPeopleNames(t *testing.T) {
	t.Parallel()
	st := open(t)
	ada := store.Person{Issuer: "https://idp.example.com", Subject: "ada"}
	if name, err := st.Name(ctx, ada); err != nil || name != "" {
		t.Errorf("Name of someone unknown = %q, %v", name, err)
	}
	session := st.session()
	for _, each := range []struct{ given, kept string }{{"Ada", "Ada"}, {"", "Ada"}, {"Ada L.", "Ada L."}} {
		turn, _, err := st.CreateTurn(ctx, uuid.New(), session, nil, ada, each.given, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.CancelTurn(ctx, turn.ID, store.Person{}, ""); err != nil {
			t.Fatal(err)
		}
		if name, err := st.Name(ctx, ada); err != nil || name != each.kept {
			t.Errorf("Name after a message named %q = %q, %v, want %q", each.given, name, err, each.kept)
		}
	}
}

func TestStartTurn(t *testing.T) {
	t.Parallel()
	st := open(t)
	turn := st.running(st.session())
	storetest.Age(t, st.database, time.Minute, turn.ID)
	startup, first, err := st.StartTurn(ctx, turn.ID)
	if err != nil || !first || startup < time.Minute {
		t.Errorf("StartTurn = %s, %t, %v, want the time since dispatch", startup, first, err)
	}
	if kept := st.turn(turn.ID); kept.StartedAt == nil {
		t.Error("the turn has no start time")
	}
	if _, first, err := st.another().StartTurn(ctx, turn.ID); err != nil || first {
		t.Errorf("second StartTurn = %t, %v, want no change", first, err)
	}
	if _, first, err := st.StartTurn(ctx, uuid.New()); err != nil || first {
		t.Errorf("StartTurn of none = %t, %v, want no change", first, err)
	}
	if harness, err := st.TurnHarness(ctx, turn.ID); err != nil || harness != "opencode" {
		t.Errorf("TurnHarness = %q, %v", harness, err)
	}
	if _, err := st.TurnHarness(ctx, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("TurnHarness of none: %v, want ErrNotFound", err)
	}
}

func TestEndTurnWithUsage(t *testing.T) {
	t.Parallel()
	st := open(t)
	turn := st.running(st.session())
	usage := store.Usage{TotalTokens: 30, InputTokens: 10, OutputTokens: 20, ThoughtTokens: new(int64(7))}
	ended := st.end(turn.ID, store.Outcome{StopReason: "end_turn", Usage: &usage})
	if ended.State != store.TurnCompleted || ended.StopReason == nil || *ended.StopReason != "end_turn" || !reflect.DeepEqual(ended.Usage, &usage) {
		t.Errorf("ended turn = %+v, usage = %+v", ended, ended.Usage)
	}
	// A later report cannot change the reason or tokens that were counted.
	late := store.Outcome{StopReason: "cancelled", Usage: &store.Usage{TotalTokens: 99}}
	if _, changed, err := st.another().EndTurn(ctx, turn.ID, late); err != nil || changed {
		t.Errorf("late EndTurn = %t, %v", changed, err)
	}
	if kept := st.turn(turn.ID); kept.StopReason == nil || *kept.StopReason != "end_turn" || !reflect.DeepEqual(kept.Usage, &usage) {
		t.Errorf("turn after late report = %+v, usage = %+v", kept, kept.Usage)
	}
	if other := st.end(st.running(st.session()).ID, store.Outcome{StopReason: "end_turn"}); other.Usage != nil {
		t.Errorf("usage of a turn that reported none = %+v", other.Usage)
	}
}

func TestCancelTurn(t *testing.T) {
	t.Parallel()
	st := open(t)
	session, queued := st.begin("opencode")
	cancelled, changed, err := st.CancelTurn(ctx, queued.ID, store.Person{}, "")
	if err != nil || !changed || cancelled.State != store.TurnCancelled || cancelled.EndedAt == nil || cancelled.CancelRequestedAt == nil {
		t.Errorf("CancelTurn of a queued turn = %+v, %t, %v, want it ended as cancelled", cancelled, changed, err)
	}
	if again, changed, err := st.CancelTurn(ctx, queued.ID, store.Person{}, ""); err != nil || changed || again.State != store.TurnCancelled {
		t.Errorf("CancelTurn of an ended turn = %+v, %t, %v, want the turn and no change", again, changed, err)
	}

	running := st.running(session)
	ada := store.Person{Issuer: "https://idp.example.com", Subject: "ada"}
	marked, changed, err := st.CancelTurn(ctx, running.ID, ada, "Ada")
	if err != nil || !changed || marked.State != store.TurnRunning || marked.EndedAt != nil || marked.CancelRequestedAt == nil ||
		marked.CancelledBy != ada {
		t.Errorf("CancelTurn of a running turn = %+v, %t, %v, want it marked only, by ada", marked, changed, err)
	}
	if name, err := st.Name(ctx, ada); err != nil || name != "Ada" {
		t.Errorf("the name of who cancelled = %q, %v, want Ada", name, err)
	}
	// A second request keeps the time and the person of the first.
	bob := store.Person{Issuer: "https://idp.example.com", Subject: "bob"}
	again, changed, err := st.another().CancelTurn(ctx, running.ID, bob, "Bob")
	if err != nil || !changed || !again.CancelRequestedAt.Equal(*marked.CancelRequestedAt) || again.CancelledBy != ada {
		t.Errorf("second CancelTurn = %+v, %t, %v, want the first request's time and person", again, changed, err)
	}
	if _, _, err := st.CancelTurn(ctx, uuid.New(), store.Person{}, ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("CancelTurn of none: %v, want ErrNotFound", err)
	}
}

func TestExpireTurns(t *testing.T) {
	t.Parallel()
	st := open(t)
	_, old := st.begin("opencode")
	_, young := st.begin("opencode")
	_, dispatched := st.begin("opencode")
	if taken, err := st.DispatchTurn(ctx, dispatched.ID); err != nil || !taken {
		t.Fatalf("DispatchTurn = %t, %v", taken, err)
	}
	storetest.Age(t, st.database, time.Hour, old.ID, dispatched.ID)
	expired, err := st.ExpireTurns(ctx, time.Minute)
	if err != nil || len(expired) != 1 || expired[0].ID != old.ID || expired[0].State != store.TurnExpired || expired[0].EndedAt == nil {
		t.Errorf("ExpireTurns = %+v, %v, want only the turn queued for an hour", expired, err)
	}
	if kept := st.turn(young.ID); kept.State != store.TurnQueued {
		t.Errorf("the young turn = %+v, want queued", kept)
	}
	if kept := st.turn(dispatched.ID); kept.State != store.TurnDispatching {
		t.Errorf("the dispatched turn = %+v, want dispatching", kept)
	}

	// A turn behind another of its session waits from the other's end.
	session, ahead := st.begin("opencode")
	behind := st.queue(session)
	if taken, err := st.DispatchTurn(ctx, ahead.ID); err != nil || !taken {
		t.Fatalf("DispatchTurn = %t, %v", taken, err)
	}
	storetest.Age(t, st.database, time.Hour, behind.ID)
	expire := func() []store.Turn {
		t.Helper()
		expired, err := st.ExpireTurns(ctx, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return expired
	}
	if expired := expire(); len(expired) != 0 {
		t.Errorf("ExpireTurns while the turn ahead runs = %+v, want none", expired)
	}
	st.end(ahead.ID, store.Outcome{StopReason: "end_turn"})
	if expired := expire(); len(expired) != 0 {
		t.Errorf("ExpireTurns as the turn ahead has just ended = %+v, want none", expired)
	}
	storetest.Age(t, st.database, time.Hour, ahead.ID)
	if expired := expire(); len(expired) != 1 || expired[0].ID != behind.ID {
		t.Errorf("ExpireTurns an hour after the turn ahead ended = %+v, want the turn behind it", expired)
	}
}

// sameFailure reports whether the failures say the same, with data that is
// the same JSON.
func sameFailure(a, b store.Failure) bool {
	var aData, bData any
	_ = json.Unmarshal(a.Data, &aData)
	_ = json.Unmarshal(b.Data, &bData)
	return a.Reason == b.Reason && a.Message == b.Message && reflect.DeepEqual(aData, bData)
}

func TestEndTurn(t *testing.T) {
	t.Parallel()
	st := open(t)
	lost := store.Failure{
		Reason: store.FailureSandboxLost, Message: "the session's sandbox is gone", Data: json.RawMessage(`{"worker": "gone"}`),
	}
	tests := []struct {
		name      string
		cancelled bool
		outcome   store.Outcome
		state     string
		failure   *store.Failure
	}{
		{name: "succeeded", outcome: store.Outcome{StopReason: "end_turn"}, state: store.TurnCompleted},
		{name: "failed", outcome: store.Outcome{Failure: lost}, state: store.TurnFailed, failure: &lost},
		{name: "cancelled and failed", cancelled: true, outcome: store.Outcome{Failure: lost}, state: store.TurnCancelled},
		{name: "cancelled and stopped by harness", cancelled: true, outcome: store.Outcome{StopReason: "cancelled"}, state: store.TurnCancelled},
		{name: "cancelled before start", cancelled: true, state: store.TurnCancelled},
		{name: "cancelled after harness ended turn", cancelled: true, outcome: store.Outcome{StopReason: "end_turn"}, state: store.TurnCompleted},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			session := st.session()
			turn := st.running(session)
			if test.cancelled {
				if _, _, err := st.CancelTurn(ctx, turn.ID, store.Person{}, ""); err != nil {
					t.Fatal(err)
				}
			}
			ended := st.end(turn.ID, test.outcome)
			if ended.State != test.state || ended.EndedAt == nil {
				t.Errorf("state = %s, want %s", ended.State, test.state)
			}
			if (ended.Failure == nil) != (test.failure == nil) || ended.Failure != nil && !sameFailure(*ended.Failure, *test.failure) {
				t.Errorf("failure = %+v, want %+v", ended.Failure, test.failure)
			}
			// A turn ends once. Later calls change nothing.
			again, changed, err := st.another().EndTurn(ctx, turn.ID, store.Outcome{StopReason: "end_turn"})
			if err != nil || changed || again.ID != uuid.Nil {
				t.Errorf("second EndTurn = %+v, %t, %v", again, changed, err)
			}
			if kept := st.turn(turn.ID); kept.State != ended.State {
				t.Errorf("state after the second EndTurn = %s, want %s", kept.State, ended.State)
			}
			// The session accepts its next message.
			if next := st.queue(session); next.Seq != turn.Seq+1 {
				t.Errorf("next turn Seq = %d, want %d", next.Seq, turn.Seq+1)
			}
			st.dispatch()
		})
	}
	if _, changed, err := st.EndTurn(ctx, uuid.New(), store.Outcome{StopReason: "end_turn"}); err != nil || changed {
		t.Errorf("EndTurn of none = %t, %v, want no change", changed, err)
	}
	// What the harness gave may hold NUL characters, which the turn leaves
	// out.
	nul := store.Failure{Reason: store.FailureHarness, Message: "a\x00b", Data: json.RawMessage(`{"output": "a\u0000b"}`)}
	ended := st.end(st.running(st.session()).ID, store.Outcome{Failure: nul})
	want := store.Failure{Reason: store.FailureHarness, Message: "ab", Data: json.RawMessage(`{"output": "ab"}`)}
	if ended.Failure == nil || !sameFailure(*ended.Failure, want) {
		t.Errorf("failure with NUL characters = %+v, want %+v", ended.Failure, want)
	}
}

// Of the Supervisors that end a turn at the same time, one does.
func TestConcurrentEndTurn(t *testing.T) {
	t.Parallel()
	st := open(t)
	turn := st.running(st.session())
	supervisors := st.supervisors(8)
	winners := make(chan store.Outcome, len(supervisors))
	atOnce(len(supervisors), func(i int) {
		outcome := store.Outcome{Failure: store.Failure{Reason: store.FailureSandboxLost}}
		if i%2 == 0 {
			outcome = store.Outcome{StopReason: "end_turn", Usage: &store.Usage{TotalTokens: int64(i + 1)}}
		}
		_, changed, err := supervisors[i].EndTurn(ctx, turn.ID, outcome)
		if err != nil {
			t.Error(err)
		}
		if changed {
			winners <- outcome
		}
	})
	if len(winners) != 1 {
		t.Fatalf("%d of 8 concurrent EndTurn calls ended the turn, want 1", len(winners))
	}
	winner := <-winners
	kept := st.turn(turn.ID)
	session, err := st.Session(ctx, turn.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if winner.Usage != nil {
		if kept.State != store.TurnCompleted || !reflect.DeepEqual(kept.Usage, winner.Usage) || session.Usage.TotalTokens != winner.Usage.TotalTokens {
			t.Errorf("winner = %+v, turn usage = %+v, session usage = %+v", winner.Usage, kept.Usage, session.Usage)
		}
	} else if kept.State != store.TurnFailed || kept.Usage != nil || session.Usage.TotalTokens != 0 {
		t.Errorf("failed turn = %+v, session usage = %+v", kept, session.Usage)
	}
}

// As a turn with usage ends, its session's usage and its agent's add it up,
// once. A kind that a turn did not report adds nothing, and is nil until a
// turn reports it.
func TestUsage(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent := st.agentOf("opencode")
	// begin returns a new session of the agent, whose first turn runs.
	begin := func() (uuid.UUID, uuid.UUID) {
		t.Helper()
		session, turn, _, err := st.CreateSession(ctx, agent.ID, uuid.New(), nil, 0, nil, store.Person{}, "")
		if err != nil {
			t.Fatal(err)
		}
		st.dispatch()
		if _, err := st.FollowTurn(ctx, turn.ID); err != nil {
			t.Fatal(err)
		}
		return session.ID, turn.ID
	}
	finish := func(turn uuid.UUID, usage *store.Usage) {
		t.Helper()
		st.end(turn, store.Outcome{StopReason: "end_turn", Usage: usage})
	}
	usageOf := func(session uuid.UUID) store.Usage {
		t.Helper()
		read, err := st.Session(ctx, session)
		if err != nil {
			t.Fatal(err)
		}
		return read.Usage
	}

	session, first := begin()
	finish(first, &store.Usage{TotalTokens: 30, InputTokens: 10, OutputTokens: 20, ThoughtTokens: new(int64(3)), CachedReadTokens: new(int64(6))})
	finish(st.running(session).ID, nil)
	finish(st.running(session).ID, &store.Usage{TotalTokens: 5, InputTokens: 4, OutputTokens: 1, CachedReadTokens: new(int64(2))})
	if _, changed, err := st.EndTurn(ctx, first, store.Outcome{Failure: store.Failure{Reason: store.FailureRunner}}); err != nil || changed {
		t.Fatalf("EndTurn of an ended turn = %t, %v", changed, err)
	}
	want := store.Usage{TotalTokens: 35, InputTokens: 14, OutputTokens: 21, ThoughtTokens: new(int64(3)), CachedReadTokens: new(int64(8))}
	if used := usageOf(session); !reflect.DeepEqual(used, want) {
		t.Errorf("the session's usage = %+v, want %+v", used, want)
	}
	other, turn := begin()
	finish(turn, &store.Usage{TotalTokens: 100, InputTokens: 60, OutputTokens: 40, CachedWriteTokens: new(int64(9))})
	want = store.Usage{TotalTokens: 100, InputTokens: 60, OutputTokens: 40, CachedWriteTokens: new(int64(9))}
	if used := usageOf(other); !reflect.DeepEqual(used, want) {
		t.Errorf("the other session's usage = %+v, want %+v", used, want)
	}
	want = store.Usage{
		TotalTokens: 135, InputTokens: 74, OutputTokens: 61,
		ThoughtTokens: new(int64(3)), CachedReadTokens: new(int64(8)), CachedWriteTokens: new(int64(9)),
	}
	if used, err := st.AgentUsage(ctx, agent.ID); err != nil || !reflect.DeepEqual(used, want) {
		t.Errorf("the agent's usage = %+v, %v, want the sum of its sessions'", used, err)
	}
	if none, err := st.AgentUsage(ctx, st.agentOf("opencode").ID); err != nil || !reflect.DeepEqual(none, store.Usage{}) {
		t.Errorf("the usage of an agent without sessions = %+v, %v, want none", none, err)
	}
}

func (st supervisor) wait(id uuid.UUID) store.Wait {
	st.t.Helper()
	wait, err := st.Waiting(ctx, id)
	if err != nil {
		st.t.Fatal(err)
	}
	return wait
}

// The time that a turn waits for people adds up over its waits, and a wait
// that goes on when the turn ends is over.
func TestWaiting(t *testing.T) {
	t.Parallel()
	st := open(t)
	turn := st.running(st.session())
	if waited, err := st.Waited(ctx, turn.ID); err != nil || waited != 0 {
		t.Errorf("Waited before any wait = %s, %v", waited, err)
	}
	if _, waiting, err := st.EndWaiting(ctx, st.wait(turn.ID), "1"); err != nil || waiting {
		t.Errorf("EndWaiting of a turn that does not wait = %t, %v", waiting, err)
	}
	if _, err := st.BeginWaiting(ctx, turn.ID, 2, "1"); err != nil {
		t.Fatal(err)
	}
	since := st.turn(turn.ID).WaitingSince
	if since == nil {
		t.Fatal("the turn does not wait")
	}
	// A wait that has begun keeps its beginning.
	if _, err := st.another().BeginWaiting(ctx, turn.ID, 2, "1"); err != nil {
		t.Fatal(err)
	}
	if kept := st.turn(turn.ID).WaitingSince; kept == nil || !kept.Equal(*since) {
		t.Errorf("WaitingSince after a second BeginWaiting = %v, want %v", kept, since)
	}
	storetest.Age(t, st.database, time.Minute, turn.ID)
	if waited, err := st.Waited(ctx, turn.ID); err != nil || waited < time.Minute {
		t.Errorf("Waited during a wait = %s, %v, want at least a minute", waited, err)
	}
	lasted, waiting, err := st.EndWaiting(ctx, st.wait(turn.ID), "1")
	if err != nil || !waiting || lasted < time.Minute {
		t.Errorf("EndWaiting = %s, %t, %v, want at least a minute", lasted, waiting, err)
	}
	if kept := st.turn(turn.ID); kept.WaitingSince != nil {
		t.Errorf("WaitingSince after the wait = %v", kept.WaitingSince)
	}

	if _, err := st.BeginWaiting(ctx, turn.ID, 5, "2"); err != nil {
		t.Fatal(err)
	}
	storetest.Age(t, st.database, time.Minute, turn.ID)
	if ended := st.end(turn.ID, store.Outcome{Failure: store.Failure{Reason: store.FailureTimedOut}}); ended.WaitingSince != nil {
		t.Errorf("WaitingSince of an ended turn = %v", ended.WaitingSince)
	}
	if waited, err := st.Waited(ctx, turn.ID); err != nil || waited < 2*time.Minute || waited > 3*time.Minute {
		t.Errorf("Waited in all = %s, %v, want the two waits of a minute", waited, err)
	}
	if _, err := st.BeginWaiting(ctx, turn.ID, 5, "2"); err != nil {
		t.Fatal(err)
	}
	if kept := st.turn(turn.ID); kept.WaitingSince != nil {
		t.Error("an ended turn began to wait")
	}
	if _, err := st.Waited(ctx, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Waited of none: %v, want ErrNotFound", err)
	}
}

func TestOnlyTheLatestRequestCanEndAWait(t *testing.T) {
	t.Parallel()
	first := open(t)
	second := first.another()
	turn := first.running(first.session())
	if _, err := first.BeginWaiting(ctx, turn.ID, 2, "a"); err != nil {
		t.Fatal(err)
	}
	storetest.Age(t, first.database, time.Minute, turn.ID)
	since := first.turn(turn.ID).WaitingSince
	if since == nil {
		t.Fatal("the first request did not start a wait")
	}
	if _, err := second.BeginWaiting(ctx, turn.ID, 4, "b"); err != nil {
		t.Fatal(err)
	}
	// The first follower retries the earlier request and acts on its answer.
	if _, err := first.BeginWaiting(ctx, turn.ID, 2, "a"); err != nil {
		t.Fatal(err)
	}
	if _, ended, err := first.EndWaiting(ctx, first.wait(turn.ID), "a"); err != nil || ended {
		t.Fatalf("older request ended the wait = %t, %v", ended, err)
	}
	if kept := second.turn(turn.ID).WaitingSince; kept == nil || !kept.Equal(*since) {
		t.Fatalf("wait began at %v, want %v", kept, since)
	}
	if lasted, ended, err := second.EndWaiting(ctx, second.wait(turn.ID), "b"); err != nil || !ended || lasted < time.Minute {
		t.Fatalf("latest request ended the wait = %s, %t, %v", lasted, ended, err)
	}
	if _, err := first.BeginWaiting(ctx, turn.ID, 4, "b"); err != nil {
		t.Fatal(err)
	}
	if first.turn(turn.ID).WaitingSince != nil {
		t.Error("a repeated request reopened the wait")
	}
	if _, ended, err := first.EndWaiting(ctx, first.wait(turn.ID), "b"); err != nil || ended {
		t.Errorf("repeated answer ended the wait = %t, %v", ended, err)
	}
	if waited, err := first.Waited(ctx, turn.ID); err != nil || waited < time.Minute || waited >= 2*time.Minute {
		t.Errorf("waited = %s, %v, want one minute", waited, err)
	}
}

func TestEndWaitingAfterAnOlderSupervisor(t *testing.T) {
	t.Parallel()
	st := open(t)
	turn := st.running(st.session())
	storetest.Exec(t, st.database, "update turns set waiting_since = now() where id = $1", turn.ID)
	if _, ended, err := st.EndWaiting(ctx, st.wait(turn.ID), "1"); err != nil || !ended {
		t.Errorf("ended wait without a stored request ID = %t, %v", ended, err)
	}
}

func TestRestoringAWaitRequiresTheSameTurnState(t *testing.T) {
	t.Parallel()
	first := open(t)
	second := first.another()
	id := first.running(first.session()).ID
	if began, err := first.BeginWaiting(ctx, id, 2, "a"); err != nil || !began {
		t.Fatalf("began = %t, %v", began, err)
	}
	since := first.turn(id).WaitingSince
	before := first.wait(id)
	if restored, err := second.RestoreWaiting(ctx, second.wait(id), "a"); err != nil || !restored {
		t.Fatalf("restored = %t, %v", restored, err)
	}
	if kept := first.turn(id).WaitingSince; kept == nil || since == nil || !kept.Equal(*since) {
		t.Fatalf("restoring the wait changed its beginning from %v to %v", since, kept)
	}
	if _, ended, err := first.EndWaiting(ctx, before, "a"); err != nil || ended {
		t.Fatalf("a stale answer ended the restored wait = %t, %v", ended, err)
	}
	if _, ended, err := second.EndWaiting(ctx, second.wait(id), "a"); err != nil || !ended {
		t.Fatalf("ended = %t, %v", ended, err)
	}
	if restored, err := first.RestoreWaiting(ctx, before, "a"); err != nil || restored {
		t.Fatalf("a stale replay restored the wait = %t, %v", restored, err)
	}
}

func TestListedTurns(t *testing.T) {
	t.Parallel()
	st := open(t)
	session, first := st.begin("opencode")
	st.end(st.dispatch().TurnID, store.Outcome{StopReason: "end_turn"})
	second := st.queue(session)
	other := st.session()

	turns, err := st.Turns(ctx, session, 100, 10)
	if err != nil || len(turns) != 2 || turns[0].ID != second.ID || turns[1].ID != first.ID {
		t.Errorf("Turns = %+v, %v, want the two, newest first", turns, err)
	}
	if older, err := st.Turns(ctx, session, second.Seq, 10); err != nil || len(older) != 1 || older[0].ID != first.ID {
		t.Errorf("Turns before the second = %+v, %v, want the first", older, err)
	}
	ended := st.turn(first.ID).EndedAt
	if both, err := st.TurnsSince(ctx, session, 100, 10, ended); err != nil || len(both) != 2 {
		t.Errorf("TurnsSince the first ended = %+v, %v, want both", both, err)
	}
	later := second.CreatedAt.Add(time.Hour)
	if open, err := st.TurnsSince(ctx, session, 100, 10, &later); err != nil || len(open) != 1 || open[0].ID != second.ID {
		t.Errorf("TurnsSince a later time = %+v, %v, want the unfinished second", open, err)
	}
	last, err := st.LastTurns(ctx, []uuid.UUID{session, other, uuid.New()})
	if err != nil || len(last) != 2 || last[session].ID != second.ID || last[other].State != store.TurnCancelled {
		t.Errorf("LastTurns = %+v, %v, want the newest turn of each session that has one", last, err)
	}
}

func TestUnfinishedTurns(t *testing.T) {
	t.Parallel()
	st := open(t)
	st.session() // its turn has ended
	st.begin("codex")
	_, dispatched := st.begin("opencode")
	if taken, err := st.DispatchTurn(ctx, dispatched.ID); err != nil || !taken {
		t.Fatalf("DispatchTurn = %t, %v", taken, err)
	}
	_, running := st.begin("opencode")
	if taken, err := st.DispatchTurn(ctx, running.ID); err != nil || !taken {
		t.Fatalf("DispatchTurn = %t, %v", taken, err)
	}
	if _, err := st.FollowTurn(ctx, running.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.StartTurn(ctx, running.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.BeginWaiting(ctx, running.ID, 2, "1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CancelTurn(ctx, dispatched.ID, store.Person{}, ""); err != nil {
		t.Fatal(err)
	}

	unfinished, err := st.UnfinishedTurns(ctx)
	if err != nil || len(unfinished) != 3 {
		t.Fatalf("UnfinishedTurns = %+v, %v, want three", unfinished, err)
	}
	slices.SortFunc(unfinished, func(a, b store.UnfinishedTurn) int { return len(a.State) - len(b.State) })
	if got := unfinished[0]; got.State != store.TurnQueued || got.Harness != "codex" || got.Started || got.Waiting {
		t.Errorf("the queued turn = %+v", got)
	}
	if got := unfinished[1]; got.State != store.TurnRunning || !got.Started || !got.Waiting {
		t.Errorf("the running turn = %+v, want started and waiting", got)
	}
	if got := unfinished[2]; got.State != store.TurnDispatching || got.Started || got.Age < 0 {
		t.Errorf("the dispatching turn = %+v", got)
	}

	following, err := st.DispatchedTurns(ctx)
	if err != nil || len(following) != 2 {
		t.Fatalf("DispatchedTurns = %+v, %v, want the two that left the queue", following, err)
	}
	for _, turn := range following {
		if (turn.ID == dispatched.ID) != (turn.Cancelling > 0) {
			t.Errorf("DispatchedTurns = %+v, want only the cancelled one cancelling", following)
		}
	}
}

// The gateway asks whose requests a sandbox sends: its session's, and those
// of the turn that has left the queue and has not ended. It is given the
// provider and the MCP servers of the running turn's agent only.
func TestOrigins(t *testing.T) {
	t.Parallel()
	st := open(t)
	provider := st.provider()
	var servers []uuid.UUID
	for _, name := range []string{"used", "unused"} {
		server, err := st.CreateMcpServer(ctx, store.McpServer{Name: name, Transport: store.TransportHTTP, URL: "https://" + name + ".example.com"})
		if err != nil {
			t.Fatal(err)
		}
		servers = append(servers, server.ID)
	}
	agent, err := st.CreateAgent(ctx, store.Agent{
		Name: "an agent", Harness: "opencode", Provider: provider.ID, Model: "a-model", McpServers: servers[:1],
	})
	if err != nil {
		t.Fatal(err)
	}
	session, first, _, err := st.CreateSession(ctx, agent.ID, uuid.New(), nil, 0, nil, store.Person{}, "")
	if err != nil {
		t.Fatal(err)
	}
	running := func() error {
		_, _, err := st.RunningProvider(ctx, session.ID)
		if _, other := st.RunningTurn(ctx, session.ID); !errors.Is(other, err) {
			t.Errorf("RunningTurn: %v, but RunningProvider: %v", other, err)
		}
		return err
	}
	if err := running(); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("RunningProvider while the turn is queued: %v, want ErrNotFound", err)
	}
	unknown := store.Origin{SessionID: session.ID, AgentID: agent.ID, Space: "default"}
	if origin, held, err := st.SandboxOrigin(ctx, session.ID); err != nil || origin != unknown || held {
		t.Errorf("SandboxOrigin while the turn is queued = %+v, %t, %v, want %+v", origin, held, err, unknown)
	}
	st.dispatch()
	if err := running(); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("RunningProvider before the turn is followed: %v, want ErrNotFound", err)
	}
	want := store.Origin{TurnID: first.ID, SessionID: session.ID, AgentID: agent.ID, Space: "default"}
	if origin, held, err := st.SandboxOrigin(ctx, session.ID); err != nil || origin != want || held {
		t.Errorf("SandboxOrigin = %+v, %t, %v, want %+v", origin, held, err, want)
	}
	if _, err := st.FollowTurn(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if running, err := st.RunningTurn(ctx, session.ID); err != nil || running != first.ID {
		t.Errorf("RunningTurn = %s, %v, want %s", running, err, first.ID)
	}
	if origin, of, err := st.RunningProvider(ctx, session.ID); err != nil || origin != want || of.ID != provider.ID || of.URL != provider.URL {
		t.Errorf("RunningProvider = %+v, %+v, %v, want %+v and the agent's provider", origin, of, err, want)
	}
	if origin, server, err := st.RunningMcpServer(ctx, session.ID, servers[0]); err != nil || origin != want || server.ID != servers[0] {
		t.Errorf("RunningMcpServer = %+v, %+v, %v, want %+v and the agent's server", origin, server, err, want)
	}
	if _, _, err := st.RunningMcpServer(ctx, session.ID, servers[1]); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("RunningMcpServer of a server that the agent does not use: %v, want ErrNotFound", err)
	}
	// What the session turns on or off counts at once, in the running turn.
	if err := st.SetSessionMcpServer(ctx, session.ID, servers[1], true); err != nil {
		t.Fatal(err)
	}
	if _, server, err := st.RunningMcpServer(ctx, session.ID, servers[1]); err != nil || server.ID != servers[1] {
		t.Errorf("RunningMcpServer of a server that the session turned on = %+v, %v", server, err)
	}
	if err := st.SetSessionMcpServer(ctx, session.ID, servers[0], false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.RunningMcpServer(ctx, session.ID, servers[0]); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("RunningMcpServer of a server that the session turned off: %v, want ErrNotFound", err)
	}
	if err := st.ResetSessionMcpServers(ctx, session.ID); err != nil {
		t.Fatal(err)
	}
	st.end(first.ID, store.Outcome{StopReason: "end_turn"})
	if err := running(); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("RunningProvider after the turn ended: %v, want ErrNotFound", err)
	}
	if _, _, err := st.RunningMcpServer(ctx, session.ID, servers[0]); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("RunningMcpServer after the turn ended: %v, want ErrNotFound", err)
	}
	// Neither a turn that has ended nor a queued one is the sandbox's.
	st.queue(session.ID)
	if origin, _, err := st.SandboxOrigin(ctx, session.ID); err != nil || origin != unknown {
		t.Errorf("SandboxOrigin after the turn ended, with a turn queued = %+v, %v, want %+v", origin, err, unknown)
	}
	if _, _, err := st.SandboxOrigin(ctx, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("SandboxOrigin of no session: %v, want ErrNotFound", err)
	}
}

// A call whose context is done fails without effect.
func TestCancelledContext(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.session()
	done, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := st.CreateTurn(done, uuid.New(), session, nil, store.Person{}, "", 0); err == nil {
		t.Error("CreateTurn with a done context succeeded")
	}
	if turns, err := st.Turns(ctx, session, 100, 10); err != nil || len(turns) != 1 {
		t.Errorf("Turns = %+v, %v, want only the session's first", turns, err)
	}
}
