package store_test

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

// Wait for a confirmed lock dependency before starting another operation.
// A slow goroutine must not look like an independent queue.
func blockedBy(t *testing.T, tx pgx.Tx, blocker uint32, run func() error) (uint32, <-chan error) {
	t.Helper()
	result := make(chan error, 1)
	go func() { result <- run() }()
	wait, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		select {
		case err := <-result:
			t.Fatalf("operation did not wait: %v", err)
		default:
		}
		var pid uint32
		err := tx.QueryRow(wait, `select pid from pg_locks
			where not granted and $1 = any(pg_blocking_pids(pid)) limit 1`, blocker).Scan(&pid)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		return pid, result
	}
}

func (s supervisor) hold(statement string, args ...any) pgx.Tx {
	s.t.Helper()
	conn, err := pgx.Connect(ctx, s.database)
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { conn.Close(ctx) })
	tx, err := conn.Begin(ctx)
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { tx.Rollback(ctx) })
	if _, err := tx.Exec(ctx, statement, args...); err != nil {
		s.t.Fatal(err)
	}
	return tx
}

func TestQueueIsolation(t *testing.T) {
	t.Parallel()
	for _, lock := range []string{"session", "activity", "file", "agent"} {
		t.Run(lock, func(t *testing.T) {
			st := open(t)
			other := st.another()
			agent := st.agentOf("opencode")
			sender := store.Person{Issuer: "issuer", Subject: "alice"}
			session := st.sessionOf(agent.ID)
			before, err := st.Session(ctx, session)
			if err != nil {
				t.Fatal(err)
			}
			file, id := uuid.New(), uuid.New()
			if err := st.CreateFile(ctx, store.File{ID: file, AgentID: agent.ID, Name: "a", MediaType: "text/plain", Size: 1}); err != nil {
				t.Fatal(err)
			}
			free := agent
			var tx pgx.Tx
			switch lock {
			case "session":
				tx = st.hold("select id from sessions where id = $1 for update", session)
			case "activity":
				tx = st.hold("select id from sessions where id = $1 for no key update", session)
			case "file":
				tx = st.hold("select id from files where id = $1 for update", file)
			case "agent":
				free = st.agentOf("opencode")
				tx = st.hold("select id from agents where id = $1 for update", agent.ID)
			}
			const limit = 3
			message := []byte(`{"role":"user"}`)
			_, blocked := blockedBy(t, tx, tx.Conn().PgConn().PID(), func() error {
				if lock == "agent" {
					_, _, _, err := st.CreateSession(t.Context(), agent.ID, id, message, limit, nil, sender, "Refused", file)
					return err
				}
				_, _, err := st.CreateTurn(t.Context(), id, session, message, sender, "Refused", limit, file)
				return err
			})

			// The same sender can take both of its places in another session
			// while the first transaction waits on its own resources.
			live, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			opened, _, n, err := other.CreateSession(live, free.ID, uuid.New(), message, limit, nil, sender, "Alice")
			if err != nil || n != 1 {
				t.Fatalf("independent first turn: queued %d, %v", n, err)
			}
			if _, n, err := other.CreateTurn(live, uuid.New(), opened.ID, message, sender, "Alice", limit); err != nil || n != 2 {
				t.Fatalf("independent next turn: queued %d, %v", n, err)
			}
			bob := store.Person{Issuer: sender.Issuer, Subject: "bob"}
			if _, n, err := other.CreateTurn(live, uuid.New(), opened.ID, message, bob, "Bob", limit); err != nil || n != limit {
				t.Fatalf("last place: queued %d, %v", n, err)
			}
			if err := tx.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-blocked; !errors.Is(err, store.ErrQueueFull) {
				t.Fatalf("delayed turn: %v, want ErrQueueFull", err)
			}
			if _, err := st.Turn(ctx, id); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("refused turn: %v", err)
			}
			if f, err := st.File(ctx, file); err != nil || f.TurnID != nil {
				t.Fatalf("file after refusal: %+v, %v", f, err)
			}
			if name, err := st.Name(ctx, sender); err != nil || name != "Alice" {
				t.Fatalf("name after refusal: %q, %v", name, err)
			}
			sessions, err := st.Sessions(ctx, []uuid.UUID{agent.ID}, store.Listing{Limit: 2, Statuses: []string{"idle"}})
			if err != nil || len(sessions) != 1 || sessions[0].ID != session || !sessions[0].ActiveAt.Equal(before.ActiveAt) {
				t.Fatalf("session after refusal: %+v, %v", sessions, err)
			}
			st.dispatch()
			if turn, n, err := st.CreateTurn(ctx, id, session, message, sender, "Alice", limit, file); err != nil || n != limit || turn.Seq != 2 {
				t.Fatalf("reusing the file and turn ID: %+v, queued %d, %v", turn, n, err)
			}
		})
	}
}

func TestQueueLimitAfterWaiting(t *testing.T) {
	t.Parallel()
	st := open(t)
	session, other := st.session(), st.session()
	tx := st.hold("select pg_advisory_xact_lock(hashtextextended('aviary:queue:' || current_schema(), 0))")
	_, blocked := blockedBy(t, tx, tx.Conn().PgConn().PID(), func() error {
		_, _, err := st.CreateTurn(t.Context(), uuid.New(), session, nil, store.Person{}, "", 1)
		return err
	})

	// An unlimited submission skips the queue lock. The limited writer
	// must see its commit even though it already inserted its own turn.
	live, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, n, err := st.CreateTurn(live, uuid.New(), other, nil, store.Person{}, "", 0); err != nil || n != 1 {
		t.Fatalf("unlimited: queued %d, %v", n, err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-blocked; !errors.Is(err, store.ErrQueueFull) {
		t.Fatalf("limited: %v, want ErrQueueFull", err)
	}
}

func TestQueueWithOneConnection(t *testing.T) {
	t.Parallel()
	address, err := url.Parse(storetest.New(t))
	if err != nil {
		t.Fatal(err)
	}
	q := address.Query()
	q.Set("pool_max_conns", "1")
	address.RawQuery = q.Encode()
	st := storetest.Open(t, address.String())
	live, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, _, _, err := st.CreateSession(live, uuid.New(), uuid.New(), nil, 1, nil, store.Person{}, ""); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing agent: %v", err)
	}
}

func TestConcurrentQueueAndFork(t *testing.T) {
	t.Parallel()
	st := open(t)
	others := st.supervisors(8)
	for range 5 {
		session := st.session()
		const limit = 4
		numbers := make([]int, len(others))
		ids := make([]uuid.UUID, len(others))
		fork := store.Fork{ID: uuid.New(), Seq: 1, Sandbox: uuid.NewString(), SandboxUID: uuid.NewString()}
		atOnce(len(others)+1, func(i int) {
			if i == len(others) {
				if _, err := st.ForkSession(ctx, session, fork); err != nil && !errors.Is(err, store.ErrSessionBusy) {
					t.Error(err)
				}
				return
			}
			turn, _, err := others[i].CreateTurn(ctx, uuid.New(), session, nil, store.Person{}, "", limit)
			if err != nil && !errors.Is(err, store.ErrQueueFull) {
				t.Error(err)
			}
			numbers[i], ids[i] = turn.Seq, turn.ID
		})
		slices.Sort(numbers)
		if !slices.Equal(numbers, []int{0, 0, 0, 0, 2, 3, 4, 5}) {
			t.Fatalf("turn numbers: %v", numbers)
		}
		for _, id := range ids {
			if id != uuid.Nil {
				if _, _, err := st.CancelTurn(ctx, id, store.Person{}, ""); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}

func TestDelegationDuringParentEnd(t *testing.T) {
	t.Parallel()
	st := open(t)
	other := st.another()
	agent := st.agentOf("opencode")
	parent := st.running(st.sessionOf(agent.ID))

	// The caller was authenticated before the parent began committing.
	// Its replacement in the same session cannot sponsor the delayed call.
	tx := st.hold("select session_id from session_status where session_id = $1 for update", parent.SessionID)
	ending, finished := blockedBy(t, tx, tx.Conn().PgConn().PID(), func() error {
		_, err := st.FinishTurnRecord(t.Context(), st.writer, parent.Checkpoint, nil, store.Outcome{StopReason: "end_turn"})
		return err
	})
	in := store.Submission{AgentID: agent.ID, Delegation: parent.Delegate()}
	_, submitted := blockedBy(t, tx, ending, func() error {
		_, _, _, err := other.Submit(t.Context(), uuid.New(), in, 0)
		return err
	})
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if end, add := <-finished, <-submitted; end != nil || !errors.Is(add, store.ErrDelegation) {
		t.Fatalf("finish: %v, submit: %v", end, add)
	}
	st.running(parent.SessionID)
	if _, _, _, err := other.Submit(ctx, uuid.New(), in, 0); !errors.Is(err, store.ErrDelegation) {
		t.Fatal("delegated on behalf of a later turn", err)
	}
}

func TestQueueDuringUsageUpdate(t *testing.T) {
	t.Parallel()
	st := open(t)
	other := st.another()
	session := st.session()
	running := st.running(session)

	// Stop completion after it has locked the session, but before its
	// triggers update session_status and usage. A submission must wait
	// for the session without holding the status row.
	tx := st.hold("select id from turns where id = $1 for update", running.ID)
	ending, finished := blockedBy(t, tx, tx.Conn().PgConn().PID(), func() error {
		_, err := st.FinishTurnRecord(t.Context(), st.writer, running.Checkpoint, nil,
			store.Outcome{StopReason: "end_turn", Usage: &store.Usage{TotalTokens: 10}})
		return err
	})
	id := uuid.New()
	_, submitted := blockedBy(t, tx, ending, func() error {
		_, _, err := other.CreateTurn(t.Context(), id, session, nil, store.Person{}, "", 1)
		return err
	})
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if end, add := <-finished, <-submitted; end != nil || add != nil {
		t.Fatalf("finish: %v, submit: %v", end, add)
	}
	next := st.turn(id)
	got, err := st.Session(ctx, session)
	if err != nil || got.Usage.TotalTokens != 10 || !got.ActiveAt.Equal(next.CreatedAt) || next.State != store.TurnQueued {
		t.Fatalf("session after acceptance and completion: %+v, %v", got, err)
	}
}

func TestConcurrentFileClaims(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent := st.agentOf("opencode")
	session := st.sessionOf(agent.ID)
	other := st.another()
	file := func() uuid.UUID {
		t.Helper()
		id := uuid.New()
		if err := st.CreateFile(ctx, store.File{ID: id, AgentID: agent.ID, Name: "a", MediaType: "text/plain", Size: 1}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	for range 5 {
		a, b, c := file(), file(), file()
		first, second := uuid.New(), uuid.New()
		var opened, added error
		atOnce(2, func(i int) {
			if i == 0 {
				_, _, _, opened = st.CreateSession(ctx, agent.ID, first, nil, 500, nil, store.Person{}, "", a, b)
			} else {
				_, _, added = other.CreateTurn(ctx, second, session, nil, store.Person{}, "", 500, c, b, a)
			}
		})
		winner := first
		switch {
		case added == nil && errors.Is(opened, store.ErrFileTaken):
			winner = second
		case opened == nil && errors.Is(added, store.ErrFileTaken):
		default:
			t.Fatalf("new session: %v, existing session: %v", opened, added)
		}
		files, err := st.Files(ctx, []uuid.UUID{a, b, c})
		if err != nil || len(files) != 3 {
			t.Fatal(files, err)
		}
		for id, f := range files {
			if id == c && winner == first {
				if f.TurnID != nil {
					t.Fatal("losing turn kept a file")
				}
			} else if f.TurnID == nil || *f.TurnID != winner {
				t.Fatalf("file %s not claimed by %s", id, winner)
			}
		}
	}
}

func TestQueueAdmissionBeforeSandboxSleep(t *testing.T) {
	t.Parallel()
	st := open(t)
	id := st.session()
	st.sandbox(id, "awake", store.SandboxAwake)
	session, err := st.Session(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	// Hold the session as CreateTurn does, with the queue change not
	// yet visible to the Supervisor that tries to reserve sleep.
	tx := st.hold("update sessions set active_at = now() where id = $1", id)
	if _, err := tx.Exec(ctx, "insert into turns(id, session_id, seq, state) values ($1, $2, 2, 'queued')", uuid.New(), id); err != nil {
		t.Fatal(err)
	}
	other := st.another()
	_, slept := blockedBy(t, tx, tx.Conn().PgConn().PID(), func() error {
		until, err := other.BeginSandboxSleep(ctx, id, session.SandboxUID, time.Minute)
		if !until.IsZero() {
			return errors.New("reserved sleep after a turn entered the queue")
		}
		return err
	})
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-slept; err != nil {
		t.Fatal(err)
	}
}

// A sender can take just one of the last two places, even when several
// Supervisors admit the sender at once, without a name to serialize on.
func TestConcurrentSenderLimit(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent := st.agentOf("opencode")
	sender := store.Person{Issuer: "one", Subject: "alice"}
	const limit = 2
	others := st.supervisors(6)
	admitted := make(chan store.Turn, len(others))
	atOnce(len(others), func(i int) {
		_, turn, n, err := others[i].CreateSession(ctx, agent.ID, uuid.New(), nil, limit, nil, sender, "")
		if err == nil && n == 1 {
			admitted <- turn
		} else if !errors.Is(err, store.ErrSenderQueueFull) {
			t.Errorf("queued %d, %v", n, err)
		}
	})
	if len(admitted) != 1 {
		t.Fatalf("accepted %d turns, want one", len(admitted))
	}
	first := <-admitted
	sessions, err := st.Sessions(ctx, []uuid.UUID{agent.ID}, store.Listing{Limit: 10})
	if err != nil || len(sessions) != 1 || sessions[0].ID != first.SessionID {
		t.Fatalf("sessions after refusals: %+v, %v", sessions, err)
	}
	// A matching subject at another issuer is a different sender.
	second := store.Person{Issuer: "two", Subject: sender.Subject}
	if _, n, err := st.CreateTurn(ctx, uuid.New(), first.SessionID, nil, second, "", limit); err != nil || n != limit {
		t.Fatalf("last place: queued %d, %v", n, err)
	}
	if _, _, err := st.CreateTurn(ctx, uuid.New(), first.SessionID, nil, sender, "", limit); !errors.Is(err, store.ErrQueueFull) {
		t.Fatalf("both limits exceeded: %v", err)
	}
	if _, _, err := st.CancelTurn(ctx, first.ID, sender, ""); err != nil {
		t.Fatal(err)
	}
	if turn, n, err := st.CreateTurn(ctx, uuid.New(), first.SessionID, nil, sender, "", limit); err != nil || n != limit || turn.Seq != 3 {
		t.Fatalf("after cancellation: %+v, queued %d, %v", turn, n, err)
	}
}

func TestSenderLimitRollback(t *testing.T) {
	t.Parallel()
	st := open(t)
	const limit = 2
	sender := store.Person{Issuer: "issuer", Subject: "alice"}
	_, first, _, err := st.CreateSession(ctx, st.agentOf("opencode").ID, uuid.New(), nil, limit, nil, sender, "Alice")
	if err != nil {
		t.Fatal(err)
	}
	agent := st.agentOf("codex")
	session := st.sessionOf(agent.ID)
	before, err := st.Session(ctx, session)
	if err != nil {
		t.Fatal(err)
	}
	id, file := uuid.New(), uuid.New()
	if err := st.CreateFile(ctx, store.File{ID: file, AgentID: agent.ID, Name: "a", MediaType: "text/plain", Size: 1}); err != nil {
		t.Fatal(err)
	}
	add := func() (store.Turn, int, error) {
		return st.CreateTurn(ctx, id, session, nil, sender, "New name", limit, file)
	}
	if _, _, err := add(); !errors.Is(err, store.ErrSenderQueueFull) {
		t.Fatalf("same sender, different agent: %v", err)
	}
	if got, err := st.Session(ctx, session); err != nil || !got.ActiveAt.Equal(before.ActiveAt) {
		t.Fatalf("session after refusal: %+v, %v", got, err)
	}
	if name, err := st.Name(ctx, sender); err != nil || name != "Alice" {
		t.Fatalf("name after refusal: %q, %v", name, err)
	}
	if f, err := st.File(ctx, file); err != nil || f.TurnID != nil {
		t.Fatalf("file after refusal: %+v, %v", f, err)
	}
	storetest.Age(t, st.database, time.Hour, first.ID)
	if expired, err := st.ExpireTurns(ctx, time.Minute); err != nil || len(expired) != 1 || expired[0].ID != first.ID {
		t.Fatalf("expire: %+v, %v", expired, err)
	}
	if turn, n, err := add(); err != nil || n != 1 || turn.Seq != 2 {
		t.Fatalf("after expiry: %+v, queued %d, %v", turn, n, err)
	}
}

func TestSenderQueueSizes(t *testing.T) {
	t.Parallel()
	alice := store.Person{Issuer: "issuer", Subject: "alice"}
	for _, tc := range []struct {
		name            string
		sender          store.Person
		limit, accepted int
		refusal         error
	}{
		{"unlimited", alice, 0, 3, nil},
		{"one place", alice, 1, 1, store.ErrQueueFull},
		{"anonymous", store.Person{}, 3, 3, store.ErrQueueFull},
		{"one reserved", alice, 64, 63, store.ErrSenderQueueFull},
		{"two reserved", alice, 65, 63, store.ErrSenderQueueFull},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := open(t)
			session := st.session()
			for j := range tc.accepted {
				if _, n, err := st.CreateTurn(ctx, uuid.New(), session, nil, tc.sender, "", tc.limit); err != nil || n != j+1 {
					t.Fatalf("turn %d: queued %d, %v", j+1, n, err)
				}
			}
			if _, _, err := st.CreateTurn(ctx, uuid.New(), session, nil, tc.sender, "", tc.limit); !errors.Is(err, tc.refusal) {
				t.Fatalf("next turn: %v, want %v", err, tc.refusal)
			}
		})
	}
}
