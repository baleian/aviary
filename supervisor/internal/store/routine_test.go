package store_test

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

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
	ada := store.Person{Issuer: "https://idp.example.com", Subject: "ada"}
	_, first, _, err := st.CreateSession(ctx, st.agentOf("opencode").ID, uuid.New(), nil, 500, nil, ada, "Ada")
	must("CreateSession", err)
	_, _, err = st.CancelTurn(ctx, first.ID, store.Person{}, "")
	must("CancelTurn", err)
	turn, _, err := st.CreateTurn(ctx, uuid.New(), session, nil, store.Person{}, "", 500)
	must("CreateTurn", err)
	opened, err := st.Session(ctx, session)
	must("Session", err)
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
	_, err = st.FirstUnfinished(ctx, session)
	must("FirstUnfinished", err)
	granted, err := st.GrantTurn(ctx, writer, claimed, store.Grant{SessionID: session, Sandbox: "sandbox-1", SandboxUID: "uid-1", ExecutionID: uuid.New()}, time.Minute)
	must("GrantTurn", err)
	// The runner tells the turn before, which it left.
	before, err := st.Turns(ctx, session, turn.Seq, 1)
	must("Turns", err)
	_, _, err = st.StartTurnRecord(ctx, writer, granted, progress(1, 1, nil), &store.Remembered{Turn: before[0].ID, Left: true, Waiting: "1"})
	must("StartTurnRecord", err)
	behind, _, err := st.CreateTurn(ctx, uuid.New(), session, nil, store.Person{}, "", 500)
	must("CreateTurn", err)
	_, err = st.NextTurns(ctx, 10)
	must("NextTurns", err)
	_, err = st.ExpireTurns(ctx, time.Hour)
	must("ExpireTurns", err)
	_, err = st.SandboxCaller(ctx, session)
	must("SandboxCaller", err)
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
			{Limit: 2}, {Owner: ada, Limit: 2}, {Order: store.LatestActiveFirst, Limit: 2}, {Owner: ada, Order: store.LatestActiveFirst, Limit: 2},
		} {
			listing.Ended = ended
			_, err = st.Sessions(ctx, []uuid.UUID{opened.AgentID}, listing)
			must("Sessions", err)
		}
	}
	for _, listing := range []store.Listing{
		{Statuses: []string{"waiting"}, Order: store.LatestActiveFirst, Limit: 2},
		{Statuses: []string{"running", "queued"}, Order: store.LatestActiveFirst, Limit: 2},
		{Order: store.LongestWaitingFirst, Limit: 2},
		{Search: "a title", Ended: &no, Limit: 2},
	} {
		_, err = st.Sessions(ctx, []uuid.UUID{opened.AgentID}, listing)
		must("Sessions", err)
	}
	_, err = st.SessionStats(ctx, []uuid.UUID{opened.AgentID}, store.StatsScope{})
	must("SessionStats", err)
	_, err = st.RecentSessions(ctx, []uuid.UUID{opened.AgentID}, store.StatsScope{}, 20)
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
	_, err = st.TurnItems(ctx, turn.ID)
	must("TurnItems", err)
	_, err = st.ItemsOf(ctx, []uuid.UUID{turn.ID, behind.ID})
	must("ItemsOf", err)
	_, err = st.Name(ctx, ada)
	must("Name", err)
	_, err = st.TurnHarness(ctx, turn.ID)
	must("TurnHarness", err)
	_, err = st.OpenWork(ctx, session)
	must("OpenWork", err)
	if _, err = st.LastResponse(ctx, session); !errors.Is(err, store.ErrNotFound) {
		must("LastResponse", err)
	}
	_, err = st.OpenApprovals(ctx, session)
	must("OpenApprovals", err)
	_, err = st.TracksWork(ctx, session)
	must("TracksWork", err)
	_, err = st.Responses(ctx, session, []uuid.UUID{turn.ID, behind.ID}, uuid.Max, 10)
	must("Responses", err)
	_, err = st.Background(ctx, []uuid.UUID{session})
	must("Background", err)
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
	st := open(t)
	session := seedHistory(t, st.database, 2000)
	// Keep old row versions visible regardless of other tests running in parallel.
	tx := st.hold("set transaction isolation level repeatable read")
	if _, err := tx.Exec(ctx, "select pg_current_snapshot()"); err != nil {
		t.Fatal(err)
	}
	reads := indexReads(t, st.database, []string{"sessions", "turns"}, func(reader supervisor) { routine(t, reader, session) })
	if reads > 500 {
		t.Errorf("the routine read %d index entries, want at most 500", reads)
	}
}

// Keep the page size and filters fixed while growing the history. Measure
// state transitions separately: an old snapshot can keep several index
// entries for the same turn, even on a page of just two tasks.
func TestTaskPageReads(t *testing.T) {
	t.Parallel()
	t.Run("current", func(t *testing.T) { testTaskPageReads(t, false) })
	t.Run("held", func(t *testing.T) { testTaskPageReads(t, true) })
}

func testTaskPageReads(t *testing.T, held bool) {
	const small, large = 2000, 20000
	st := open(t)
	session := seedHistory(t, st.database, small)
	opened, err := st.Session(ctx, session)
	if err != nil {
		t.Fatal(err)
	}
	pages := func(label string, total, completed, waiting int) int {
		t.Helper()
		reads := indexReads(t, st.database, []string{"sessions", "turns"}, func(reader supervisor) {
			checkTaskPage(t, reader, opened, nil, total)
			checkTaskPage(t, reader, opened, []string{store.TurnCompleted}, completed)
			checkTaskPage(t, reader, opened, []string{store.Waiting}, waiting)
		})
		t.Logf("%s: %d turns, %d index entries", label, total, reads)
		if reads > 128 {
			t.Errorf("%s: read %d index entries for three pages, want at most 128", label, reads)
		}
		return reads
	}

	before := pages("completed", small, small, 0)
	storetest.Exec(t, st.database, `
		insert into turns (id, session_id, seq, state, dispatched_at, started_at, ended_at)
		select gen_random_uuid(), $1, n, 'completed', now(), now(), now()
		from generate_series($2::integer, $3::integer, -1) as n`, session, large, small+1)
	storetest.Exec(t, st.database, "analyze")
	if after := pages("completed", large, large, 0); after > 2*before {
		t.Errorf("10x the history grew page reads from %d to %d index entries", before, after)
	}

	turn := st.queue(session)
	pages("queued", turn.Seq, large, 0)
	if held {
		tx := st.hold("set transaction isolation level repeatable read")
		queued := func() {
			t.Helper()
			var state string
			if err := tx.QueryRow(ctx, "select state from turns where id=$1", turn.ID).Scan(&state); err != nil || state != store.TurnQueued {
				t.Fatal("old snapshot", state, err)
			}
		}
		queued()
		defer queued()
	}
	st.dispatch()
	st.authorize(turn.ID)
	cp := st.record(turn.ID).Checkpoint
	if _, _, err := st.StartTurnRecord(ctx, st.writer, cp, progress(1, 1, nil), nil); err != nil {
		t.Fatal(err)
	}
	st.request(turn.ID, st.writer, "approval.requested", `{"id":"1"}`)
	pages("approval", turn.Seq, large, 1)
	if _, _, err := st.AnswerTurnRequest(ctx, turn.ID, "1", choice("m")); err != nil {
		t.Fatal(err)
	}
	pages("answer", turn.Seq, large, 0)
	st.request(turn.ID, st.writer, "approval.resolved", `{"id":"1","outcome":"selected","option_id":"once"}`)
	st.end(turn.ID, store.Outcome{StopReason: "end_turn"})
	pages("finish", turn.Seq, turn.Seq, 0)
}

func checkTaskPage(t *testing.T, st supervisor, session store.Session, states []string, total int) {
	t.Helper()
	const limit = 2
	page, err := st.History(ctx, session.ID, store.HistoryQuery{
		Limit: limit, Tasks: &store.TaskList{AgentID: session.AgentID, States: states}, Messages: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != total || len(page.Turns) != min(limit, total) || page.More != (total > limit) {
		t.Fatalf("History(%v): got %d of %d, more=%t, want %d of %d", states, len(page.Turns), page.Total, page.More, min(limit, total), total)
	}
}

func seedHistory(t *testing.T, database string, history int) uuid.UUID {
	t.Helper()
	// Place the long session among many short ones. A plan based on the
	// average session length can otherwise pass by chance.
	long := uuid.MustParse("80000000-0000-4000-8000-000000000001")
	storetest.Exec(t, database, `
		with provider as (
			insert into providers (id, space_id, name, url)
			select gen_random_uuid(), id, 'ended', 'https://api.example.com/v1' from spaces returning id, space_id
		), agent as (
			insert into agents (id, space_id, name, harness, provider_id, model)
			select gen_random_uuid(), space_id, 'ended', 'opencode', id, 'a-model' from provider returning id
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
	return long
}

// indexReads returns how many index entries of the tables run reads. It must
// use an index of each and scan none of them.
func indexReads(t *testing.T, database string, tables []string, run func(supervisor)) int {
	t.Helper()
	stats, err := pgx.Connect(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	defer stats.Close(ctx)
	if _, err := stats.Exec(ctx, "select pg_stat_reset()"); err != nil {
		t.Fatal(err)
	}
	// Older PostgreSQL versions publish statistics asynchronously. Observe
	// the reset before running the workload, then wait for the reader's report.
	wait := func(empty bool) int {
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			var indexed, scans, entries int
			err := stats.QueryRow(ctx, `
				select count(*) filter (where idx_scan > 0), sum(seq_scan),
				       (select sum(idx_tup_read) from pg_stat_user_indexes where relname = any($1))
				from pg_stat_user_tables where relname = any($1)`, tables).Scan(&indexed, &scans, &entries)
			if err != nil {
				t.Fatal(err)
			}
			if empty {
				if indexed == 0 && scans == 0 && entries == 0 {
					return 0
				}
			} else if scans > 0 {
				t.Fatalf("read one of %v from end to end %d times", tables, scans)
			} else if indexed == len(tables) && entries > 0 {
				return entries
			}
			if time.Now().After(deadline) {
				t.Fatalf("waiting for index statistics (empty=%t): %d tables, %d scans, %d entries", empty, indexed, scans, entries)
			}
		}
	}
	wait(true)
	st := storetest.Open(t, database)
	run(supervisor{Store: st, t: t, database: database})
	st.Close()
	return wait(false)
}
