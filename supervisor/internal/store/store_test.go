package store_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

var ctx = context.Background()

// supervisor is the Store of one Supervisor, with what the tests arrange in
// its database.
type supervisor struct {
	*store.Store
	t        *testing.T
	database string
	writer   uuid.UUID
}

// open returns a Supervisor on a database of the test's own.
func open(t *testing.T) supervisor {
	t.Helper()
	database := storetest.New(t)
	return supervisor{Store: storetest.Open(t, database), t: t, database: database, writer: uuid.New()}
}

// another returns one more Supervisor on the same database.
func (s supervisor) another() supervisor {
	s.t.Helper()
	return supervisor{Store: storetest.Open(s.t, s.database), t: s.t, database: s.database, writer: uuid.New()}
}

// supervisors returns count Supervisors on the same database.
func (s supervisor) supervisors(count int) []supervisor {
	s.t.Helper()
	all := make([]supervisor, count)
	for i := range all {
		all[i] = s.another()
	}
	return all
}

func (s supervisor) provider() store.Provider {
	s.t.Helper()
	provider, err := s.CreateProvider(ctx, store.Provider{Name: "a provider", URL: "https://api.example.com/v1"})
	if err != nil {
		s.t.Fatal(err)
	}
	return provider
}

// agentOf returns a new agent of the harness.
func (s supervisor) agentOf(harness string) store.Agent {
	s.t.Helper()
	agent, err := s.CreateAgent(ctx, store.Agent{
		Name: "an agent", Harness: harness, Provider: s.provider().ID, Model: "a-model",
	})
	if err != nil {
		s.t.Fatal(err)
	}
	return agent
}

// begin returns a new session of a new agent of the harness, with its first
// turn, which is queued.
func (s supervisor) begin(harness string) (uuid.UUID, store.Turn) {
	s.t.Helper()
	session, turn, _, err := s.CreateSession(ctx, s.agentOf(harness).ID, uuid.New(), nil, 0, nil, store.Person{}, "")
	if err != nil {
		s.t.Fatal(err)
	}
	return session.ID, turn
}

// session returns a new session without an unfinished turn: its first turn
// was cancelled in the queue.
func (s supervisor) session() uuid.UUID {
	s.t.Helper()
	return s.sessionOf(s.agentOf("opencode").ID)
}

func (s supervisor) sessionOf(agent uuid.UUID) uuid.UUID {
	s.t.Helper()
	return s.ownedSession(agent, store.Person{})
}

func (s supervisor) sessionAs(owner store.Person) uuid.UUID {
	s.t.Helper()
	return s.ownedSession(s.agentOf("opencode").ID, owner)
}

func (s supervisor) ownedSession(agent uuid.UUID, owner store.Person) uuid.UUID {
	s.t.Helper()
	session, turn, _, err := s.CreateSession(ctx, agent, uuid.New(), nil, 0, nil, owner, "")
	if err != nil {
		s.t.Fatal(err)
	}
	if _, _, err := s.CancelTurn(ctx, turn.ID, store.Person{}, ""); err != nil {
		s.t.Fatal(err)
	}
	return session.ID
}

// queue queues the session's next turn.
func (s supervisor) queue(session uuid.UUID) store.Turn {
	s.t.Helper()
	current, err := s.Session(ctx, session)
	if err != nil {
		s.t.Fatal(err)
	}
	turn, _, err := s.CreateTurn(ctx, uuid.New(), session, nil, current.Owner, "", 0)
	if err != nil {
		s.t.Fatal(err)
	}
	return turn
}

func (s supervisor) dispatch() store.QueuedTurn {
	s.t.Helper()
	return storetest.Dispatch(s.t, s.Store)
}

func (s supervisor) grant(id uuid.UUID) store.Grant {
	s.t.Helper()
	turn, err := s.FollowTurn(ctx, id)
	if err != nil {
		s.t.Fatal(err)
	}
	if turn.Sandbox == "" {
		s.sandbox(turn.SessionID, "session-"+turn.SessionID.String(), store.SandboxAwake)
		turn, err = s.FollowTurn(ctx, id)
		if err != nil {
			s.t.Fatal(err)
		}
	}
	return store.Grant{SessionID: turn.SessionID, Sandbox: turn.Sandbox, SandboxUID: turn.SandboxUID, ExecutionID: uuid.New()}
}

// authorize claims the dispatched turn and commits the decision to start it.
func (s supervisor) authorize(id uuid.UUID) {
	s.t.Helper()
	from := s.claim(id, s.writer)
	if _, err := s.GrantTurn(ctx, s.writer, from, s.grant(id), time.Minute); err != nil {
		s.t.Fatal(err)
	}
}

func (s supervisor) running(session uuid.UUID) store.FollowedTurn {
	s.t.Helper()
	s.queue(session)
	id := s.dispatch().TurnID
	s.authorize(id)
	followed, err := s.FollowTurn(ctx, id)
	if err != nil {
		s.t.Fatal(err)
	}
	return followed
}

func (s supervisor) turn(id uuid.UUID) store.Turn {
	s.t.Helper()
	turn, err := s.Turn(ctx, id)
	if err != nil {
		s.t.Fatal(err)
	}
	return turn
}

// end ends the turn, which has not ended.
func (s supervisor) end(id uuid.UUID, outcome store.Outcome) store.Turn {
	s.t.Helper()
	return s.finishRecord(id, s.writer, outcome)
}

// sandbox gives the session a sandbox in the state.
func (s supervisor) sandbox(session uuid.UUID, name, state string) {
	s.t.Helper()
	uid := uuid.NewString()
	if set, err := s.SetSandbox(ctx, session, name, uid); err != nil || !set {
		s.t.Fatalf("SetSandbox = %t, %v", set, err)
	}
	if err := s.SetSandboxState(ctx, session, uid, 1, state); err != nil {
		s.t.Fatal(err)
	}
}

// HasWorkerRoom reports whether the sender's work leaves one of the places
// to the session, which can also hold one of them already.
func (s supervisor) HasWorkerRoom(ctx context.Context, sender store.Person, session uuid.UUID, places int) (bool, error) {
	holders, err := s.PlaceHolders(ctx, sender)
	return len(holders) < places || slices.ContainsFunc(holders, func(h store.PlaceHolder) bool { return h.ID == session }), err
}

// atOnce makes the calls at the same time and waits for them.
func atOnce(times int, call func(i int)) {
	var ready, done sync.WaitGroup
	start := make(chan struct{})
	for i := range times {
		ready.Add(1)
		done.Add(1)
		go func() {
			defer done.Done()
			ready.Done()
			<-start
			call(i)
		}()
	}
	ready.Wait()
	close(start)
	done.Wait()
}
