package store_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

func TestNextTurnsSharesEachGroupBeforeLimit(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent := st.agentOf("opencode")
	var lastAlice uuid.UUID
	for _, awake := range []bool{false, true} {
		for _, who := range []string{"alice", "alice", "alice", "bob"} {
			session, _, _, err := st.CreateSession(ctx, agent.ID, uuid.New(), nil, 0, nil, store.Person{Issuer: "issuer", Subject: who}, "")
			if err != nil {
				t.Fatal(err)
			}
			if awake {
				st.sandbox(session.ID, uuid.NewString(), store.SandboxAwake)
				if who == "alice" {
					lastAlice = session.ID
				}
			}
		}
	}
	// Alice can continue on her most recently queued sandbox even at her limit.
	last, err := st.Session(ctx, lastAlice)
	if err != nil {
		t.Fatal(err)
	}
	token, err := st.ReserveWorkspace(ctx, last.Owner, last.ID, last.SandboxUID, 1, time.Minute)
	if err != nil || token == uuid.Nil {
		t.Fatal(token, err)
	}
	got, err := st.NextTurns(ctx, 2, 0)
	if err != nil || len(got) != 4 {
		t.Fatalf("NextTurns = %+v, %v", got, err)
	}
	count := map[string]int{}
	for _, next := range got {
		if st.turn(next.TurnID).Sender.Subject == "bob" {
			count[next.SandboxState]++
		} else if next.SandboxState == store.SandboxAwake && next.SessionID != last.ID {
			t.Fatal("missed a reusable worker place", next.SessionID)
		}
	}
	if count[""] != 1 || count[store.SandboxAwake] != 1 {
		t.Fatalf("Bob's candidates: %v, want one per group", count)
	}
	if err := st.ReleaseWorkerPlace(ctx, token); err != nil {
		t.Fatal(err)
	}
	ordinary, err := st.NextTurns(ctx, 2, 0)
	if err != nil || len(ordinary) != 4 {
		t.Fatal(ordinary, err)
	}
	for _, next := range ordinary {
		if next.SessionID == last.ID {
			t.Fatal("released place still preferred")
		}
	}
}

// A pass does not try senders whose sessions hold all their places. A turn
// that goes on in one of these sessions needs no other, and one that waits
// for a person can make room.
func TestNextTurnsWithoutPlaces(t *testing.T) {
	t.Parallel()
	st := open(t)
	alice, bob := store.Person{Issuer: "issuer", Subject: "alice"}, store.Person{Issuer: "issuer", Subject: "bob"}
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	busy := st.sessionAs(alice)
	r := st.startActivity(busy, pos)
	running := st.running(st.sessionAs(alice))
	st.queue(st.sessionAs(alice))
	others := st.queue(st.sessionAs(bob))
	anyone := st.queue(st.session())
	check := func(places int, want ...uuid.UUID) {
		t.Helper()
		next, err := st.NextTurns(ctx, 10, places)
		if err != nil {
			t.Fatal(err)
		}
		got := map[uuid.UUID]bool{}
		for _, turn := range next {
			got[turn.TurnID] = true
		}
		for _, id := range append(want, others.ID, anyone.ID) {
			if !got[id] {
				t.Fatalf("%d places: left out %s of %+v", places, id, next)
			}
		}
		if len(next) != len(want)+2 {
			t.Fatalf("%d places: %d turns, want %d", places, len(next), len(want)+2)
		}
	}
	waiting, err := st.NextTurns(ctx, 10, 0)
	if err != nil || len(waiting) != 3 {
		t.Fatal(waiting, err)
	}
	var third uuid.UUID
	for _, turn := range waiting {
		if turn.Sender == alice {
			third = turn.TurnID
		}
	}
	check(3, third)
	check(2)

	// Her background work goes on, beside which the session's next turn runs.
	begun := st.saveActivity(st.claimActivity(busy), activity(pos, 1, 1, r.ID, "subagent.update", `{"sessionId":"child","state":{"state":"running"}}`))
	if err := st.finishActivity(r, begun.SessionPosition); err != nil {
		t.Fatal(err)
	}
	check(2, st.queue(busy).ID)

	storetest.Exec(t, st.database, "update turns set waiting_since = now() where id = $1", running.ID)
	if next, err := st.NextTurns(ctx, 10, 2); err != nil || len(next) != 4 {
		t.Fatal("with a turn that waits for her", next, err)
	}
	// Once that one sleeps it has no place to give.
	storetest.Exec(t, st.database, "update sessions set sandbox_state = 'asleep' where id = $1", running.SessionID)
	check(1, waitingIn(t, st, busy))
}

// waitingIn returns the turn in the session's queue.
func waitingIn(t *testing.T, st supervisor, session uuid.UUID) uuid.UUID {
	t.Helper()
	turns, err := st.Turns(ctx, session, 1<<30, 1)
	if err != nil || len(turns) != 1 || turns[0].State != store.TurnQueued {
		t.Fatal(turns, err)
	}
	return turns[0].ID
}

func TestWorkerPlaceFencesAndRotation(t *testing.T) {
	t.Parallel()
	st := open(t)
	other := st.another()
	agent := st.agentOf("opencode")
	alice := store.Person{Issuer: "test", Subject: "alice"}
	bob := store.Person{Issuer: "test", Subject: "bob"}
	for _, who := range []store.Person{alice, alice, alice, bob, bob} {
		if _, _, _, err := st.CreateSession(ctx, agent.ID, uuid.New(), nil, 0, nil, who, ""); err != nil {
			t.Fatal(err)
		}
	}
	head := func() store.QueuedTurn {
		t.Helper()
		rows, err := other.NextTurns(ctx, 1, 0)
		if err != nil || len(rows) != 1 {
			t.Fatalf("head: %+v, %v", rows, err)
		}
		return rows[0]
	}
	first := head()
	if at, err := other.DispatchTurn(ctx, first.TurnID); err != nil || !at.IsZero() {
		t.Fatal("unreserved dispatch", at, err)
	}
	stale, err := st.ReserveWorkerPlace(ctx, alice, first.SessionID, &first, 1, 0)
	if err != nil || stale == uuid.Nil {
		t.Fatal(stale, err)
	}
	token, err := other.ReserveWorkerPlace(ctx, alice, first.SessionID, &first, 1, time.Minute)
	if err != nil || token == uuid.Nil {
		t.Fatal(token, err)
	}
	if ok, err := st.RenewWorkerPlace(ctx, stale, time.Minute); err != nil || ok {
		t.Fatal("stale renewal", err)
	}
	if err := st.ReleaseWorkerPlace(ctx, stale); err != nil {
		t.Fatal(err)
	}
	if at, err := st.DispatchReserved(ctx, first.TurnID, false, &stale); err != nil || !at.IsZero() {
		t.Fatal("stale dispatch", at, err)
	}
	next := st.sessionAs(alice)
	checkFull := func() {
		t.Helper()
		if token, err := st.ReserveWorkerPlace(ctx, alice, next, nil, 1, time.Minute); token != uuid.Nil || !errors.Is(err, store.ErrWorkerLimit) {
			t.Fatalf("expected full sender, got %v %v", token, err)
		}
	}
	checkFull()
	if at, err := other.DispatchReserved(ctx, first.TurnID, false, &token); err != nil || at.IsZero() {
		t.Fatal(at, err)
	}
	checkFull()
	if next := head(); next.Sender != bob {
		t.Fatal("Alice took a second turn before Bob", next)
	}
	st.authorize(first.TurnID)
	checkFull()
	st.end(first.TurnID, store.Outcome{StopReason: "end_turn"})
	if token, err := other.ReserveWorkerPlace(ctx, alice, next, nil, 1, time.Minute); err != nil || token == uuid.Nil {
		t.Fatal(token, err)
	}
}

func TestConcurrentWorkerReservations(t *testing.T) {
	t.Parallel()
	st := open(t)
	peers := st.supervisors(8)
	sender := store.Person{Issuer: "issuer", Subject: "same"}
	sessions := make([]uuid.UUID, len(peers))
	for i := range sessions {
		sessions[i] = st.sessionAs(sender)
	}
	var won atomic.Int32
	atOnce(len(peers), func(i int) {
		token, err := peers[i].ReserveWorkerPlace(ctx, sender, sessions[i], nil, 3, time.Minute)
		if err == nil && token != uuid.Nil {
			won.Add(1)
		} else if token != uuid.Nil || !errors.Is(err, store.ErrWorkerLimit) {
			t.Error(token, err)
		}
	})
	if won.Load() != 3 {
		t.Errorf("reserved %d, want 3", won.Load())
	}
	sender.Issuer = "other"
	if token, err := st.ReserveWorkerPlace(ctx, sender, st.sessionAs(sender), nil, 3, time.Minute); err != nil || token == uuid.Nil {
		t.Fatal(token, err)
	}
}

// A person has work from their message on, while its turn waits as well as
// while it runs, until the background work that it leaves is over. An open
// terminal is no work.
func TestIsWorking(t *testing.T) {
	t.Parallel()
	s := open(t)
	alice := store.Person{Issuer: "issuer", Subject: "alice"}
	check := func(when string, want bool) {
		t.Helper()
		for who, want := range map[store.Person]bool{alice: want, {Issuer: "issuer", Subject: "bob"}: false, {Issuer: "another", Subject: "alice"}: false} {
			if got, err := s.IsWorking(ctx, who); err != nil || got != want {
				t.Errorf("%s: %s of %s works = %t, %v, want %t", when, who.Subject, who.Issuer, got, err, want)
			}
		}
	}
	session := s.sessionAs(alice)
	check("before the message", false)
	queued := s.queue(session)
	check("the turn waits", true)
	if _, _, err := s.CancelTurn(ctx, queued.ID, alice, ""); err != nil {
		t.Fatal(err)
	}
	check("the turn was cancelled", false)

	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	turn := s.startActivity(session, pos)
	check("the turn runs", true)
	r := s.saveActivity(s.claimActivity(session), activity(pos, 1, 1, turn.ID, "terminal.update", `{"terminalId":"job"}`))
	if err := s.finishActivity(turn, r.SessionPosition); err != nil {
		t.Fatal(err)
	}
	check("a command goes on after the turn", true)
	s.saveActivity(r, activity(pos, 2, 1, turn.ID, "terminal.update", `{"terminalId":"job","exitStatus":{}}`))
	check("the agent can still respond to its end", true)
	storetest.Exec(t, s.database, "update session_receivers set tail_until = now() - interval '1 second'")
	check("all is over", false)

	current, err := s.Session(ctx, session)
	if err != nil {
		t.Fatal(err)
	}
	if token, err := s.ReserveWorkspace(ctx, alice, session, current.SandboxUID, 1, time.Minute); err != nil || token == uuid.Nil {
		t.Fatal("open a terminal", token, err)
	}
	check("a terminal is open", false)
}

func TestWorkerPlaceRequiresOpenSession(t *testing.T) {
	t.Parallel()
	st := open(t)
	sender := store.Person{Issuer: "issuer", Subject: "alice"}
	reserve := func(id uuid.UUID, want bool) uuid.UUID {
		t.Helper()
		token, err := st.ReserveWorkerPlace(ctx, sender, id, nil, 1, time.Minute)
		if err != nil || (token != uuid.Nil) != want {
			t.Fatalf("reservation for %v = %v, %v, want granted %t", id, token, err, want)
		}
		return token
	}
	reserve(uuid.New(), false)
	if token, err := st.ReserveWorkerPlace(ctx, sender, st.session(), nil, 1, time.Minute); token != uuid.Nil || !errors.Is(err, store.ErrNotOwner) {
		t.Fatal("reserved another session", token, err)
	}
	id := st.sessionAs(sender)
	token := reserve(id, true)
	if _, err := st.EndSession(ctx, id, ""); err != nil {
		t.Fatal(err)
	}
	reserve(id, false)
	if err := st.DeleteSession(ctx, id); err != nil {
		t.Fatal(err)
	}
	reserve(id, false)
	if renewed, err := st.RenewWorkerPlace(ctx, token, time.Minute); err != nil || renewed {
		t.Fatal("renewed a deleted session", renewed, err)
	}
	reserve(st.sessionAs(sender), true)
	if err := st.ReleaseWorkerPlace(ctx, token); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteSessionDuringWorkspaceRelease(t *testing.T) {
	t.Parallel()
	st := open(t)
	other := st.another()
	id := st.session()
	st.sandbox(id, "actor", store.SandboxAwake)
	session, err := st.Session(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	token, err := st.ReserveWorkspace(ctx, store.Person{}, id, session.SandboxUID, 0, time.Minute)
	if err != nil || token == uuid.Nil {
		t.Fatal(token, err)
	}
	if _, err := st.EndSession(ctx, id, ""); err != nil {
		t.Fatal(err)
	}
	// Pause deletion after it locks the session, before it removes leases.
	tx := st.hold("select id from turns where session_id=$1 for update", id)
	pid, deleted := blockedBy(t, tx, tx.Conn().PgConn().PID(), func() error {
		return st.DeleteSession(t.Context(), id)
	})
	_, released := blockedBy(t, tx, pid, func() error {
		return other.ReleaseWorkerPlace(t.Context(), token)
	})
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if a, b := <-deleted, <-released; a != nil || b != nil {
		t.Fatalf("delete: %v, release: %v", a, b)
	}
}

func TestReclaimAndReservationExcludeEachOther(t *testing.T) {
	t.Parallel()
	st := open(t)
	other := st.another()
	who := store.Person{Issuer: "issuer", Subject: "alice"}
	session, _, _, err := st.CreateSession(ctx, st.agentOf("opencode").ID, uuid.New(), nil, 0, nil, who, "")
	if err != nil {
		t.Fatal(err)
	}
	st.sandbox(session.ID, "warm", store.SandboxAwake)
	next, err := st.NextTurns(ctx, 1, 0)
	if err != nil || len(next) != 1 {
		t.Fatal(err, next)
	}
	turn := next[0]
	reserve := func() uuid.UUID {
		t.Helper()
		token, err := other.ReserveWorkerPlace(ctx, who, session.ID, &turn, 1, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	if idle, err := st.IdleSandboxes(ctx, 1); err != nil || len(idle) != 0 {
		t.Fatal("ordinary idle sleep", idle, err)
	}
	until, err := st.BeginReclaim(ctx, session.ID, turn.SandboxUID, time.Minute)
	if err != nil || until.IsZero() || reserve() != uuid.Nil {
		t.Fatal("sleep lost its reservation", err)
	}
	head, err := st.EndSandboxSleep(ctx, session.ID, turn.SandboxUID, until)
	if err != nil || head.State != store.TurnQueued || head.ID != turn.TurnID {
		t.Fatal("missed wake", head, err)
	}
	if reserve() == uuid.Nil {
		t.Fatal("did not reserve")
	}
	if until, err := st.BeginReclaim(ctx, session.ID, turn.SandboxUID, time.Minute); err != nil || !until.IsZero() {
		t.Fatal("reclaimed during placement", err)
	}
}

func TestWorkspaceLeasesFollowTheActor(t *testing.T) {
	t.Parallel()
	st := open(t)
	other := st.another()
	id := st.session()
	st.sandbox(id, "actor", store.SandboxAwake)
	session, err := st.Session(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	uid := session.SandboxUID
	alice := store.Person{Issuer: "issuer", Subject: "alice"}
	bob := store.Person{Issuer: "issuer", Subject: "bob"}
	openHandle := func(who store.Person) uuid.UUID {
		t.Helper()
		token, err := st.ReserveWorkspace(ctx, who, id, uid, 1, time.Minute)
		if err != nil || token == uuid.Nil {
			t.Fatal("open", token, err)
		}
		return token
	}
	closeHandle := func(token uuid.UUID) {
		t.Helper()
		if err := other.ReleaseWorkerPlace(ctx, token); err != nil {
			t.Fatal(err)
		}
	}
	check := func(held, aliceHasRoom bool) {
		t.Helper()
		if _, got, err := other.SandboxOrigin(ctx, id); err != nil || got != held {
			t.Fatalf("held = %t, %v, want %t", got, err, held)
		}
		if room, err := other.HasWorkerRoom(ctx, alice, uuid.New(), 1); err != nil || room != aliceHasRoom {
			t.Fatalf("Alice has room = %t, %v, want %t", room, err, aliceHasRoom)
		}
		if held {
			if until, err := other.BeginReclaim(ctx, id, uid, time.Minute); err != nil || !until.IsZero() {
				t.Fatal("slept with live handle", until, err)
			}
		}
	}
	a1, a2, b, anonymous := openHandle(alice), openHandle(alice), openHandle(bob), openHandle(store.Person{})
	closeHandle(a1)
	check(true, false)
	if ok, err := other.RenewWorkerPlace(ctx, a2, time.Minute); err != nil || !ok {
		t.Fatal("renew", ok, err)
	}
	closeHandle(a2)
	check(true, true)
	closeHandle(b)
	check(true, true)
	closeHandle(anonymous)
	check(false, true)
	// A dead Supervisor can neither renew a lost handle nor release its
	// successor. Reclamation does not wait for the cleanup sweep.
	lost := openHandle(alice)
	storetest.Exec(t, st.database, "update worker_places set expires_at=now()-interval '1 second' where token=$1", lost)
	check(false, true)
	if ok, err := other.RenewWorkerPlace(ctx, lost, time.Minute); err != nil || ok {
		t.Fatal("renewed expired handle", err)
	}
	// A sweep skips a busy session. The expired handle must neither
	// occupy a place nor keep the next sweep from removing it.
	tx := st.hold("select id from sessions where id=$1 for update", id)
	sweep, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := other.DropExpiredPlaces(sweep); err != nil {
		t.Fatal(err)
	}
	if got := rows(t, st.database, "select token::text from worker_places"); len(got) != 1 || got[0] != lost.String() {
		t.Fatal("swept a busy session", got)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := other.DropExpiredPlaces(ctx); err != nil {
		t.Fatal(err)
	}
	if got := rows(t, st.database, "select token::text from worker_places"); len(got) != 0 {
		t.Fatal("retained expired handle", got)
	}
	stale := openHandle(alice)
	closeHandle(lost)
	check(true, false)
	if ok, err := st.ClearSandbox(ctx, id, "actor", uid); err != nil || !ok {
		t.Fatal("clear", ok, err)
	}
	st.sandbox(id, "actor", store.SandboxAwake)
	check(false, true)
	if ok, err := other.RenewWorkerPlace(ctx, stale, time.Minute); err != nil || ok {
		t.Fatal("renewed old UID", err)
	}
	current, err := st.Session(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	uid = current.SandboxUID
	fresh := openHandle(alice)
	closeHandle(stale)
	check(true, false)
	closeHandle(fresh)
	until, err := other.BeginReclaim(ctx, id, uid, time.Minute)
	if err != nil || until.IsZero() {
		t.Fatal("last close did not free sandbox", err)
	}
	if token, err := st.ReserveWorkspace(ctx, alice, id, uid, 1, time.Minute); err != nil || token != uuid.Nil {
		t.Fatal("use during sleep", token, err)
	}
	check(false, true)
}
