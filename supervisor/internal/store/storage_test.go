package store_test

import (
	"context"
	"encoding/json"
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

func TestStorageForkAndCleanup(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent := st.agentOf("opencode")
	alice := store.Person{Issuer: "issuer", Subject: "alice"}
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
	other := st.another()
	for _, expire := range []bool{true, false} {
		copyID := uuid.New()
		f := store.Fork{ID: uuid.New(), Seq: 1, Owner: alice, Sandbox: "copy", SandboxUID: uuid.NewString(), Files: map[uuid.UUID]uuid.UUID{original.ID: copyID}}
		if err := a.ReserveFork(ctx, source.ID, &f, time.Minute); err != nil {
			t.Fatal(err)
		}
		checkFull := func() {
			t.Helper()
			if err := a.CreateFile(ctx, store.File{ID: uuid.New(), AgentID: agent.ID, Uploader: alice, Size: 1}); !errors.Is(err, store.ErrStorageFull) {
				t.Fatalf("released before DELETE: %v", err)
			}
		}
		checkFull()
		if expire {
			storetest.Exec(t, st.database, "update fork_storage set expires_at = now() - interval '1 second'")
			if err := other.ExpireForks(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := a.ForkSession(ctx, source.ID, f); !errors.Is(err, store.ErrChanged) {
				t.Fatal(err)
			}
		} else {
			if _, err := a.ForkSession(ctx, source.ID, f); err != nil {
				t.Fatal(err)
			}
			// Simulate losing the COMMIT reply and trying to clean up the fork.
			if err := other.AbandonFork(ctx, f.ID); err != nil {
				t.Fatal(err)
			}
			if pending, err := other.ClaimSessionCleanup(ctx, &f.ID, 10, time.Minute); err != nil || len(pending) != 0 {
				t.Fatal(pending, err)
			}
			checkFull()
			if _, err := a.EndSession(ctx, f.ID, ""); err != nil {
				t.Fatal(err)
			}
			if err := a.DeleteSession(ctx, f.ID); err != nil {
				t.Fatal(err)
			}
		}
		checkFull()
		batch, err := other.ClaimSessionCleanup(ctx, &f.ID, 10, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		var ids []int64
		for _, item := range batch {
			if item.FileID != nil && *item.FileID == copyID {
				ids = append(ids, item.ID)
			}
		}
		if len(ids) != 1 {
			t.Fatalf("expected copy cleanup: %+v", batch)
		}
		for range 2 {
			if err := a.FinishSessionCleanup(ctx, ids); err != nil {
				t.Fatal(err)
			}
		}
		if got := rows(t, st.database, "select records, files from storage_accounts order by subject"); fmt.Sprint(got) != "[0 0 5124 4096]" {
			t.Fatalf("charges for alice and bob: %v", got)
		}
	}
}

func TestStorageCheckpoint(t *testing.T) {
	t.Parallel()
	st := open(t)
	st.Store = st.WithStorageLimits(store.StorageLimits{RecordBytes: 4 * 4096, BytesPerMinute: 4 * 4096})
	turn := st.running(st.session())
	writer := uuid.New()
	before := st.claim(turn.ID, writer)
	tool := func(n int) turnrecord.Change {
		return turnrecord.Change{Seq: 1, Header: json.RawMessage(`{"id":"t","type":"tool_call"}`), Fields: map[string]turnrecord.Field{"output": {Format: turnrecord.UTF8, Data: []byte(strings.Repeat("a", n))}}}
	}
	large := tool(8192)
	saved, err := st.SaveTurnCheckpoint(ctx, writer, before, progress(1, 1, []turnrecord.Change{large}))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CreateTurn(ctx, uuid.New(), turn.SessionID, nil, store.Person{}, "", 0); !errors.Is(err, store.ErrStorageFull) {
		t.Fatal(err)
	}
	// Replacement reduces retained bytes, but is a new write. A retry with
	// the old revision must not apply the delta twice.
	small := tool(1024)
	start := textChange(0, "", "a")
	start.Seq = 2
	delta := progress(2, 2, []turnrecord.Change{small, start})
	next, err := st.SaveTurnCheckpoint(ctx, writer, saved, delta)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveTurnCheckpoint(ctx, writer, saved, delta); !errors.Is(err, store.ErrChanged) {
		t.Fatal(err)
	}
	part := textChange(1, "", "bc")
	part.Seq = 2
	if _, err := st.SaveTurnCheckpoint(ctx, writer, next, progress(3, 3, []turnrecord.Change{part})); err != nil {
		t.Fatal(err)
	}
	got := rows(t, st.database, "select records from storage_accounts")
	if len(got) != 1 || got[0] != fmt.Sprint(8192+len(small.Header)+1024+len(start.Header)+3) {
		t.Fatalf("retained after replacing and appending: %v", got)
	}
	if _, _, err := st.CreateTurn(ctx, uuid.New(), turn.SessionID, nil, store.Person{}, "", 0); !errors.Is(err, store.ErrStorageRate) {
		t.Fatalf("replacing the large item refunded its writes: %v", err)
	}
}

func TestStorageRunnerMessageID(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.session()
	turn := st.running(session)
	id := `"` + strings.Repeat("가", 28000) + `"`
	start := textChange(0, id, "a")
	cp, err := st.SaveTurnCheckpoint(ctx, st.writer, turn.Checkpoint, progress(1, 1, []turnrecord.Change{start}))
	if err != nil {
		t.Fatal(err)
	}
	last := progress(2, 2, []turnrecord.Change{textChange(1, id, "bc")})
	if _, err := st.FinishTurnRecord(ctx, st.writer, cp, &last, store.Outcome{StopReason: "end_turn"}); err != nil {
		t.Fatal(err)
	}
	written := len(start.Header) + len(id) + len("abc")
	if got := rows(t, st.database, "select written from turn_storage where written > 0"); fmt.Sprint(got) != fmt.Sprintf("[%d]", written) {
		t.Fatalf("written after append = %v, want %d", got, written)
	}

	copyID := uuid.New()
	fork := store.Fork{
		ID: copyID, Owner: store.Person{Issuer: "issuer", Subject: "reader"},
		Seq: turn.Seq, Sandbox: "copy", SandboxUID: uuid.NewString(),
	}
	if _, err := st.ForkSession(ctx, session, fork); err != nil {
		t.Fatal(err)
	}
	check := func(original, copied int) {
		t.Helper()
		if got := rows(t, st.database, "select records from storage_accounts order by subject"); fmt.Sprint(got) != fmt.Sprintf("[%d %d]", original, copied) {
			t.Fatalf("retained = %v, want %d and %d", got, original, copied)
		}
	}
	remove := func(id uuid.UUID) {
		t.Helper()
		if _, err := st.EndSession(ctx, id, ""); err != nil {
			t.Fatal(err)
		}
		if err := st.DeleteSession(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	total := 2*4096 + written
	check(total, total)
	remove(session)
	check(0, total)
	remove(copyID)
	check(0, 0)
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
	first, second := st.session(), st.session()
	tx := st.hold("select * from storage_accounts where issuer='' and subject='' for update")
	_, blocked := blockedBy(t, tx, tx.Conn().PgConn().PID(), func() error {
		_, _, err := st.CreateTurn(t.Context(), uuid.New(), first, nil, store.Person{}, "", 1)
		return err
	})
	live, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	bob := store.Person{Issuer: "issuer", Subject: "bob"}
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
