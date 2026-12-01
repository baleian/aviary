package storetest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/store"
)

var ctx = context.Background()

// supervisor is the Store of one Supervisor in a test, with helpers that fail
// the test on errors.
type supervisor struct {
	store.Store
	t        *testing.T
	database Database
}

// open returns the Store of a Supervisor on a new database.
func (suite suite) open(t *testing.T) supervisor {
	t.Helper()
	database := suite.create(t)
	return supervisor{Store: database.Open(t), t: t, database: database}
}

// another returns the Store of another Supervisor on the same database.
func (s supervisor) another() supervisor {
	s.t.Helper()
	return supervisor{Store: s.database.Open(s.t), t: s.t, database: s.database}
}

// project creates a project with a slug of its own.
func (s supervisor) project() store.Project {
	s.t.Helper()
	project, err := s.CreateProject(ctx, store.Project{Slug: unique("project")})
	if err != nil {
		s.t.Fatal(err)
	}
	return project
}

// session creates a session of a new agent in a new project.
func (s supervisor) session() uuid.UUID {
	s.t.Helper()
	return s.sessionOf("opencode")
}

// sessionOf is like session, with the agent's harness.
func (s supervisor) sessionOf(harness string) uuid.UUID {
	s.t.Helper()
	project := s.project()
	provider, err := s.CreateProvider(ctx, store.Provider{ID: uuid.New(), ProjectID: project.ID, Name: "a provider", URL: "https://api.example.com/v1"})
	if err != nil {
		s.t.Fatal(err)
	}
	agent, err := s.CreateAgent(ctx, project.ID, store.Agent{
		Slug: unique("agent"), Harness: harness, Instructions: "Be brief.",
		Model: store.Model{Provider: provider.ID, Name: "a-model"},
	})
	if err != nil {
		s.t.Fatal(err)
	}
	session, err := s.CreateSession(ctx, agent.ID, uuid.Nil, "", nil)
	if err != nil {
		s.t.Fatal(err)
	}
	return session.ID
}

// queue queues a message to the session, with no queue limit.
func (s supervisor) queue(session uuid.UUID) store.Turn {
	s.t.Helper()
	turn, _, err := s.CreateTurn(ctx, session, uuid.Nil, store.Message{Text: "hello"}, 0)
	if err != nil {
		s.t.Fatal(err)
	}
	return turn
}

// dispatch dispatches the only queued turn.
func (s supervisor) dispatch() store.QueuedTurn {
	s.t.Helper()
	next, err := s.NextTurns(ctx, 50)
	if err != nil {
		s.t.Fatal(err)
	}
	if len(next) != 1 {
		s.t.Fatalf("%d turns are queued, want 1", len(next))
	}
	if dispatched, err := s.DispatchTurn(ctx, next[0].TurnID); err != nil || !dispatched {
		s.t.Fatalf("DispatchTurn = %t, %v", dispatched, err)
	}
	return next[0]
}

// running queues a message to the session, and dispatches and follows its
// turn, which then runs.
func (s supervisor) running(session uuid.UUID) store.QueuedTurn {
	s.t.Helper()
	s.queue(session)
	dispatch := s.dispatch()
	if _, err := s.FollowTurn(ctx, dispatch.TurnID); err != nil {
		s.t.Fatal(err)
	}
	return dispatch
}

func (s supervisor) turn(id uuid.UUID) store.Turn {
	s.t.Helper()
	turn, err := s.Turn(ctx, id)
	if err != nil {
		s.t.Fatal(err)
	}
	return turn
}

// end ends the turn and returns it.
func (s supervisor) end(id uuid.UUID, succeeded bool, failure store.Failure) store.Turn {
	s.t.Helper()
	turn, changed, err := s.EndTurn(ctx, id, succeeded, failure, nothing)
	if err != nil || !changed {
		s.t.Fatalf("EndTurn did not end the turn: %v", err)
	}
	return turn
}

// nothing returns the items of a turn without any.
func nothing(context.Context) ([]json.RawMessage, error) { return nil, nil }

func (suite suite) testCreateTurn(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	session := st.session()
	first := st.queue(session)
	if first.Seq != 1 || first.State != store.TurnQueued || first.Text != "hello" {
		t.Errorf("first turn = %+v", first)
	}
	if _, _, err := st.CreateTurn(ctx, session, uuid.Nil, store.Message{Text: "again"}, 0); !errors.Is(err, store.ErrSessionBusy) {
		t.Errorf("CreateTurn with an unfinished turn = %v, want ErrSessionBusy", err)
	}
	if _, _, err := st.CancelTurn(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if second := st.queue(session); second.Seq != 2 {
		t.Errorf("second turn Seq = %d, want 2", second.Seq)
	}
	if _, _, err := st.CreateTurn(ctx, uuid.New(), uuid.Nil, store.Message{Text: "hello"}, 0); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("CreateTurn on a nonexistent session = %v, want ErrNotFound", err)
	}
}

// atOnce calls call concurrently with i from 0 to times-1, and waits for the
// calls to return.
func atOnce(times int, call func(i int)) {
	start := make(chan struct{})
	var calls sync.WaitGroup
	for i := range times {
		calls.Go(func() {
			<-start
			call(i)
		})
	}
	close(start)
	calls.Wait()
}

// supervisors returns the Stores of count other Supervisors on the database.
func (s supervisor) supervisors(count int) []supervisor {
	s.t.Helper()
	supervisors := make([]supervisor, count)
	for i := range supervisors {
		supervisors[i] = s.another()
	}
	return supervisors
}

func (suite suite) testConcurrentCreateTurn(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	session := st.session()
	var accepted, busy atomic.Int32
	atOnce(20, func(int) {
		_, _, err := st.CreateTurn(ctx, session, uuid.Nil, store.Message{Text: "hello"}, 0)
		switch {
		case err == nil:
			accepted.Add(1)
		case errors.Is(err, store.ErrSessionBusy):
			busy.Add(1)
		default:
			t.Error(err)
		}
	})
	if accepted.Load() != 1 || busy.Load() != 19 {
		t.Errorf("of 20 concurrent messages, %d accepted and %d busy, want 1 and 19", accepted.Load(), busy.Load())
	}
}

func (suite suite) testCreateTurnQueueLimit(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	const maxWaiting = 2
	send := func(session uuid.UUID) (int, error) {
		_, waiting, err := st.CreateTurn(ctx, session, uuid.Nil, store.Message{Text: "hello"}, maxWaiting)
		return waiting, err
	}
	for _, expected := range []int{1, 2} {
		if waiting, err := send(st.session()); err != nil || waiting != expected {
			t.Fatalf("waiting = %d, want %d: %v", waiting, expected, err)
		}
	}
	refused := st.session()
	if _, err := send(refused); !errors.Is(err, store.ErrQueueFull) {
		t.Fatalf("CreateTurn beyond the queue limit = %v, want ErrQueueFull", err)
	}
	if turns, err := st.Turns(ctx, refused, math.MaxInt32, 10); err != nil || len(turns) != 0 {
		t.Errorf("refused message left turns %v: %v", turns, err)
	}
	// A dispatched turn leaves room in the queue.
	next, err := st.NextTurns(ctx, 1)
	if err != nil || len(next) != 1 {
		t.Fatalf("NextTurns = %+v, %v", next, err)
	}
	if dispatched, err := st.DispatchTurn(ctx, next[0].TurnID); err != nil || !dispatched {
		t.Fatalf("DispatchTurn = %t, %v", dispatched, err)
	}
	if waiting, err := send(refused); err != nil || waiting != 2 {
		t.Errorf("waiting after a turn left the queue = %d, want 2: %v", waiting, err)
	}
}

func (suite suite) testConcurrentCreateTurnQueueLimit(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	supervisors, sessions := st.supervisors(12), make([]uuid.UUID, 12)
	for i := range sessions {
		sessions[i] = st.session()
	}
	var accepted, refused atomic.Int32
	atOnce(12, func(i int) {
		// Three may wait.
		_, _, err := supervisors[i].CreateTurn(ctx, sessions[i], uuid.Nil, store.Message{Text: "hello"}, 3)
		switch {
		case err == nil:
			accepted.Add(1)
		case errors.Is(err, store.ErrQueueFull):
			refused.Add(1)
		default:
			t.Error(err)
		}
	})
	if accepted.Load() != 3 || refused.Load() != 9 {
		t.Errorf("of 12 concurrent messages, %d accepted and %d refused, want 3 and 9", accepted.Load(), refused.Load())
	}
}

// NextTurns lists the queue, oldest first, with the sandboxes of the
// sessions. DispatchTurn takes a turn out of it once.
func (suite suite) testNextTurns(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	var queued []store.Turn
	for range 3 {
		queued = append(queued, st.queue(st.session()))
	}
	if _, err := st.SetSandbox(ctx, queued[1].SessionID, "", "sandbox-1"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSandboxState(ctx, queued[1].SessionID, "sandbox-1", store.SandboxAwake); err != nil {
		t.Fatal(err)
	}
	next, err := st.NextTurns(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(next) != 2 || next[0].TurnID != queued[0].ID || next[1].TurnID != queued[1].ID {
		t.Fatalf("NextTurns = %+v, want the two oldest of %v", next, queued)
	}
	if first := next[0]; first.SessionID != queued[0].SessionID || first.Harness != "opencode" ||
		first.Sandbox != "" || first.SandboxState != "" || first.Waited < 0 || first.Waited > time.Minute {
		t.Errorf("first queued turn = %+v", first)
	}
	if second := next[1]; second.Sandbox != "sandbox-1" || second.SandboxState != store.SandboxAwake {
		t.Errorf("queued turn of a session with a sandbox = %+v", second)
	}

	for _, expected := range []bool{true, false} {
		if dispatched, err := st.DispatchTurn(ctx, queued[0].ID); err != nil || dispatched != expected {
			t.Errorf("DispatchTurn = %t, %v; want %t", dispatched, err, expected)
		}
	}
	if state := st.turn(queued[0].ID).State; state != store.TurnDispatching {
		t.Errorf("dispatched turn state = %s, want dispatching", state)
	}
	if _, _, err := st.CancelTurn(ctx, queued[1].ID); err != nil {
		t.Fatal(err)
	}
	if dispatched, err := st.DispatchTurn(ctx, queued[1].ID); err != nil || dispatched {
		t.Errorf("DispatchTurn of a cancelled turn = %t, %v; want false", dispatched, err)
	}
	if next, err := st.NextTurns(ctx, 50); err != nil || len(next) != 1 || next[0].TurnID != queued[2].ID {
		t.Errorf("NextTurns after a dispatch and a cancellation = %+v, %v; want the last turn", next, err)
	}
}

// Supervisors that dispatch the same turns at once dispatch each of them
// once.
func (suite suite) testConcurrentDispatchTurn(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	for range 20 {
		st.queue(st.session())
	}
	supervisors := st.supervisors(8)
	var dispatched atomic.Int32
	atOnce(len(supervisors), func(i int) {
		next, err := supervisors[i].NextTurns(ctx, 50)
		if err != nil {
			t.Error(err)
			return
		}
		for _, turn := range next {
			if taken, err := supervisors[i].DispatchTurn(ctx, turn.TurnID); err != nil {
				t.Error(err)
			} else if taken {
				dispatched.Add(1)
			}
		}
	})
	if dispatched.Load() != 20 {
		t.Errorf("8 Supervisors dispatched %d of 20 turns", dispatched.Load())
	}
}

// A turn cancelled during its dispatch either ends without being dispatched,
// or is dispatched with its cancellation requested, never both.
func (suite suite) testConcurrentDispatchTurnAndCancelTurn(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	dispatcher := st.another()
	turns := make([]store.Turn, 40)
	for i := range turns {
		turns[i] = st.queue(st.session())
	}
	dispatched := make([]bool, len(turns))
	atOnce(2*len(turns), func(i int) {
		if i < len(turns) {
			var err error
			if dispatched[i], err = dispatcher.DispatchTurn(ctx, turns[i].ID); err != nil {
				t.Error(err)
			}
			return
		}
		if _, _, err := st.CancelTurn(ctx, turns[i-len(turns)].ID); err != nil {
			t.Error(err)
		}
	})
	for i, queued := range turns {
		turn := st.turn(queued.ID)
		ended := turn.State == store.TurnCancelled && turn.EndedAt != nil
		asked := turn.State == store.TurnDispatching && turn.EndedAt == nil && turn.CancelRequestedAt != nil
		if (dispatched[i] && !asked) || (!dispatched[i] && !ended) {
			t.Errorf("turn cancelled during DispatchTurn = %+v, dispatched %t", turn, dispatched[i])
		}
	}
}

// IdleSandboxes lists the awake sandboxes of the sessions that have no
// unfinished turn, and of those whose turns wait for a person and are not
// asked to stop, the longest idle first.
func (suite suite) testIdleSandboxes(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	sandboxOf := func(session uuid.UUID, name, state string) {
		t.Helper()
		if _, err := st.SetSandbox(ctx, session, "", name); err != nil {
			t.Fatal(err)
		}
		if err := st.SetSandboxState(ctx, session, name, state); err != nil {
			t.Fatal(err)
		}
	}
	// A turn that waits for a person, one whose request a person answered,
	// and one that is asked to stop.
	asking := func(name string) (uuid.UUID, uuid.UUID) {
		t.Helper()
		session := st.session()
		sandboxOf(session, name, store.SandboxAwake)
		turn := st.running(session).TurnID
		if err := st.AddApproval(ctx, turn, "1", store.AskedApproval, []byte(`{}`)); err != nil {
			t.Fatal(err)
		}
		return session, turn
	}
	waits, _ := asking("waits")
	answered, turn := asking("answered")
	if ok, err := st.AnswerApproval(ctx, turn, "1", "once", uuid.Nil); err != nil || !ok {
		t.Fatalf("AnswerApproval = %t, %v", ok, err)
	}
	stopping, turn := asking("stopping")
	if _, _, err := st.CancelTurn(ctx, turn); err != nil {
		t.Fatal(err)
	}
	// Two sessions whose turns ended, one after the other.
	var ended []uuid.UUID
	for i := range 2 {
		session := st.session()
		st.queue(session)
		st.end(st.dispatch().TurnID, true, store.Failure{})
		sandboxOf(session, fmt.Sprintf("idle-%d", i), store.SandboxAwake)
		ended = append(ended, session)
	}
	busy := st.session()
	sandboxOf(busy, "busy", store.SandboxAwake)
	st.queue(busy)
	asleep := st.session()
	sandboxOf(asleep, "asleep", store.SandboxAsleep)

	sessions := append([]uuid.UUID{busy, asleep, waits, answered, stopping}, ended...)
	mine := func() ([]uuid.UUID, []store.IdleSandbox) {
		t.Helper()
		idle, err := st.IdleSandboxes(ctx, 1000)
		if err != nil {
			t.Fatal(err)
		}
		var ids []uuid.UUID
		var mine []store.IdleSandbox
		for _, each := range idle {
			if slices.Contains(sessions, each.SessionID) {
				ids, mine = append(ids, each.SessionID), append(mine, each)
			}
		}
		return ids, mine
	}
	// The waiting turn began to wait before the other two turns ended, and
	// the one that ended first is idle longer.
	if ids, idle := mine(); !slices.Equal(ids, []uuid.UUID{waits, ended[0], ended[1]}) || idle[0].Sandbox != "waits" ||
		idle[1].Sandbox != "idle-0" || idle[1].Idle < idle[2].Idle || idle[2].Idle < 0 {
		t.Errorf("IdleSandboxes = %+v, want the one that waits and then the two whose turns ended, the earlier first", idle)
	}
	if one, err := st.IdleSandboxes(ctx, 1); err != nil || len(one) != 1 {
		t.Errorf("IdleSandboxes up to 1 = %+v, %v", one, err)
	}
}

// UseSandbox makes a sandbox idle only once its use ends, and counts only for
// the session's current sandbox.
func (suite suite) testUseSandbox(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	// Two sessions whose turns ended, one after the other, and one whose
	// turn waits for a person since before that.
	var sessions []uuid.UUID
	for i := range 3 {
		session := st.session()
		name := fmt.Sprintf("sandbox-%d", i)
		if _, err := st.SetSandbox(ctx, session, "", name); err != nil {
			t.Fatal(err)
		}
		if err := st.SetSandboxState(ctx, session, name, store.SandboxAwake); err != nil {
			t.Fatal(err)
		}
		sessions = append(sessions, session)
	}
	waits := st.running(sessions[0]).TurnID
	if err := st.AddApproval(ctx, waits, "1", store.AskedApproval, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	for _, session := range sessions[1:] {
		st.queue(session)
		st.end(st.dispatch().TurnID, true, store.Failure{})
	}
	mine := func() []uuid.UUID {
		t.Helper()
		idle, err := st.IdleSandboxes(ctx, 1000)
		if err != nil {
			t.Fatal(err)
		}
		var ids []uuid.UUID
		for _, each := range idle {
			if slices.Contains(sessions, each.SessionID) {
				ids = append(ids, each.SessionID)
			}
		}
		return ids
	}
	if ids := mine(); !slices.Equal(ids, sessions) {
		t.Fatalf("IdleSandboxes = %v, want %v, the longest idle first", ids, sessions)
	}
	// The sandbox that was idle the longest is used: it becomes the least
	// idle, though its turn has waited the longest.
	if err := st.UseSandbox(ctx, sessions[0], "sandbox-0", 0); err != nil {
		t.Fatal(err)
	}
	// A use of a sandbox that the session does not have does not count.
	if err := st.UseSandbox(ctx, sessions[1], "sandbox-0", 0); err != nil {
		t.Fatal(err)
	}
	if err := st.UseSandbox(ctx, uuid.New(), "sandbox-0", 0); err != nil {
		t.Fatal(err)
	}
	want := []uuid.UUID{sessions[1], sessions[2], sessions[0]}
	if ids := mine(); !slices.Equal(ids, want) {
		t.Errorf("IdleSandboxes after a sandbox was used = %v, want %v", ids, want)
	}
	// And then the one that is used after it.
	if err := st.UseSandbox(ctx, sessions[1], "sandbox-1", 0); err != nil {
		t.Fatal(err)
	}
	want = []uuid.UUID{sessions[2], sessions[0], sessions[1]}
	if ids := mine(); !slices.Equal(ids, want) {
		t.Errorf("IdleSandboxes after another was used = %v, want %v", ids, want)
	}
	// A sandbox is not idle while its use lasts, which a shorter use does not
	// cut short.
	if err := st.UseSandbox(ctx, sessions[2], "sandbox-2", time.Second); err != nil {
		t.Fatal(err)
	}
	if err := st.UseSandbox(ctx, sessions[2], "sandbox-2", 0); err != nil {
		t.Fatal(err)
	}
	want = []uuid.UUID{sessions[0], sessions[1]}
	if ids := mine(); !slices.Equal(ids, want) {
		t.Errorf("IdleSandboxes while a sandbox is in use = %v, want %v", ids, want)
	}
	time.Sleep(time.Second)
	want = []uuid.UUID{sessions[0], sessions[1], sessions[2]}
	if ids := mine(); !slices.Equal(ids, want) {
		t.Errorf("IdleSandboxes once the use has ended = %v, want %v", ids, want)
	}
}

func (suite suite) testAnnounceQueue(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	first, gone, last := st.queue(st.session()), st.queue(st.session()), st.queue(st.session())
	if _, _, err := st.CancelTurn(ctx, gone.ID); err != nil {
		t.Fatal(err)
	}
	// Announcements are serialized across Supervisors. Concurrent ones could
	// announce an older position after a newer one.
	supervisors := st.supervisors(4)
	var announcing atomic.Int32
	atOnce(len(supervisors), func(i int) {
		err := supervisors[i].AnnounceQueue(ctx, func(queued []uuid.UUID) error {
			if announcing.Add(1) != 1 {
				t.Error("concurrent AnnounceQueue calls overlapped")
			}
			defer announcing.Add(-1)
			time.Sleep(20 * time.Millisecond)
			if !slices.Equal(queued, []uuid.UUID{first.ID, last.ID}) {
				t.Errorf("queue = %v, want %v", queued, []uuid.UUID{first.ID, last.ID})
			}
			return nil
		})
		if err != nil {
			t.Error(err)
		}
	})
}

// FollowTurn returns what it takes to run the turn, as it is now.
func (suite suite) testFollowTurn(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	session := st.session()
	kept, err := st.Session(ctx, session)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := st.Agent(ctx, kept.AgentID)
	if err != nil {
		t.Fatal(err)
	}
	queued := st.queue(session)
	if _, err := st.FollowTurn(ctx, queued.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("FollowTurn of a queued turn = %v, want ErrNotFound", err)
	}
	if _, err := st.FollowTurn(ctx, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("FollowTurn of a nonexistent turn = %v, want ErrNotFound", err)
	}

	dispatch := st.dispatch()
	followed, err := st.FollowTurn(ctx, dispatch.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	if followed.ID != dispatch.TurnID || followed.SessionID != session || followed.Seq != 1 || followed.Text != "hello" ||
		followed.State != store.TurnRunning || followed.CancelRequestedAt != nil ||
		followed.AgentID != agent.ID || followed.ProjectID != agent.ProjectID ||
		followed.Harness != "opencode" || followed.Instructions != "Be brief." ||
		followed.ProviderURL != "https://api.example.com/v1" || followed.Model != "a-model" || followed.Sandbox != "" ||
		followed.Dispatched < 0 || followed.Dispatched > time.Minute {
		t.Errorf("FollowTurn = %+v", followed)
	}
	if state := st.turn(followed.ID).State; state != store.TurnRunning {
		t.Errorf("followed turn state = %s, want running", state)
	}

	// A later FollowTurn, by the same or another Supervisor, returns the
	// session's new sandbox and the cancellation request.
	if set, err := st.SetSandbox(ctx, session, "", "sandbox-1"); err != nil || !set {
		t.Fatalf("SetSandbox did not set the sandbox: %v", err)
	}
	if _, _, err := st.CancelTurn(ctx, dispatch.TurnID); err != nil {
		t.Fatal(err)
	}
	again, err := st.another().FollowTurn(ctx, dispatch.TurnID)
	if err != nil || again.ID != followed.ID || again.Sandbox != "sandbox-1" || again.CancelRequestedAt == nil {
		t.Errorf("second FollowTurn = %+v, want sandbox-1 and a cancellation request: %v", again, err)
	}

	st.end(dispatch.TurnID, false, store.Failure{Reason: store.FailureRunner})
	if _, err := st.FollowTurn(ctx, dispatch.TurnID); !errors.Is(err, store.ErrTurnEnded) {
		t.Errorf("FollowTurn of an ended turn = %v, want ErrTurnEnded", err)
	}
}

func (suite suite) testStartTurn(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	dispatch := st.running(st.session())
	if started := st.turn(dispatch.TurnID).StartedAt; started != nil {
		t.Fatalf("StartedAt = %v before StartTurn, want nil", started)
	}
	startup, first, err := st.StartTurn(ctx, dispatch.TurnID)
	if err != nil || !first || startup < 0 || startup > time.Minute {
		t.Fatalf("StartTurn = %s, first %t: %v", startup, first, err)
	}
	started := st.turn(dispatch.TurnID).StartedAt
	if started == nil {
		t.Fatal("StartedAt not set after StartTurn")
	}

	// Starting the turn again, as another Supervisor that follows it does,
	// changes nothing.
	if _, first, err := st.StartTurn(ctx, dispatch.TurnID); err != nil || first {
		t.Errorf("second StartTurn: %v, want first = false", err)
	}
	if again := st.turn(dispatch.TurnID).StartedAt; !again.Equal(*started) {
		t.Errorf("StartedAt changed from %v to %v", started, again)
	}
}

func (suite suite) testCancelTurn(t *testing.T) {
	t.Parallel()
	st := suite.open(t)

	// A queued turn ends at once.
	session := st.session()
	queued := st.queue(session)
	cancelled, unended, err := st.CancelTurn(ctx, queued.ID)
	if err != nil || !unended || cancelled.State != store.TurnCancelled || cancelled.EndedAt == nil {
		t.Errorf("CancelTurn of a queued turn = %+v, %t: %v", cancelled, unended, err)
	}
	if again, unended, err := st.CancelTurn(ctx, queued.ID); err != nil || unended || again.State != store.TurnCancelled {
		t.Errorf("second CancelTurn of a queued turn = %+v, %t: %v", again, unended, err)
	}
	if next, err := st.NextTurns(ctx, 50); err != nil || len(next) != 0 {
		t.Errorf("NextTurns after CancelTurn = %v, want none: %v", next, err)
	}

	// A dispatched turn is only marked, and ends when its harness has stopped.
	dispatch := st.running(session)
	asked, unended, err := st.CancelTurn(ctx, dispatch.TurnID)
	if err != nil || !unended || asked.State != store.TurnRunning || asked.CancelRequestedAt == nil || asked.EndedAt != nil {
		t.Fatalf("CancelTurn of a running turn = %+v, %t: %v", asked, unended, err)
	}
	if again, unended, err := st.CancelTurn(ctx, dispatch.TurnID); err != nil || !unended ||
		!again.CancelRequestedAt.Equal(*asked.CancelRequestedAt) {
		t.Errorf("second CancelTurn of a running turn = %+v, %t: %v", again, unended, err)
	}
	st.end(dispatch.TurnID, false, store.Failure{Reason: store.FailureSandboxLost})

	// Cancelling a turn that has ended changes nothing.
	completed := st.running(session)
	if err := st.SetFinished(ctx, completed.TurnID, "end_turn", nil); err != nil {
		t.Fatal(err)
	}
	st.end(completed.TurnID, true, store.Failure{})
	if late, unended, err := st.CancelTurn(ctx, completed.TurnID); err != nil || unended ||
		late.State != store.TurnCompleted || late.CancelRequestedAt != nil {
		t.Errorf("CancelTurn of a completed turn = %+v, %t: %v", late, unended, err)
	}
	if _, _, err := st.CancelTurn(ctx, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("CancelTurn of a nonexistent turn = %v, want ErrNotFound", err)
	}
}

func (suite suite) testExpireTurns(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	dispatched := st.running(st.session())
	old, fresh := st.queue(st.session()), st.queue(st.session())
	st.database.Age(t, time.Minute, old.ID, dispatched.TurnID)

	expired, err := st.ExpireTurns(ctx, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(expired) != 1 || expired[0].ID != old.ID || expired[0].State != store.TurnExpired || expired[0].EndedAt == nil {
		t.Errorf("ExpireTurns = %+v, want only the old queued turn", expired)
	}
	if state := st.turn(fresh.ID).State; state != store.TurnQueued {
		t.Errorf("new queued turn state = %s, want queued", state)
	}
	if state := st.turn(dispatched.TurnID).State; state != store.TurnRunning {
		t.Errorf("running turn state after ExpireTurns = %s, want running", state)
	}
}

func (suite suite) testEndTurn(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	lost := store.Failure{Reason: store.FailureSandboxLost, Message: "the session's sandbox is gone"}
	tests := []struct {
		name string
		// Whether cancellation was requested, and the stop reason, if any,
		// before the turn ends.
		cancelled  bool
		stopReason string
		succeeded  bool
		state      string
		failure    *store.Failure
	}{
		{name: "succeeded", stopReason: "end_turn", succeeded: true, state: store.TurnCompleted},
		{name: "succeeded without stop reason", succeeded: true, state: store.TurnFailed, failure: &lost},
		{name: "failed", state: store.TurnFailed, failure: &lost},
		{name: "failed after stop reason", stopReason: "end_turn", state: store.TurnFailed, failure: &lost},
		{name: "cancelled and failed", cancelled: true, state: store.TurnCancelled},
		{
			name:      "cancelled and stopped by harness",
			cancelled: true, stopReason: "cancelled", succeeded: true, state: store.TurnCancelled,
		},
		{
			name:      "cancelled and succeeded without stop reason",
			cancelled: true, succeeded: true, state: store.TurnCancelled,
		},
		{
			name:      "cancelled after harness ended turn",
			cancelled: true, stopReason: "end_turn", succeeded: true, state: store.TurnCompleted,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			session := st.session()
			dispatch := st.running(session)
			if test.cancelled {
				if _, _, err := st.CancelTurn(ctx, dispatch.TurnID); err != nil {
					t.Fatal(err)
				}
			}
			if test.stopReason != "" {
				if err := st.SetFinished(ctx, dispatch.TurnID, test.stopReason, nil); err != nil {
					t.Fatal(err)
				}
			}
			ended := st.end(dispatch.TurnID, test.succeeded, lost)
			if ended.State != test.state || ended.EndedAt == nil {
				t.Errorf("state = %s, want %s", ended.State, test.state)
			}
			if (ended.Failure == nil) != (test.failure == nil) || ended.Failure != nil && *ended.Failure != *test.failure {
				t.Errorf("failure = %+v, want %+v", ended.Failure, test.failure)
			}
			if kept := st.turn(dispatch.TurnID); kept.State != ended.State {
				t.Errorf("Turn state = %s, want the state EndTurn returned", kept.State)
			}

			// A turn ends once. Later calls change nothing.
			again, changed, err := st.another().EndTurn(ctx, dispatch.TurnID, !test.succeeded, store.Failure{Reason: store.FailureRunner},
				func(context.Context) ([]json.RawMessage, error) {
					t.Error("items called for an ended turn")
					return nil, nil
				})
			if err != nil || changed || again.ID != uuid.Nil {
				t.Errorf("second EndTurn = %+v: %v", again, err)
			}
			if kept := st.turn(dispatch.TurnID); kept.State != ended.State {
				t.Errorf("Turn state after second EndTurn = %s, want unchanged", kept.State)
			}
			// The session accepts its next message.
			next := st.queue(session)
			if next.Seq != 2 {
				t.Errorf("next turn Seq = %d, want 2", next.Seq)
			}
			if _, _, err := st.CancelTurn(ctx, next.ID); err != nil {
				t.Fatal(err)
			}
		})
	}
	if _, changed, err := st.EndTurn(ctx, uuid.New(), true, store.Failure{}, nothing); err != nil || changed {
		t.Errorf("EndTurn of a nonexistent turn: %v, want no change", err)
	}
}

// Of concurrent EndTurn calls for a turn, one ends it and stores its items.
func (suite suite) testConcurrentEndTurn(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	dispatch := st.running(st.session())
	supervisors := st.supervisors(8)
	var ended, read atomic.Int32
	atOnce(len(supervisors), func(i int) {
		_, changed, err := supervisors[i].EndTurn(ctx, dispatch.TurnID, i%2 == 0, store.Failure{Reason: store.FailureSandboxLost},
			func(context.Context) ([]json.RawMessage, error) {
				read.Add(1)
				return []json.RawMessage{json.RawMessage(`{"type":"message","text":"one"}`)}, nil
			})
		if err != nil {
			t.Error(err)
		}
		if changed {
			ended.Add(1)
		}
	})
	if ended.Load() != 1 || read.Load() != 1 {
		t.Errorf("of 8 concurrent EndTurn calls, %d ended the turn and %d read its items, want 1 and 1", ended.Load(), read.Load())
	}
	if items, err := st.TurnItems(ctx, []uuid.UUID{dispatch.TurnID}); err != nil || len(items[dispatch.TurnID]) != 1 {
		t.Errorf("TurnItems = %s: %v", items, err)
	}
}

func (suite suite) testEndTurnStoresItems(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	session := st.session()
	// The output of a tool call may contain U+0000, which a database may be
	// unable to store.
	said := []json.RawMessage{
		json.RawMessage(`{"type":"message","text":"one"}`),
		json.RawMessage(`{"type":"tool_call","output":"a\u0000b \\u0000"}`),
		json.RawMessage(`{"type":"message","text":"two"}`),
	}

	// If items fails, the turn does not end, and can be ended later.
	dispatch := st.running(session)
	_, _, err := st.EndTurn(ctx, dispatch.TurnID, true, store.Failure{}, func(context.Context) ([]json.RawMessage, error) {
		return nil, errors.New("the events cannot be read")
	})
	if err == nil {
		t.Fatal("EndTurn succeeded although items failed")
	}
	if kept := st.turn(dispatch.TurnID); kept.State != store.TurnRunning || kept.EndedAt != nil {
		t.Fatalf("turn after items failed = %+v, want running", kept)
	}
	if _, changed, err := st.EndTurn(ctx, dispatch.TurnID, true, store.Failure{}, func(context.Context) ([]json.RawMessage, error) {
		return said, nil
	}); err != nil || !changed {
		t.Fatalf("EndTurn did not end the turn: %v", err)
	}

	silent := st.running(st.session())
	st.end(silent.TurnID, true, store.Failure{})
	items, err := st.TurnItems(ctx, []uuid.UUID{silent.TurnID, dispatch.TurnID, uuid.New()})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || len(items[dispatch.TurnID]) != len(said) {
		t.Fatalf("TurnItems = %s", items)
	}
	for i, given := range said {
		if !keeps(t, items[dispatch.TurnID][i], string(given)) {
			t.Errorf("item %d = %s, want %s", i+1, items[dispatch.TurnID][i], given)
		}
	}
}

func (suite suite) testSetFinished(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	thought := int64(3)
	usage := &store.Usage{TotalTokens: 18, InputTokens: 11, OutputTokens: 7, ThoughtTokens: &thought}

	dispatch := st.running(st.session())
	if err := st.SetFinished(ctx, dispatch.TurnID, "end_turn", usage); err != nil {
		t.Fatal(err)
	}
	ended := st.end(dispatch.TurnID, true, store.Failure{})
	if ended.StopReason == nil || *ended.StopReason != "end_turn" || ended.Usage == nil ||
		ended.Usage.TotalTokens != 18 || ended.Usage.InputTokens != 11 || ended.Usage.OutputTokens != 7 ||
		ended.Usage.ThoughtTokens == nil || *ended.Usage.ThoughtTokens != 3 || ended.Usage.CachedReadTokens != nil {
		t.Errorf("stop reason = %v, usage = %+v", ended.StopReason, ended.Usage)
	}

	silent := st.running(st.session())
	if err := st.SetFinished(ctx, silent.TurnID, "max_tokens", nil); err != nil {
		t.Fatal(err)
	}
	if ended := st.end(silent.TurnID, true, store.Failure{}); *ended.StopReason != "max_tokens" || ended.Usage != nil {
		t.Errorf("usage of a turn without reported usage = %+v, want nil", ended.Usage)
	}
}

func (suite suite) testTurns(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	session := st.session()
	for range 3 {
		dispatch := st.running(session)
		st.end(dispatch.TurnID, false, store.Failure{Reason: store.FailureSandboxLost})
	}
	st.queue(st.session())
	for _, test := range []struct {
		before, limit int
		seqs          []int
	}{
		{before: math.MaxInt32, limit: 20, seqs: []int{3, 2, 1}},
		{before: math.MaxInt32, limit: 2, seqs: []int{3, 2}},
		{before: 3, limit: 2, seqs: []int{2, 1}},
		{before: 2, limit: 2, seqs: []int{1}},
		{before: 1, limit: 2, seqs: []int{}},
	} {
		turns, err := st.Turns(ctx, session, test.before, test.limit)
		if err != nil {
			t.Fatal(err)
		}
		seqs := []int{}
		for _, turn := range turns {
			seqs = append(seqs, turn.Seq)
		}
		if !slices.Equal(seqs, test.seqs) {
			t.Errorf("Turns(limit %d, before %d) = %v, want %v", test.limit, test.before, seqs, test.seqs)
		}
	}
}

// LastTurns returns the newest turn of each session that has turns.
func (suite suite) testLastTurns(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	if last, err := st.LastTurns(ctx, nil); err != nil || len(last) != 0 {
		t.Errorf("LastTurns of no sessions = %+v, %v, want none", last, err)
	}
	fresh, once, often, other := st.session(), st.session(), st.session(), st.session()
	st.end(st.running(other).TurnID, false, store.Failure{Reason: store.FailureSandboxLost})
	only := st.running(once)
	for range 2 {
		st.end(st.running(often).TurnID, true, store.Failure{})
	}
	queued := st.queue(often)

	last, err := st.another().LastTurns(ctx, []uuid.UUID{fresh, once, often, uuid.New()})
	if err != nil || len(last) != 2 {
		t.Fatalf("LastTurns = %+v, %v, want the turns of two sessions", last, err)
	}
	if turn := last[once]; turn.ID != only.TurnID || turn.SessionID != once || turn.Seq != 1 || turn.State != store.TurnRunning || turn.Text != "hello" {
		t.Errorf("newest turn of a session with one turn = %+v", turn)
	}
	if turn := last[often]; turn.ID != queued.ID || turn.Seq != 3 || turn.State != store.TurnQueued || turn.EndedAt != nil {
		t.Errorf("newest turn of a session with three turns = %+v, want the third, queued", turn)
	}
}

func (suite suite) testDispatchedTurns(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	st.queue(st.session())
	waiting := st.dispatch()
	running := st.running(st.session())
	ended := st.running(st.session())
	st.end(ended.TurnID, true, store.Failure{})
	if _, _, err := st.CancelTurn(ctx, running.TurnID); err != nil {
		t.Fatal(err)
	}
	st.database.Age(t, 2*time.Minute, running.TurnID)

	dispatched, err := st.DispatchedTurns(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(dispatched) != 2 {
		t.Fatalf("DispatchedTurns = %+v, want 2 turns", dispatched)
	}
	for _, turn := range dispatched {
		switch turn.ID {
		case waiting.TurnID:
			if turn.Cancelling != 0 {
				t.Errorf("unfollowed dispatched turn = %+v, want no cancellation", turn)
			}
		case running.TurnID:
			if turn.Cancelling < time.Minute {
				t.Errorf("cancelling running turn = %+v, want Cancelling of at least a minute", turn)
			}
		default:
			t.Errorf("unexpected turn %s in DispatchedTurns", turn.ID)
		}
	}
}

// UnfinishedTurns lists the turns that have not ended, each with its harness,
// how far it has come, its requests that wait for a person, and the time
// since it left the queue or, while it is queued, since its message.
func (suite suite) testUnfinishedTurns(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	if turns, err := st.UnfinishedTurns(ctx); err != nil || len(turns) != 0 {
		t.Errorf("UnfinishedTurns of a database without turns = %+v, %v, want none", turns, err)
	}
	// The turns are told apart by the harness of their agent.
	ended := st.running(st.sessionOf("ended"))
	st.end(ended.TurnID, true, store.Failure{})
	st.queue(st.sessionOf("dispatching"))
	st.dispatch()
	// This turn waited in the queue for an hour and has just left it.
	waited := st.queue(st.sessionOf("starting"))
	st.database.Age(t, time.Hour, waited.ID)
	if _, err := st.FollowTurn(ctx, st.dispatch().TurnID); err != nil {
		t.Fatal(err)
	}
	started, asking := st.running(st.sessionOf("running")), st.running(st.sessionOf("asking"))
	for _, turn := range []uuid.UUID{started.TurnID, asking.TurnID} {
		if _, _, err := st.StartTurn(ctx, turn); err != nil {
			t.Fatal(err)
		}
	}
	// Of three requests, one has an answer and one is resolved.
	for _, id := range []string{"1", "2", "3"} {
		if err := st.AddApproval(ctx, asking.TurnID, id, store.AskedApproval, []byte(`{}`)); err != nil {
			t.Fatal(err)
		}
	}
	if answered, err := st.AnswerApproval(ctx, asking.TurnID, "2", "once", uuid.Nil); err != nil || !answered {
		t.Fatalf("AnswerApproval = %t, %v", answered, err)
	}
	if _, _, _, err := st.ResolveApproval(ctx, asking.TurnID, "3", "cancelled"); err != nil {
		t.Fatal(err)
	}
	st.database.Age(t, 2*time.Minute, asking.TurnID)
	queued := st.queue(st.sessionOf("queued"))
	st.database.Age(t, 10*time.Minute, queued.ID)

	listed, err := st.another().UnfinishedTurns(ctx)
	if err != nil {
		t.Fatal(err)
	}
	turns := map[string]store.UnfinishedTurn{}
	for _, turn := range listed {
		turns[turn.Harness] = turn
	}
	expected := map[string]store.UnfinishedTurn{
		"dispatching": {State: store.TurnDispatching},
		"starting":    {State: store.TurnRunning},
		"running":     {State: store.TurnRunning, Started: true},
		"asking":      {State: store.TurnRunning, Started: true, Asking: 1},
		"queued":      {State: store.TurnQueued},
	}
	if len(listed) != len(expected) {
		t.Fatalf("UnfinishedTurns = %+v, want %d turns", listed, len(expected))
	}
	for harness, want := range expected {
		if turn := turns[harness]; turn.State != want.State || turn.Started != want.Started || turn.Asking != want.Asking {
			t.Errorf("unfinished turn of %s = %+v, want state %s, started %t, %d waiting requests",
				harness, turn, want.State, want.Started, want.Asking)
		}
	}
	for harness, age := range map[string]time.Duration{"queued": 10 * time.Minute, "starting": 0, "asking": 2 * time.Minute} {
		if turn := turns[harness]; turn.Age < age || turn.Age > age+time.Minute {
			t.Errorf("age of the turn of %s = %s, want %s and a little more", harness, turn.Age, age)
		}
	}
}

// An operation whose context is done fails without effect.
func (suite suite) testCancelledContext(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	session := st.session()
	gone, leave := context.WithCancel(ctx)
	leave()
	if _, _, err := st.CreateTurn(gone, session, uuid.Nil, store.Message{Text: "hello"}, 0); err == nil {
		t.Error("CreateTurn succeeded with a cancelled context")
	}
	if turns, err := st.Turns(ctx, session, math.MaxInt32, 10); err != nil || len(turns) != 0 {
		t.Errorf("CreateTurn with a cancelled context left turns %v: %v", turns, err)
	}
	if _, err := st.Session(gone, session); err == nil {
		t.Error("Session succeeded with a cancelled context")
	}
}

func (suite suite) testNotFound(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	none := uuid.New()
	agent := store.Agent{Slug: unique("agent"), Harness: "opencode"}
	for name, get := range map[string]func() error{
		"Project":         func() error { _, err := st.Project(ctx, none); return err },
		"Agent":           func() error { _, err := st.Agent(ctx, none); return err },
		"Session":         func() error { _, err := st.Session(ctx, none); return err },
		"Turn":            func() error { _, err := st.Turn(ctx, none); return err },
		"TurnHarness":     func() error { _, err := st.TurnHarness(ctx, none); return err },
		"CreateAgent":     func() error { _, err := st.CreateAgent(ctx, none, agent); return err },
		"CreateSession":   func() error { _, err := st.CreateSession(ctx, none, uuid.Nil, "", nil); return err },
		"SetSessionTitle": func() error { _, err := st.SetSessionTitle(ctx, none, "a title"); return err },
	} {
		if err := get(); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s = %v, want ErrNotFound", name, err)
		}
	}
}

// A turn keeps the action of its message, and a turn without one has none.
func (suite suite) testTurnAction(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	session := st.session()
	first := st.queue(session)
	if first.Action != nil {
		t.Errorf("turn without an action has %s", first.Action)
	}
	st.end(st.dispatch().TurnID, true, store.Failure{})
	const action = `{"turn": "` + "0193a8b0-0000-7000-8000-000000000001" + `", "surface": "churn", "name": "win_back", "context": {"segment": "trial"}}`
	turn, _, err := st.CreateTurn(ctx, session, uuid.Nil, store.Message{Text: "Win them back", Action: json.RawMessage(action)}, 0)
	if err != nil {
		t.Fatal(err)
	}
	read, err := st.Turn(ctx, turn.ID)
	if err != nil || !keeps(t, turn.Action, action) || !keeps(t, read.Action, action) {
		t.Errorf("turn with an action = %s, read %s, want %s: %v", turn.Action, read.Action, action, err)
	}
}

// A turn keeps the ID that the client gave its message, and a turn whose
// message had none has none.
func (suite suite) testMessageID(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	session := st.session()
	first := st.queue(session)
	if first.MessageID != "" {
		t.Errorf("turn of a message without an ID has the message ID %q", first.MessageID)
	}
	st.end(st.dispatch().TurnID, true, store.Failure{})
	const id = "0b6a9c1e-8a53-4c7e-9a0e-5f1d2c3b4a59"
	turn, _, err := st.CreateTurn(ctx, session, uuid.Nil, store.Message{ID: id, Text: "and then"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	read, err := st.Turn(ctx, turn.ID)
	if err != nil || turn.MessageID != id || read.MessageID != id {
		t.Errorf("turn of the message %s has the message ID %q, read %q: %v", id, turn.MessageID, read.MessageID, err)
	}
}

// A turn keeps whether the sender of its message shows surfaces, for the
// Supervisor that follows it.
func (suite suite) testShownSurfaces(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	for _, shows := range []bool{true, false} {
		session := st.session()
		turn, _, err := st.CreateTurn(ctx, session, uuid.Nil, store.Message{Text: "hello", Surfaces: shows}, 0)
		if err != nil {
			t.Fatal(err)
		}
		read, err := st.Turn(ctx, turn.ID)
		if err != nil || turn.Surfaces != shows || read.Surfaces != shows {
			t.Errorf("turn of a sender that shows surfaces (%v) says %v, read %v: %v", shows, turn.Surfaces, read.Surfaces, err)
		}
		if _, err := st.DispatchTurn(ctx, turn.ID); err != nil {
			t.Fatal(err)
		}
		if followed, err := st.FollowTurn(ctx, turn.ID); err != nil || followed.Surfaces != shows {
			t.Errorf("followed turn of a sender that shows surfaces (%v) says %v: %v", shows, followed.Surfaces, err)
		}
	}
}

// A turn keeps the files elsewhere that its message names, in order, for the
// Supervisor that follows it.
func (suite suite) testLinks(t *testing.T) {
	t.Parallel()
	st := suite.open(t)
	session := st.session()
	if none := st.queue(session); none.Links != nil {
		t.Errorf("turn of a message that names no files has the links %+v", none.Links)
	}
	st.end(st.dispatch().TurnID, true, store.Failure{})
	// The name of a file may contain U+0000, which a database may be unable
	// to store.
	links := []store.Link{
		{URL: "https://files.example.com/reports/q3.pdf?version=2", Name: "Third quarter.pdf", MediaType: "application/pdf"},
		{URL: "https://files.example.com/a\u0000b"},
	}
	turn, _, err := st.CreateTurn(ctx, session, uuid.Nil, store.Message{Text: "and then", Links: links}, 0)
	if err != nil {
		t.Fatal(err)
	}
	kept := func(read []store.Link) bool {
		return len(read) == 2 && read[0] == links[0] && strings.HasPrefix(read[1].URL, "https://files.example.com/a") && read[1].Name == ""
	}
	read, err := st.Turn(ctx, turn.ID)
	if err != nil || !kept(turn.Links) || !kept(read.Links) {
		t.Errorf("turn of a message that names files has the links %+v, read %+v: %v", turn.Links, read.Links, err)
	}
	if _, err := st.DispatchTurn(ctx, turn.ID); err != nil {
		t.Fatal(err)
	}
	if followed, err := st.FollowTurn(ctx, turn.ID); err != nil || !kept(followed.Links) {
		t.Errorf("followed turn has the links %+v: %v", followed.Links, err)
	}
}
