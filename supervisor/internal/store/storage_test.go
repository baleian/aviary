package store_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
	"aviary/supervisor/internal/turnrecord"
)

func TestStorageAdmissionRace(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent := st.agentOf("opencode")
	alice := store.Person{Issuer: "issuer", Subject: "alice"}
	limits := store.StorageLimits{RecordBytes: 4 * 4096, ActionsPerMinute: 4}
	stores := []*store.Store{st.WithStorageLimits(limits), st.another().WithStorageLimits(limits)}
	type result struct {
		session, turn uuid.UUID
		err           error
	}
	results := make(chan result, 16)
	var writers sync.WaitGroup
	for j := range cap(results) {
		writers.Go(func() {
			s, x, _, err := stores[j%2].CreateSession(ctx, agent.ID, uuid.New(), nil, 0, nil, alice, "")
			results <- result{s.ID, x.ID, err}
		})
	}
	writers.Wait()
	close(results)
	var n int
	for r := range results {
		if errors.Is(r.err, store.ErrStorageFull) {
			continue
		}
		if r.err != nil {
			t.Fatal(r.err)
		}
		n++
		if _, _, err := st.CancelTurn(ctx, r.turn, alice, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := st.EndSession(ctx, r.session, ""); err != nil {
			t.Fatal(err)
		}
		if err := st.DeleteSession(ctx, r.session); err != nil {
			t.Fatal(err)
		}
	}
	if n != 4 {
		t.Fatalf("admitted %d sessions, want 4", n)
	}
	again := st.another().WithStorageLimits(limits)
	send := func(person store.Person, want error) {
		t.Helper()
		_, _, _, err := again.CreateSession(ctx, agent.ID, uuid.New(), nil, 0, nil, person, "")
		if !errors.Is(err, want) {
			t.Fatalf("after restart: %v, want %v", err, want)
		}
	}
	send(alice, store.ErrStorageRate)
	send(store.Person{Issuer: "another", Subject: "alice"}, nil)
	// The next action becomes available during the minute. No boundary burst.
	storetest.Exec(t, st.database, "update storage_accounts set actions_at = actions_at - interval '16 seconds' where issuer='issuer'")
	send(alice, nil)
	send(alice, store.ErrStorageRate)
}

func TestStorageRateSurvivesDeletion(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent := st.agentOf("opencode")
	a := st.WithStorageLimits(store.StorageLimits{FileBytes: 8192, BytesPerMinute: 4096})
	file := store.File{ID: uuid.New(), AgentID: agent.ID, Name: "data", Size: 8192}
	// A single large file can borrow from future minutes when idle.
	if err := a.CreateFile(ctx, file); err != nil {
		t.Fatal(err)
	}
	lost := errors.New("DELETE response lost")
	if _, err := a.DeleteUnnamedFile(ctx, file.ID, func() error { return lost }); !errors.Is(err, lost) {
		t.Fatal(err)
	}
	next := file
	next.ID = uuid.New()
	if err := a.CreateFile(ctx, next); !errors.Is(err, store.ErrStorageFull) {
		t.Fatal(err)
	}
	if deleted, err := a.DeleteUnnamedFile(ctx, file.ID, func() error { return nil }); !deleted || err != nil {
		t.Fatal(deleted, err)
	}
	storetest.Exec(t, st.database, "update storage_accounts set written_at = written_at - interval '1 minute'")
	if err := a.CreateFile(ctx, next); !errors.Is(err, store.ErrStorageRate) {
		t.Fatalf("refunded writes: %v", err)
	}
	storetest.Exec(t, st.database, "update storage_accounts set written_at = written_at - interval '2 minutes'")
	if err := a.CreateFile(ctx, next); err != nil {
		t.Fatal(err)
	}
}

func TestStorageUntilFileCleanup(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent := st.agentOf("opencode")
	bob := store.Person{Issuer: "issuer", Subject: "bob"}
	original := store.File{ID: uuid.New(), AgentID: agent.ID, SpaceID: agent.Space, Uploader: bob, Name: "file", Size: 4096}
	if err := st.CreateFile(ctx, original); err != nil {
		t.Fatal(err)
	}
	source, turn, _, err := st.CreateSession(ctx, agent.ID, uuid.New(), nil, 0, nil, bob, "", original.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CancelTurn(ctx, turn.ID, bob, ""); err != nil {
		t.Fatal(err)
	}
	a := st.WithStorageLimits(store.StorageLimits{FileBytes: original.Size})
	if _, err := st.EndSession(ctx, source.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteSession(ctx, source.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.CreateFile(ctx, store.File{ID: uuid.New(), AgentID: agent.ID, Uploader: bob, Size: 1}); !errors.Is(err, store.ErrStorageFull) {
		t.Fatalf("released before DELETE: %v", err)
	}
	batch, err := st.another().ClaimSessionCleanup(ctx, nil, 1, time.Minute)
	if err != nil || len(batch) != 1 || batch[0].FileID == nil || *batch[0].FileID != original.ID {
		t.Fatalf("expected file cleanup: %+v, %v", batch, err)
	}
	for range 2 {
		if err := a.FinishSessionCleanup(ctx, []int64{batch[0].ID}); err != nil {
			t.Fatal(err)
		}
	}
	if got := rows(t, st.database, "select records, files from storage_accounts"); fmt.Sprint(got) != "[0 0]" {
		t.Fatalf("charges after cleanup: %v", got)
	}
}

func TestStorageCheckpoint(t *testing.T) {
	t.Parallel()
	st := open(t)
	st.Store = st.WithStorageLimits(store.StorageLimits{RecordBytes: 5 * 4096, BytesPerMinute: 4 * 4096})
	turn := st.running(st.session())
	writer := uuid.New()
	before := st.claim(turn.ID, writer)
	tool := func(n int) turnrecord.Change {
		return storetest.Change(1, `{"type":"tool_call","id":"t","output":"`+strings.Repeat("a", n)+`"}`)
	}
	saved, err := st.SaveTurnCheckpoint(ctx, writer, before, progress(1, 1, []turnrecord.Change{tool(3 * 4096)}))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CreateTurn(ctx, uuid.New(), turn.SessionID, nil, store.Person{}, "", 0); !errors.Is(err, store.ErrStorageFull) {
		t.Fatal(err)
	}
	// Replacement reduces retained bytes. A retry with the old revision
	// must not apply the delta twice.
	delta := progress(2, 2, []turnrecord.Change{tool(1024), textItem(2, "", "", "a")})
	next, err := st.SaveTurnCheckpoint(ctx, writer, saved, delta)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveTurnCheckpoint(ctx, writer, saved, delta); !errors.Is(err, store.ErrChanged) {
		t.Fatal(err)
	}
	if _, err := st.SaveTurnCheckpoint(ctx, writer, next, progress(3, 3, []turnrecord.Change{textItem(2, "a", "", "bc")})); err != nil {
		t.Fatal(err)
	}
	const kept = `(select sum(octet_length(item::text) + octet_length(fields::text)) from turn_items) + (select sum(octet_length(data)) from turn_bodies)`
	if got := rows(t, st.database, "select records - 8192, records - 8192 = "+kept+", "+kept+" between 1027 and 2200 from storage_accounts"); len(got) != 1 || !strings.HasSuffix(got[0], " true true") {
		t.Fatalf("retained after replacing and appending: %v", got)
	}
	// Output took more than is left of the minute's allowance, which only
	// what clients send counts toward: two turns before, and one more.
	if _, _, err := st.CreateTurn(ctx, uuid.New(), turn.SessionID, nil, store.Person{}, "", 0); err != nil {
		t.Fatalf("output counted as written by the sender: %v", err)
	}
	if got := rows(t, st.database, "select written between 2 * 4096 and 3 * 4096 from storage_accounts"); got[0] != "true" {
		t.Fatal("the sender's messages were not counted")
	}
}

func TestStorageRunnerMessageID(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.session()
	turn := st.running(session)
	id := `"` + strings.Repeat("가", 20000) + `"`
	cp, err := st.SaveTurnCheckpoint(ctx, st.writer, turn.Checkpoint, progress(1, 1, []turnrecord.Change{textChange("", id, "a")}))
	if err != nil {
		t.Fatal(err)
	}
	last := progress(2, 2, []turnrecord.Change{textChange("a", id, "bc")})
	if _, err := st.FinishTurnRecord(ctx, st.writer, cp, &last, store.Outcome{StopReason: "end_turn"}); err != nil {
		t.Fatal(err)
	}
	// Its ID and each part of the text are kept once.
	once := len(id) + len("abc")
	var item int
	if _, err := fmt.Sscan(rows(t, st.database, "select octet_length(item::text) + octet_length(fields::text) from turn_items")[0], &item); err != nil {
		t.Fatal(err)
	}

	check := func(want int) {
		t.Helper()
		if got := rows(t, st.database, "select records from storage_accounts"); fmt.Sprint(got) != fmt.Sprintf("[%d]", want) {
			t.Fatalf("retained = %v, want %d", got, want)
		}
	}
	check(2*4096 + once + item)
	if _, err := st.EndSession(ctx, session, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteSession(ctx, session); err != nil {
		t.Fatal(err)
	}
	check(0)
}

func TestStorageExpiredUpload(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent := st.agentOf("opencode")
	a := st.WithStorageLimits(store.StorageLimits{FileBytes: 1})
	pending := store.File{ID: uuid.New(), AgentID: agent.ID, Name: "x", Size: 1}
	if err := a.CreateUpload(ctx, pending, time.Minute); err != nil {
		t.Fatal(err)
	}
	if ok, err := a.RenewUpload(ctx, pending.ID, time.Minute); !ok || err != nil {
		t.Fatal(ok, err)
	}
	storetest.Exec(t, st.database, "update files set upload_until = now() - interval '1 second'")
	if ok, err := a.RenewUpload(ctx, pending.ID, time.Minute); ok || err != nil {
		t.Fatal(ok, err)
	}
	if gone, err := st.another().DeleteUnnamedFile(ctx, pending.ID, func() error { return nil }); !gone || err != nil {
		t.Fatal(gone, err)
	}
	pending.ID = uuid.New()
	if err := a.CreateFile(ctx, pending); err != nil {
		t.Fatal(err)
	}
}

// The reverse of TestQueueLimitAfterWaiting. A sender waiting for a
// checkpoint to settle must leave the queue available to everyone else.
func TestStorageAccountDoesNotBlockQueue(t *testing.T) {
	t.Parallel()
	st := open(t)
	bob := store.Person{Issuer: "issuer", Subject: "bob"}
	first, second := st.session(), st.sessionAs(bob)
	tx := st.hold("select * from storage_accounts where issuer='' and subject='' for update")
	_, blocked := blockedBy(t, tx, tx.Conn().PgConn().PID(), func() error {
		_, _, err := st.CreateTurn(t.Context(), uuid.New(), first, nil, store.Person{}, "", 1)
		return err
	})
	live, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, n, err := st.CreateTurn(live, uuid.New(), second, nil, bob, "", 1); err != nil || n != 1 {
		t.Fatalf("other sender: queued %d, %v", n, err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-blocked; !errors.Is(err, store.ErrQueueFull) {
		t.Fatal(err)
	}
}

// Each new sender needs a row that does not yet exist. Make every
// submission wait for the queue before letting the first one through.
func TestStorageConcurrentFirstUse(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent := st.agentOf("opencode")
	const n = 16
	senders := st.supervisors(n)
	tx := st.hold("select pg_advisory_xact_lock(hashtextextended('aviary:queue:' || current_schema(), 0))")
	wait, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, n)
	for j := range n {
		go func() {
			_, _, _, err := senders[j].CreateSession(wait, agent.ID, uuid.New(), nil, 500, nil, store.Person{Issuer: "issuer", Subject: fmt.Sprint(j)}, "")
			done <- err
		}()
	}
	for {
		var locks int
		if err := tx.QueryRow(wait, `select count(*) from pg_locks where locktype='advisory' and not granted
   and database=(select oid from pg_database where datname=current_database())`).Scan(&locks); err != nil {
			t.Fatal(err)
		}
		if locks == n {
			break
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for range n {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}
