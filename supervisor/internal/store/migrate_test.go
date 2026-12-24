package store_test

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

// rows returns the rows of the query, each formatted as text.
func rows(t *testing.T, database, query string) []string {
	t.Helper()
	conn, err := pgx.Connect(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	found, err := conn.Query(ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for found.Next() {
		values, err := found.Values()
		if err != nil {
			t.Fatal(err)
		}
		texts = append(texts, fmt.Sprint(values...))
	}
	if err := found.Err(); err != nil {
		t.Fatal(err)
	}
	return texts
}

func schema(t *testing.T, database string) []string {
	t.Helper()
	return slices.Concat(
		rows(t, database, `select table_name, column_name, data_type, is_nullable, column_default, generation_expression, identity_generation
			from information_schema.columns
			where table_schema = 'public' and table_name not like 'goose%' order by 1, 2`),
		rows(t, database, `select conrelid::regclass::text, conname, pg_get_constraintdef(oid) from pg_constraint
			where connamespace = 'public'::regnamespace and conrelid::regclass::text not like 'goose%' order by 1, 2`),
		rows(t, database, `select indexdef from pg_indexes
			where schemaname = 'public' and tablename not like 'goose%' order by 1`),
		rows(t, database, `select pg_get_triggerdef(oid), tgenabled from pg_trigger
			where not tgisinternal and tgrelid in (select oid from pg_class where relnamespace = 'public'::regnamespace)
			order by 1`),
		rows(t, database, `select pg_get_functiondef(oid) from pg_proc
			where pronamespace = 'public'::regnamespace and proname like 'aviary_%' order by 1`),
	)
}

func appliedVersions(t *testing.T, database string) []int64 {
	t.Helper()
	conn, err := pgx.Connect(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var versions []int64
	if err := conn.QueryRow(ctx, "select array_agg(version_id order by version_id) from goose_db_version").Scan(&versions); err != nil {
		t.Fatal(err)
	}
	return versions
}

func TestMigrate(t *testing.T) {
	t.Parallel()
	database := storetest.Empty(t)
	if st, err := store.Open(ctx, database); err == nil {
		st.Close()
		t.Fatal("Open succeeded on a database without the schema")
	} else if !strings.Contains(err.Error(), "aviary-supervisor migrate") {
		t.Errorf("Open error = %v, want a hint to run aviary-supervisor migrate", err)
	}

	if err := store.Migrate(ctx, database); err != nil {
		t.Fatal(err)
	}
	newest := schema(t, database)
	if len(newest) == 0 {
		t.Fatal("schema is empty after Migrate")
	}
	if err := store.Migrate(ctx, database); err != nil {
		t.Fatalf("Migrate on an up-to-date database: %v", err)
	}

	// Reapply each migration in isolation. Dropping a whole table later
	// can otherwise hide a column or trigger left behind by a Down.
	versions := appliedVersions(t, database)
	if len(versions) < 2 || versions[0] != 0 {
		t.Fatalf("missing migration history: %v", versions)
	}
	for i := len(versions) - 1; i > 0; i-- {
		version, previous := versions[i], versions[i-1]
		for _, target := range []int64{previous, version, previous} {
			if err := store.MigrateTo(ctx, database, target); err != nil {
				t.Fatalf("reapply migration %d at target %d: %v", version, target, err)
			}
		}
	}
	if left := schema(t, database); len(left) != 0 {
		t.Errorf("schema left after undoing all migrations:\n%s", strings.Join(left, "\n"))
	}
	if err := store.Migrate(ctx, database); err != nil {
		t.Fatal(err)
	}
	if again := schema(t, database); !slices.Equal(again, newest) {
		t.Errorf("schema after migrating down and up again:\n%s\nwant:\n%s",
			strings.Join(again, "\n"), strings.Join(newest, "\n"))
	}

	for _, version := range []int64{-1, versions[1] - 1, slices.Max(versions) + 1} {
		if err := store.MigrateTo(ctx, database, version); err == nil {
			t.Errorf("MigrateTo(%d) succeeded, want an error", version)
		}
	}
}

func TestBaselineRollbackWithPendingCleanup(t *testing.T) {
	t.Parallel()
	database := storetest.Empty(t)
	if err := store.MigrateTo(ctx, database, 59); err != nil {
		t.Fatal(err)
	}
	if floor := rows(t, database, "select version from schema_floor"); !slices.Equal(floor, []string{"50"}) {
		t.Fatalf("schema floor = %v, want 50", floor)
	}
	storetest.Exec(t, database, `insert into session_cleanup (session_id, space_id, file_id)
		values ($1, $2, $3)`, uuid.New(), uuid.New(), uuid.New())
	before := schema(t, database)
	if err := store.MigrateTo(ctx, database, 0); err == nil || !strings.Contains(err.Error(), "finish pending session cleanup") {
		t.Fatalf("downgrade with pending cleanup: %v", err)
	}
	if !slices.Equal(before, schema(t, database)) {
		t.Fatal("downgrade removed part of the schema before checking for pending cleanup")
	}
}

// What follow-ups took was only in the events that ended them. One that
// PostgreSQL cannot read does not stop the migration.
func TestMigrateFollowUpUsage(t *testing.T) {
	t.Parallel()
	database := storetest.Empty(t)
	if err := store.MigrateTo(ctx, database, 66); err != nil {
		t.Fatal(err)
	}
	storetest.Exec(t, database, `
		insert into providers (id, name, url) values (gen_random_uuid(), 'p', 'https://api.example.com');
		insert into agents (id, name, harness, provider_id, model) select gen_random_uuid(), 'a', 'opencode', id, 'm' from providers;
		insert into sessions (id, agent_id) select gen_random_uuid(), id from agents;
		insert into session_work (session_id, stream_id, start_seq, id, charged_to, parent, cancellable, state, ended_at)
		select id, id, n, gen_random_uuid(), id, 'p', false, 'idle', now() from sessions, generate_series(1, 4) n;
		insert into session_events (session_id, stream_id, seq, harness_id, work, name, body)
		select id, id, n + 10, id, n, 'parent.idle', convert_to(body, 'UTF8') from sessions, (values
			(1, '{"data":{"stopReason":"end_turn","usage":{"total_tokens":30,"input_tokens":4,"output_tokens":1,"cached_read_tokens":25}}}'),
			(2, '{"data":{"stopReason":"cancelled"}}'),
			(3, '{"data":{"stopReason":"a\u0000b","usage":{"total_tokens":5}}}')) as told(n, body)`)
	if err := store.Migrate(ctx, database); err != nil {
		t.Fatal(err)
	}
	got := rows(t, database, "select concat_ws('/', start_seq, total_tokens, input_tokens, output_tokens, thought_tokens, cached_read_tokens) from session_work order by start_seq")
	if want := []string{"1/30/4/1/25", "2", "3", "4"}; !slices.Equal(got, want) {
		t.Errorf("follow-ups = %q, want %q", got, want)
	}
}

func TestSchemaBeforeBaseline(t *testing.T) {
	t.Parallel()
	database := storetest.Empty(t)
	if err := store.MigrateTo(ctx, database, 0); err != nil {
		t.Fatal(err)
	}
	storetest.Exec(t, database, "insert into goose_db_version (version_id, is_applied) values (49, true)")
	if err := store.Migrate(ctx, database); err == nil || !strings.Contains(err.Error(), "empty Aviary schema") {
		t.Fatalf("migrate a retired schema: %v", err)
	}
	if st, err := store.Open(ctx, database); err == nil {
		st.Close()
		t.Fatal("opened a retired schema")
	} else if !strings.Contains(err.Error(), "empty Aviary schema") {
		t.Fatal(err)
	}
	if got := appliedVersions(t, database); !slices.Equal(got, []int64{0, 49}) {
		t.Fatalf("changed the retired schema: %v", got)
	}
}

// Migrate, as the migration of an older release runs it, leaves a newer
// schema as it is, unless the schema's floor excludes this build.
func TestMigrateOnANewerSchema(t *testing.T) {
	t.Parallel()
	database := storetest.New(t)
	latest := slices.Max(appliedVersions(t, database))
	storetest.Exec(t, database, `insert into goose_db_version (version_id, is_applied) values ($1, true)`, latest+1)
	newer := func() []string {
		return slices.Concat(schema(t, database), rows(t, database, `select version_id from goose_db_version order by 1`))
	}
	before := newer()
	if err := store.Migrate(ctx, database); err != nil {
		t.Fatalf("Migrate on a newer schema: %v", err)
	}
	if after := newer(); !slices.Equal(after, before) {
		t.Errorf("schema after Migrate on a newer schema:\n%s\nwant:\n%s", strings.Join(after, "\n"), strings.Join(before, "\n"))
	}
	// MigrateTo goes back, which needs the newer migration.
	if err := store.MigrateTo(ctx, database, latest); err == nil {
		t.Error("MigrateTo this build's version succeeded on a newer schema without its migration")
	}

	storetest.Exec(t, database, `update schema_floor set version = $1`, latest+1)
	if err := store.Migrate(ctx, database); err == nil {
		t.Error("Migrate succeeded on a schema whose floor excludes this build")
	}
}

func TestOpenChecksTheSchema(t *testing.T) {
	t.Parallel()
	database := storetest.New(t)

	// A schema that a newer release added to is accepted.
	storetest.Exec(t, database, `insert into goose_db_version (version_id, is_applied)
		select max(version_id) + 1, true from goose_db_version`)
	storetest.Open(t, database)

	// One that dropped what this build uses is not.
	storetest.Exec(t, database, `update schema_floor set version = (select max(version_id) from goose_db_version)`)
	if st, err := store.Open(context.Background(), database); err == nil {
		st.Close()
		t.Error("Open succeeded on a schema whose floor excludes this build")
	}
}

// The Supervisor can share a database with other software: its user needs
// only a schema of its own, which the user's name selects, and puts nothing
// elsewhere.
func TestSchemaOfItsOwn(t *testing.T) {
	t.Parallel()
	user := "aviary_" + strings.ToLower(rand.Text())
	// The user outlives the database, which is dropped first.
	t.Cleanup(func() { storetest.Exec(t, storetest.Server(t), "drop role if exists "+user) })
	database := storetest.Empty(t)
	storetest.Exec(t, database, "revoke create on schema public from public")
	storetest.Exec(t, database, "create role "+user+" login password 'test'")
	storetest.Exec(t, database, "create schema "+user+" authorization "+user)
	address, err := url.Parse(database)
	if err != nil {
		t.Fatal(err)
	}
	address.User = url.UserPassword(user, "test")
	own := address.String()

	if err := store.Migrate(ctx, own); err != nil {
		t.Fatal(err)
	}
	st := supervisor{Store: storetest.Open(t, own), t: t, database: database}
	if _, _, err := st.CreateTurn(ctx, uuid.New(), st.session(), nil, store.Person{}, "", 1); err != nil {
		t.Fatal(err)
	}
	holding := rows(t, database, `select distinct schemaname from pg_tables
		where schemaname not in ('pg_catalog', 'information_schema')`)
	if !slices.Equal(holding, []string{user}) {
		t.Errorf("the schemas with tables = %v, want only %s", holding, user)
	}
}

func TestTurnConstraints(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.session()
	running := st.running(session)
	queued := st.queue(session)
	conn, err := pgx.Connect(ctx, st.database)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	reject := func(id uuid.UUID, change, constraint string) {
		t.Helper()
		_, err := conn.Exec(ctx, "update turns set "+change+" where id = $1", id)
		var failure *pgconn.PgError
		if !errors.As(err, &failure) || failure.ConstraintName != constraint {
			t.Errorf("%s: %v, want rejection by %s", change, err, constraint)
		}
	}
	reject(queued.ID, "state='unknown'", "turns_state")
	reject(queued.ID, "state='completed'", "turns_state")
	reject(queued.ID, "ended_at=now()", "turns_state")
	reject(queued.ID, "state='dispatching'", "turns_dispatched_per_session")
	reject(running.ID, "execution_id=null", "turns_execution")
	reject(running.ID, "last_output_seq=recorded_seq+1", "turns_output_position")
	reject(running.ID, "recorded_seq=1, record_digest=null", "turns_record_digest")
	reject(running.ID, "replay_through=-1", "turns_replay_range")
	reject(running.ID, "replay_finished=true", "turns_replay_terminal")
	reject(running.ID, "stop_control_seq=1", "turns_control")
}

// A session waits from the first request until none is open, whether a turn or
// background work asks.
func TestWaitingSince(t *testing.T) {
	t.Parallel()
	st := open(t)
	running := st.running(st.session())
	since := func(change string, args ...any) string {
		t.Helper()
		storetest.Exec(t, st.database, change, args...)
		return rows(t, st.database, "select coalesce(waiting_since::text, '') from session_status")[0]
	}
	began := since("update turns set waiting_since=statement_timestamp() where id=$1", running.ID)
	if own := rows(t, st.database, "select waiting_since::text from turns where state='running'")[0]; began != own {
		t.Errorf("the session waits since %q, its turn since %q", began, own)
	}
	if got := since("update session_status set asking=true"); got != began {
		t.Errorf("another request moved the wait from %q to %q", began, got)
	}
	if got := since("update turns set waiting_since=null where id=$1", running.ID); got != began {
		t.Errorf("an answer to one of two requests moved the wait from %q to %q", began, got)
	}
	if got := since("update session_status set asking=false"); got != "" {
		t.Errorf("a session without a request waits since %q", got)
	}
	if got := since("update turns set waiting_since=statement_timestamp() where id=$1", running.ID); got == "" || got == began {
		t.Errorf("the next wait began at %q, the one before at %q", got, began)
	}
}

// A session that waits during the upgrade keeps the time at which its turn
// asked. For background work, which has none, it is that of the last message.
func TestWaitingSinceOnUpgrade(t *testing.T) {
	t.Parallel()
	st := open(t)
	storetest.Exec(t, st.database, "update turns set waiting_since='2026-01-02T00:00:00Z' where id=$1", st.running(st.session()).ID)
	background := st.session()
	storetest.Exec(t, st.database, "update sessions set active_at='2026-01-01T00:00:00Z' where id=$1", background)
	storetest.Exec(t, st.database, "update session_status set asking=true where session_id=$1", background)
	st.session()
	for _, version := range []int64{61, 62} {
		if err := store.MigrateTo(ctx, st.database, version); err != nil {
			t.Fatal(err)
		}
	}
	got := rows(t, st.database, `select status, ' ', coalesce(to_char(waiting_since at time zone 'utc', 'MM-DD'), 'never')
		from session_status order by waiting_since`)
	if want := []string{"waiting 01-01", "waiting 01-02", "idle never"}; !slices.Equal(got, want) {
		t.Errorf("after the upgrade = %q, want %q", got, want)
	}
}

// A newer queued turn can become visible again when an older wait closes.
func TestSessionStatusTriggers(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.session()
	running := st.running(session)
	storetest.Exec(t, st.database, "update turns set waiting_since=now() where id=$1", running.ID)
	queued := st.queue(session)
	check := func(want ...string) {
		t.Helper()
		if got := rows(t, st.database, "select status from session_status"); !slices.Equal(got, want) {
			t.Fatalf("session status = %v, want %v", got, want)
		}
	}
	check("waiting")
	storetest.Exec(t, st.database, "update turns set waiting_since=null where id=$1", running.ID)
	check("queued")
	storetest.Exec(t, st.database, "update turns set state='completed', ended_at=now() where id=$1", running.ID)
	check("queued")
	storetest.Exec(t, st.database, "update turns set state='failed', ended_at=now() where id=$1", queued.ID)
	check("failed")
	storetest.Exec(t, st.database, "update sessions set ended_at=now()")
	check()
}
