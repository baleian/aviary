package store_test

import (
	"errors"
	"math"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

// routine calls what the Supervisors call for every message, every request
// from a sandbox and every sweep: it begins a session, and takes a turn of
// the session with the ID, which has no sandbox yet, through its life.
func routine(t *testing.T, st supervisor, session uuid.UUID) {
	t.Helper()
	must := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	_, first, _, err := st.CreateSession(ctx, st.agentOf("opencode").ID, uuid.New(), nil, 500, nil, store.Person{}, "")
	must("CreateSession", err)
	_, _, err = st.CancelTurn(ctx, first.ID, store.Person{}, "")
	must("CancelTurn", err)
	turn, _, err := st.CreateTurn(ctx, uuid.New(), session, nil, store.Person{}, "", 500)
	must("CreateTurn", err)
	// Read the history with a queued turn before dispatch. Older snapshots
	// can otherwise keep every intermediate version of the running turn
	// in the index reads counted for each page.
	opened, err := st.Session(ctx, session)
	must("Session", err)
	for _, check := range []struct {
		states []string
		total  int
	}{
		{nil, turn.Seq},
		{[]string{store.TurnCompleted}, turn.Seq - 1},
		{[]string{store.Waiting}, 0},
	} {
		page, err := st.History(ctx, session, store.HistoryQuery{
			Limit: 2, Budget: 1024, Tasks: &store.TaskList{AgentID: opened.AgentID, States: check.states}, Messages: true,
		})
		must("History", err)
		if page.Total != check.total || len(page.Turns) != min(2, check.total) {
			t.Fatalf("History(%v): got %d of %d, want %d of %d", check.states, len(page.Turns), page.Total, min(2, check.total), check.total)
		}
	}
	_, err = st.ExpireTurns(ctx, time.Hour)
	must("ExpireTurns", err)
	st.dispatch()
	followed, err := st.FollowTurn(ctx, turn.ID)
	must("FollowTurn", err)
	writer := uuid.New()
	claimed, err := st.ClaimTurnWriter(ctx, followed.Checkpoint, writer)
	must("ClaimTurnWriter", err)
	_, err = st.SetSandbox(ctx, session, "sandbox-1", "uid-1")
	must("SetSandbox", err)
	must("SetSandboxState", st.SetSandboxState(ctx, session, "uid-1", 1, store.SandboxAwake))
	granted, err := st.GrantTurn(ctx, writer, claimed, store.Grant{SessionID: session, Sandbox: "sandbox-1", SandboxUID: "uid-1", ExecutionID: uuid.New()}, time.Minute)
	must("GrantTurn", err)
	// The runner tells the turn before, which it left.
	before, err := st.Turns(ctx, session, turn.Seq, 1)
	must("Turns", err)
	_, _, err = st.StartTurnRecord(ctx, writer, granted, progress(1, 1, nil), &store.Remembered{Turn: before[0].ID, Left: true, Waiting: "1"})
	must("StartTurnRecord", err)
	// A message while the turn runs waits behind it, from someone who signed
	// in.
	ada := store.Person{Issuer: "https://idp.example.com", Subject: "ada"}
	behind, _, err := st.CreateTurn(ctx, uuid.New(), session, nil, ada, "Ada", 500)
	must("CreateTurn", err)
	_, err = st.NextTurns(ctx, 10)
	must("NextTurns", err)
	_, err = st.ExpireTurns(ctx, time.Hour)
	must("ExpireTurns", err)
	_, err = st.RunningTurn(ctx, session)
	must("RunningTurn", err)
	_, _, err = st.RunningProvider(ctx, session)
	must("RunningProvider", err)
	if _, _, err = st.RunningMcpServer(ctx, session, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		must("RunningMcpServer", err)
	}
	_, err = st.SessionMcpServers(ctx, []uuid.UUID{session})
	must("SessionMcpServers", err)
	_, _, err = st.SandboxOrigin(ctx, session)
	must("SandboxOrigin", err)
	st.request(turn.ID, writer, "approval.requested", `{"id":"1"}`)
	_, err = st.IdleSandboxes(ctx, 10)
	must("IdleSandboxes", err)
	_, err = st.UseSandbox(ctx, session, "uid-1", time.Second)
	must("UseSandbox", err)
	_, err = st.Waited(ctx, turn.ID)
	must("Waited", err)
	_, _, err = st.AnswerTurnRequest(ctx, turn.ID, "1", choice("m"))
	must("AnswerTurnRequest", err)
	st.request(turn.ID, writer, "approval.resolved", `{"id":"1","outcome":"selected","option_id":"once"}`)
	_, err = st.DispatchedTurns(ctx)
	must("DispatchedTurns", err)
	_, err = st.UnfinishedTurns(ctx)
	must("UnfinishedTurns", err)
	_, err = st.SessionsWithSandbox(ctx)
	must("SessionsWithSandbox", err)
	// The agent of the session has many sessions that have ended.
	_, err = st.OpenSessions(ctx, []uuid.UUID{opened.AgentID})
	must("OpenSessions", err)
	_, err = st.AgentUsage(ctx, opened.AgentID)
	must("AgentUsage", err)
	yes, no := true, false
	for _, ended := range []*bool{nil, &no, &yes} {
		for _, listing := range []store.Listing{
			{Limit: 2}, {Owner: ada, Limit: 2}, {Active: true, Limit: 2}, {Owner: ada, Active: true, Limit: 2},
		} {
			listing.Ended = ended
			_, err = st.Sessions(ctx, []uuid.UUID{opened.AgentID}, listing)
			must("Sessions", err)
		}
	}
	for _, listing := range []store.Listing{
		{Statuses: []string{"waiting"}, Active: true, Limit: 2},
		{Statuses: []string{"running", "queued"}, Active: true, Limit: 2},
		{Search: "a title", Ended: &no, Limit: 2},
	} {
		_, err = st.Sessions(ctx, []uuid.UUID{opened.AgentID}, listing)
		must("Sessions", err)
	}
	_, err = st.SessionStats(ctx, []uuid.UUID{opened.AgentID}, store.StatsScope{AllAnswers: true})
	must("SessionStats", err)
	_, err = st.RecentSessions(ctx, []uuid.UUID{opened.AgentID}, store.StatsScope{AllAnswers: true}, 20)
	must("RecentSessions", err)
	_, err = st.SandboxCounts(ctx)
	must("SandboxCounts", err)
	_, err = st.Turns(ctx, session, math.MaxInt32, 1)
	must("Turns", err)
	_, err = st.LastTurns(ctx, []uuid.UUID{session})
	must("LastTurns", err)
	_, err = st.Turn(ctx, turn.ID)
	must("Turn", err)
	must("SetSessionTitle", st.SetSessionTitle(ctx, session, "A title"))
	st.finishRecord(turn.ID, writer, store.Outcome{StopReason: "end_turn", Usage: &store.Usage{TotalTokens: 3, InputTokens: 2, OutputTokens: 1}})
	_, err = st.Files(ctx, []uuid.UUID{uuid.New()})
	must("Files", err)
	_, err = st.UnnamedFiles(ctx, time.Now(), 10)
	must("UnnamedFiles", err)
	_, err = st.ExpiredSnapshots(ctx, 10)
	must("ExpiredSnapshots", err)
	_, err = st.TurnItems(ctx, turn.ID)
	must("TurnItems", err)
	_, err = st.ItemsOf(ctx, []uuid.UUID{turn.ID, behind.ID})
	must("ItemsOf", err)
	_, err = st.Name(ctx, ada)
	must("Name", err)
	_, err = st.TurnHarness(ctx, turn.ID)
	must("TurnHarness", err)
	_, _, err = st.CancelTurn(ctx, behind.ID, store.Person{}, "")
	must("CancelTurn", err)
	_, err = st.EndSession(ctx, session, "")
	must("EndSession", err)
	// A session that has ended is deleted, with what it has.
	_, err = st.EndSession(ctx, first.SessionID, "")
	must("EndSession", err)
	must("DeleteSession", st.DeleteSession(ctx, first.SessionID))
	_, err = st.ClaimSessionCleanup(ctx, nil, 100, time.Minute)
	must("ClaimSessionCleanup", err)
}

// What the Supervisors do for every message, request and sweep finds the
// unfinished turns and the sessions with a sandbox through indexes: it reads
// neither the sessions nor the turns from end to end, however many of them
// have ended, nor the history of a session or of its agent.
func TestRoutineSkipsEndedRecords(t *testing.T) {
	t.Parallel()
	// The routine runs in a session of an agent with many ended sessions,
	// after a history of this many turns.
	const history = 2000
	long := uuid.New()
	database := storetest.New(t)
	storetest.Exec(t, database, `
		with provider as (
			insert into providers (id, name, url)
			values (gen_random_uuid(), 'ended', 'https://api.example.com/v1') returning id
		), agent as (
			insert into agents (id, name, harness, provider_id, model)
			select gen_random_uuid(), 'ended', 'opencode', id, 'a-model' from provider returning id
		), session as (
			insert into sessions (id, agent_id, ended_at)
			select gen_random_uuid(), agent.id, now() from agent, generate_series(1, 20000) returning id
		), long as (
			insert into sessions (id, agent_id) select $1, agent.id from agent returning id
		), history as (
			insert into turns (id, session_id, seq, state, dispatched_at, started_at, ended_at)
			select gen_random_uuid(), long.id, n, 'completed', now(), now(), now() from long, generate_series(1, $2::integer) as n
		)
		insert into turns (id, session_id, seq, state, ended_at)
		select gen_random_uuid(), id, 1, 'completed', now() from session`, long, history)
	storetest.Exec(t, database, "analyze")
	storetest.Exec(t, database, "select pg_stat_reset()")

	st, err := store.Open(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	routine(t, supervisor{Store: st, t: t, database: database}, long)
	// A connection adds what it read to the statistics when it closes.
	st.Close()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		others := rows(t, database, "select count(*) from pg_stat_activity where datname = current_database() and pid <> pg_backend_pid()")
		if others[0] == "0" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s connections to the database are still open", others[0])
		}
	}
	const growing = "relname in ('sessions', 'turns')"
	if counted := rows(t, database, "select relname from pg_stat_user_tables where idx_scan > 0 and "+growing); len(counted) != 2 {
		t.Fatalf("the statistics count index scans of %v, want of both tables", counted)
	}
	if read := rows(t, database, "select relname from pg_stat_user_tables where seq_scan > 0 and "+growing); len(read) != 0 {
		t.Errorf("the routine read %v from end to end", read)
	}
	// Through the indexes, it reads far less than the session's history.
	read := rows(t, database, "select coalesce(sum(idx_tup_read), 0)::bigint from pg_stat_user_indexes where "+growing)
	if entries, err := strconv.Atoi(read[0]); err != nil || entries > history/4 {
		t.Errorf("the routine read %s entries of the indexes of the sessions and the turns, want at most %d", read[0], history/4)
	}
}
