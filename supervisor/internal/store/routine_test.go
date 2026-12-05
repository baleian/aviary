package store_test

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

// routine takes a new session through a turn, calling on the way what the
// Supervisors call for every message, every request from a sandbox and every
// sweep.
func routine(t *testing.T, st supervisor) {
	t.Helper()
	must := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	session, turn, _, err := st.CreateSession(ctx, st.agentOf("opencode").ID, uuid.New(), 500, nil, store.Person{})
	must("CreateSession", err)
	_, err = st.ExpireTurns(ctx, time.Hour)
	must("ExpireTurns", err)
	st.dispatch()
	_, err = st.FollowTurn(ctx, turn.ID)
	must("FollowTurn", err)
	_, err = st.SetSandbox(ctx, session.ID, "", "sandbox-1")
	must("SetSandbox", err)
	must("SetSandboxState", st.SetSandboxState(ctx, session.ID, "sandbox-1", store.SandboxAwake))
	_, _, err = st.StartTurn(ctx, turn.ID)
	must("StartTurn", err)
	_, err = st.RunningTurn(ctx, session.ID)
	must("RunningTurn", err)
	_, _, err = st.RunningProvider(ctx, session.ID)
	must("RunningProvider", err)
	if _, _, err = st.RunningMcpServer(ctx, session.ID, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		must("RunningMcpServer", err)
	}
	_, err = st.LastDispatchedTurn(ctx, session.ID)
	must("LastDispatchedTurn", err)
	must("BeginWaiting", st.BeginWaiting(ctx, turn.ID))
	_, err = st.IdleSandboxes(ctx, 10)
	must("IdleSandboxes", err)
	_, err = st.Waited(ctx, turn.ID)
	must("Waited", err)
	_, _, err = st.EndWaiting(ctx, turn.ID)
	must("EndWaiting", err)
	_, err = st.DispatchedTurns(ctx)
	must("DispatchedTurns", err)
	_, err = st.UnfinishedTurns(ctx)
	must("UnfinishedTurns", err)
	_, err = st.SessionsWithSandbox(ctx)
	must("SessionsWithSandbox", err)
	_, err = st.SandboxCounts(ctx)
	must("SandboxCounts", err)
	_, err = st.Turns(ctx, session.ID, math.MaxInt32, 1)
	must("Turns", err)
	_, err = st.LastTurns(ctx, []uuid.UUID{session.ID})
	must("LastTurns", err)
	_, err = st.Turn(ctx, turn.ID)
	must("Turn", err)
	must("SetSessionTitle", st.SetSessionTitle(ctx, session.ID, "A title"))
	must("SetFinished", st.SetFinished(ctx, turn.ID, "end_turn", nil))
	st.end(turn.ID, true, store.Failure{})
	_, err = st.TurnHarness(ctx, turn.ID)
	must("TurnHarness", err)
	next, _, err := st.CreateTurn(ctx, uuid.New(), session.ID, store.Person{}, 500)
	must("CreateTurn", err)
	_, _, err = st.CancelTurn(ctx, next.ID)
	must("CancelTurn", err)
	_, err = st.EndSession(ctx, session.ID, "")
	must("EndSession", err)
}

// What the Supervisors do for every message, request and sweep finds the
// unfinished turns and the sessions with a sandbox through indexes: it reads
// neither the sessions nor the turns from end to end, however many of them
// have ended.
func TestRoutineSkipsEndedRecords(t *testing.T) {
	t.Parallel()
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
		)
		insert into turns (id, session_id, seq, state, ended_at)
		select gen_random_uuid(), id, 1, 'completed', now() from session`)
	storetest.Exec(t, database, "analyze")
	storetest.Exec(t, database, "select pg_stat_reset()")

	st, err := store.Open(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	routine(t, supervisor{Store: st, t: t, database: database})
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
}
