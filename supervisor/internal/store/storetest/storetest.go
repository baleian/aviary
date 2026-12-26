// Package storetest gives each test a database of its own on the PostgreSQL
// server that `make test-supervisor` starts.
package storetest

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

func init() {
	// Info logs of migrations would bury test failures.
	slog.SetLogLoggerLevel(slog.LevelWarn)
}

// Server returns the URL of the test database server.
func Server(t testing.TB) string {
	t.Helper()
	const variable = "AVIARY_TEST_POSTGRES_URL"
	address := os.Getenv(variable)
	if address == "" {
		// Fail rather than skip, since a skipped test looks like a pass.
		t.Fatalf("%s is not set: run the tests with `make test-supervisor`", variable)
	}
	return address
}

// Empty creates a database for the test and returns its URL. The database is
// dropped when the test ends.
func Empty(t testing.TB) string {
	t.Helper()
	server := Server(t)
	address, err := url.Parse(server)
	if err != nil {
		t.Fatalf("parse database server URL: %v", err)
	}
	name := "test_" + strings.ToLower(rand.Text())
	Exec(t, server, "create database "+name)
	t.Cleanup(func() { Exec(t, server, "drop database "+name+" with (force)") })
	address.Path = "/" + name
	return address.String()
}

// New is like Empty, with the schema of this build.
func New(t testing.TB) string {
	t.Helper()
	database := Empty(t)
	if err := store.Migrate(context.Background(), database); err != nil {
		t.Fatal(err)
	}
	return database
}

// Open opens a Store on the database. Each call stands for one more
// Supervisor.
func Open(t testing.TB, database string) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	return st
}

// Stall locks the table until release is called or the test ends, so that
// whoever reads it keeps a connection. waiting returns how many do.
func Stall(t testing.TB, database, table string) (waiting func() int, release func()) {
	t.Helper()
	ctx := context.Background()
	lock, err := pgx.Connect(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	release = sync.OnceFunc(func() { lock.Close(ctx) })
	t.Cleanup(release)
	if _, err := lock.Exec(ctx, "begin; lock "+table+" in access exclusive mode"); err != nil {
		t.Fatal(err)
	}
	return func() (count int) {
		t.Helper()
		if err := lock.QueryRow(ctx, `select count(*) from pg_locks where not granted and relation = $1::regclass
			and database = (select oid from pg_database where datname = current_database())`, table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}, release
}

// Dispatch dispatches the next turn in a test with room for its sender.
func Dispatch(t testing.TB, st *store.Store) store.QueuedTurn {
	t.Helper()
	ctx := t.Context()
	next, err := st.NextTurns(ctx, 1, 0)
	if err != nil || len(next) == 0 {
		t.Fatalf("NextTurns = %+v: %v", next, err)
	}
	turn := next[0]
	var token *uuid.UUID
	if !turn.Sender.IsZero() {
		place, err := st.ReserveWorkerPlace(ctx, turn.Sender, turn.SessionID, &turn, 0, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		token = &place
	}
	if at, err := st.DispatchReserved(ctx, turn.TurnID, turn.SandboxState == store.SandboxAwake, token); err != nil || at.IsZero() {
		t.Fatalf("DispatchTurn = %v, %v", at, err)
	}
	return turn
}

// Exec runs a statement on the database, to arrange what a Store cannot,
// such as the passing of time or the schema of another release.
func Exec(t testing.TB, database, statement string, arguments ...any) {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, database)
	if err != nil {
		t.Fatalf("connect to PostgreSQL: %v", err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, statement, arguments...); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
}

// Age moves the times of the turns into the past.
func Age(t testing.TB, database string, by time.Duration, turns ...uuid.UUID) {
	t.Helper()
	Exec(t, database, `update turns set created_at = created_at - $2::interval, dispatched_at = dispatched_at - $2::interval,
		status_changed_at = date_trunc('milliseconds', status_changed_at - $2::interval),
		started_at = started_at - $2::interval, cancel_requested_at = cancel_requested_at - $2::interval,
		ended_at = ended_at - $2::interval, waiting_since = waiting_since - $2::interval where id = any($1)`, turns, by)
}

// Change returns what a save writes of the item at the position after the last
// of the events, which each have the item's type too, with what came before
// saved already. A message has the body "<position>.said".
func Change(seq int, events ...string) turnrecord.Change {
	record := turnrecord.New()
	kinds := map[string]string{"message": "message.delta", "thought": "thought.delta", "tool_call": "tool.update", "plan": "plan.update"}
	for _, event := range events {
		record.MarkSaved()
		var item struct{ Type string }
		err := json.Unmarshal([]byte(event), &item)
		if err == nil {
			_, err = record.Add(uint64(seq), kinds[item.Type], event)
		}
		if err != nil {
			panic(err)
		}
	}
	changes, err := record.ChangedItems()
	if err != nil || len(changes) != 1 {
		panic(fmt.Sprintf("%d changes: %v", len(changes), err))
	}
	changes[0].Seq = seq
	return changes[0]
}

type Record struct {
	store.TurnSnapshot
	Items []turnrecord.Item
}

// ReadRecord reads what the database has of the turn, with the whole items,
// which neither a writer nor a page has.
func ReadRecord(ctx context.Context, st *store.Store, id uuid.UUID) (Record, error) {
	for {
		snapshot, _, err := st.RestoreTurn(ctx, id)
		if err != nil {
			return Record{}, err
		}
		items, err := st.ItemsOf(ctx, id)
		if err != nil {
			return Record{}, err
		}
		for i, item := range items {
			if items[i], err = item.Whole(func(body string, end int64) ([]byte, error) {
				return st.TurnBody(ctx, id, body, end, 0, end)
			}); err != nil {
				break
			}
		}
		// The turn can go on between the two.
		if again, _, failed := st.RestoreTurn(ctx, id); failed != nil || again.Checkpoint == snapshot.Checkpoint {
			return Record{snapshot, items}, errors.Join(failed, err)
		}
	}
}
