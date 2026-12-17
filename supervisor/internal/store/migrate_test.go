package store_test

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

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

// schema describes the columns, constraints and indexes of the database.
func schema(t *testing.T, database string) []string {
	t.Helper()
	return slices.Concat(
		rows(t, database, `select table_name, column_name, data_type, is_nullable, coalesce(column_default, '-')
			from information_schema.columns
			where table_schema = 'public' and table_name not like 'goose%' order by 1, 2`),
		rows(t, database, `select conrelid::regclass::text, conname, pg_get_constraintdef(oid) from pg_constraint
			where connamespace = 'public'::regnamespace and conrelid::regclass::text not like 'goose%' order by 1, 2`),
		rows(t, database, `select indexdef from pg_indexes
			where schemaname = 'public' and tablename not like 'goose%' order by 1`),
	)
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

	// Each migration can be undone on its own.
	versions := rows(t, database, `select version_id from goose_db_version where version_id > 0 order by 1 desc`)
	for i := range versions {
		if err := store.MigrateTo(ctx, database, int64(len(versions)-i-1)); err != nil {
			t.Fatal(err)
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

	for _, version := range []int64{-1, int64(len(versions)) + 1} {
		if err := store.MigrateTo(ctx, database, version); err == nil {
			t.Errorf("MigrateTo(%d) succeeded, want an error", version)
		}
	}
}

// Migrate, as the migration of an older release runs it, leaves a newer
// schema as it is, unless the schema's floor excludes this build.
func TestMigrateOnANewerSchema(t *testing.T) {
	t.Parallel()
	database := storetest.New(t)
	latest := int64(len(rows(t, database, `select version_id from goose_db_version where version_id > 0`)))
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

// Backfill a wait with newer queued work. A supervisor that knows nothing
// about the new table can still resolve it, fail a turn and end the session.
func TestMigrateSessionStatus(t *testing.T) {
	t.Parallel()
	database := storetest.Empty(t)
	if err := store.MigrateTo(ctx, database, 27); err != nil {
		t.Fatal(err)
	}
	storetest.Exec(t, database, `
		with p as (insert into providers(id,name,url) values (gen_random_uuid(),'models','https://example.org') returning id),
		a as (insert into agents(id,name,harness,provider_id,model)
		      select gen_random_uuid(),'agent','opencode',id,'model' from p returning id),
		s as (insert into sessions(id,agent_id) select gen_random_uuid(), id from a returning id)
		insert into turns(id,session_id,seq,state,waiting_since)
		select gen_random_uuid(),s.id,n,case n when 1 then 'running' else 'queued' end,case when n=1 then now() end
		from s,generate_series(1,2) n`)
	if err := store.MigrateTo(ctx, database, 28); err != nil {
		t.Fatal(err)
	}
	check := func(want ...string) {
		t.Helper()
		if got := rows(t, database, "select status from session_status"); !slices.Equal(got, want) {
			t.Fatalf("session status = %v, want %v", got, want)
		}
	}
	check("waiting")
	storetest.Exec(t, database, "update turns set waiting_since=null where seq=1")
	check("queued")
	storetest.Exec(t, database, "update turns set state='completed', ended_at=now() where seq=1")
	check("queued")
	storetest.Exec(t, database, "update turns set state='failed', ended_at=now() where seq=2")
	check("failed")
	storetest.Exec(t, database, "update sessions set ended_at=now()")
	check()
}
