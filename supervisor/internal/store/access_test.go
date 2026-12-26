package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"aviary/supervisor/internal/capacity"
)

func TestDatabasePlaces(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAccess(4)
		one, two := ByPerson(t.Context(), Person{"one", "guest"}, time.Now), ByPerson(t.Context(), Person{"two", "guest"}, time.Now)
		enter := func(ctx context.Context) func() {
			t.Helper()
			start := time.Now()
			leave, err := a.enter(ctx)
			if err != nil || time.Since(start) != 0 {
				t.Fatalf("no place at once: %v after %v", err, time.Since(start))
			}
			return leave
		}
		waits := func(ctx context.Context) {
			t.Helper()
			ctx, cancel := context.WithTimeout(ctx, time.Hour)
			defer cancel()
			if _, err := a.enter(ctx); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("did not wait for as long as it could:", err)
			}
		}
		leave := enter(one)
		waits(one)
		enter(two)()
		sandbox := enter(BySandbox(t.Context(), uuid.New()))
		waits(two)
		start := time.Now()
		if _, err := a.enter(BySandbox(t.Context(), uuid.New())); !errors.Is(err, capacity.ErrBusy) || time.Since(start) != accessWait {
			t.Fatalf("one more sandbox: %v after %v", err, time.Since(start))
		}
		// The reserve is for one more, and the last place for the Supervisor.
		urgent := enter(WithReserve(two))
		waits(WithReserve(one))
		enter(Internal(WithReserve(one)))()
		enter(WithReserve(t.Context()))()
		time.AfterFunc(time.Minute, sandbox)
		start = time.Now()
		late, err := a.enter(two)
		if err != nil || time.Since(start) != time.Minute {
			t.Fatalf("its turn came: %v after %v", err, time.Since(start))
		}
		for _, leave := range []func(){leave, urgent, late} {
			leave()
			// Closing something twice gives back one place.
			leave()
		}
		// No caller can take the whole control budget.
		defer enter(WithReserve(one))()
		defer enter(WithReserve(one))()
		waits(WithReserve(one))
		leave = enter(WithReserve(two))
		// Whoever gives up on the second line leaves the first.
		waits(two)
		leave()
		defer enter(two)()
	})
}

// What uses the database ten times is not behind everyone else each time, and
// neither is a cancellation behind all who look for a change.
func TestDatabaseOrder(t *testing.T) {
	for _, reserve := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			a := newAccess(3)
			ctx, stop := context.WithCancel(t.Context())
			var looks sync.WaitGroup
			defer looks.Wait()
			defer stop()
			by := func(who string, since func() time.Time) context.Context {
				ctx := ByPerson(ctx, Person{"one", who}, since)
				if reserve {
					return WithReserve(ctx)
				}
				return ctx
			}
			began := time.Now()
			for n := range 20 {
				looks.Go(func() {
					for {
						leave, err := a.enter(by(fmt.Sprint(n), time.Now))
						if err != nil {
							return
						}
						time.Sleep(time.Millisecond)
						leave()
					}
				})
			}
			time.Sleep(time.Second)
			start := time.Now()
			for range 10 {
				leave, err := a.enter(by("ten times", func() time.Time { return began }))
				if err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Millisecond)
				leave()
			}
			if took := time.Since(start); took > 20*time.Millisecond {
				t.Errorf("reserve %v: ten uses took %v", reserve, took)
			}
		})
	}
}

// Ordinary uses do not go ahead of whoever waits for the reserve.
func TestReserveOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAccess(2)
		began := time.Now()
		old := func() time.Time { return began }
		urgent := WithReserve(ByPerson(t.Context(), Person{"one", "guest"}, time.Now))
		leave, err := a.enter(urgent)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
		order := make(chan string, 2)
		var uses sync.WaitGroup
		defer uses.Wait()
		wait := func(what string, ctx context.Context) {
			uses.Go(func() {
				leave, err := a.enter(ctx)
				if err != nil {
					t.Error(err)
					return
				}
				order <- what
				time.Sleep(time.Second)
				leave()
			})
			synctest.Wait()
		}
		wait("urgent", urgent)
		wait("ordinary", ByPerson(t.Context(), Person{"two", "guest"}, old))
		leave()
		if first := <-order; first != "urgent" {
			t.Error("first came the", first)
		}
	})
}

// However many requests there are, the API has admitted them, and each is
// served in its turn. What sandboxes ask has no such limit.
func TestDatabaseBurst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAccess(4)
		var refused sync.Map
		var uses sync.WaitGroup
		use := func(ctx context.Context, who string) {
			uses.Go(func() {
				leave, err := a.enter(ctx)
				if err != nil {
					refused.Store(who, err)
					return
				}
				time.Sleep(8 * time.Millisecond)
				leave()
			})
		}
		for n := range 3000 {
			use(ByPerson(t.Context(), Person{"one", fmt.Sprint(n % 4)}, time.Now), "a person")
		}
		synctest.Wait()
		use(BySandbox(t.Context(), uuid.New()), "a sandbox")
		uses.Wait()
		if err, ok := refused.Load("a person"); ok {
			t.Error("a person's request was refused:", err)
		}
		if err, _ := refused.Load("a sandbox"); err != capacity.ErrBusy {
			t.Error("a sandbox behind a long line:", err)
		}
	})
}

// The sum of the waits grows by a second per second for each that waits, long
// before any of them is over.
func TestSumOfWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &pool{access: newAccess(3)}
		by := func(who string) context.Context { return ByPerson(t.Context(), Person{"one", who}, time.Now) }
		waited := func(want time.Duration) {
			t.Helper()
			if got := p.waits.add(0); got != want {
				t.Errorf("waited for %v in all, want %v", got, want)
			}
		}
		leave, err := p.enter(by("first"))
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
		waited(0)
		var uses sync.WaitGroup
		for n := range 2 {
			uses.Go(func() {
				leave, err := p.enter(by(fmt.Sprint(n)))
				if err != nil {
					t.Error(err)
					return
				}
				time.Sleep(time.Second)
				leave()
			})
		}
		synctest.Wait()
		time.Sleep(3 * time.Second)
		waited(6 * time.Second)
		leave()
		uses.Wait()
		waited(7 * time.Second)
		time.Sleep(time.Second)
		waited(7 * time.Second)
	})
}

func TestSmallPool(t *testing.T) {
	for n := int64(1); n <= 3; n++ {
		a := newAccess(n)
		for _, by := range []func(context.Context) context.Context{
			func(ctx context.Context) context.Context { return ByPerson(ctx, Person{}, time.Now) },
			func(ctx context.Context) context.Context { return WithReserve(ByPerson(ctx, Person{}, time.Now)) },
			func(ctx context.Context) context.Context { return BySandbox(ctx, uuid.New()) },
		} {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			leave, err := a.enter(by(ctx))
			cancel()
			if err != nil {
				t.Fatalf("pool of %d: %v", n, err)
			}
			leave()
		}
	}
}

// A use has its place for as long as it has the connection.
func TestPlaceOfConnection(t *testing.T) {
	address := os.Getenv("AVIARY_TEST_POSTGRES_URL")
	if address == "" {
		t.Fatal("run the tests with `make test-supervisor`")
	}
	who := Person{"one", "guest"}
	ctx := ByPerson(t.Context(), who, time.Now)
	connections, err := connect(ctx, address)
	if err != nil {
		t.Fatal(err)
	}
	defer connections.Close()
	var compiles string
	if err := connections.QueryRow(ctx, "show jit").Scan(&compiles); err != nil || compiles != "off" {
		t.Fatal("statements are compiled", compiles, err)
	}
	p := &pool{connections: connections, access: newAccess(4)}
	used := func() bool {
		leave, err := p.ordinary.Acquire(ctx, source{person: who}, 1, 0)
		if err == nil {
			leave()
		}
		return err != nil
	}
	query := func(sql string) pgx.Rows {
		rows, err := p.Query(ctx, sql)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	begin := func() pgx.Tx {
		tx, err := p.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return tx
	}
	for name, use := range map[string]func() (end func()){
		"rows read to the end": func() func() {
			rows := query("select generate_series(1, 3)")
			return func() {
				for rows.Next() {
				}
			}
		},
		"rows closed early": func() func() {
			rows := query("select generate_series(1, 3)")
			if !rows.Next() {
				t.Fatal(rows.Err())
			}
			return rows.Close
		},
		"rows that fail": func() func() {
			rows := query("select 1 / (2 - n) from generate_series(1, 3) n")
			return func() {
				if _, err := pgx.CollectRows(rows, pgx.RowTo[int]); err == nil {
					t.Error("no error")
				}
			}
		},
		"a transaction": func() func() {
			tx := begin()
			return func() {
				if err := tx.Commit(ctx); err != nil {
					t.Error(err)
				}
				tx.Rollback(ctx)
			}
		},
		"a transaction that is undone": func() func() {
			tx := begin()
			return func() { tx.Rollback(ctx) }
		},
		"a transaction that cannot commit": func() func() {
			tx := begin()
			if _, err := tx.Exec(ctx, "nonsense"); err == nil {
				t.Error("no error")
			}
			return func() {
				if err := tx.Commit(ctx); err == nil {
					t.Error("no error")
				}
			}
		},
	} {
		end := use()
		if !used() {
			t.Errorf("%s: no place while it has a connection", name)
		}
		end()
		if used() || connections.Stat().AcquiredConns() != 0 {
			t.Errorf("%s: still has its place", name)
		}
	}
	var n int
	if err := p.QueryRow(ctx, "select 7").Scan(&n); err != nil || n != 7 {
		t.Error(n, err)
	}
	if _, err := p.Exec(ctx, "select 7"); err != nil {
		t.Error(err)
	}
	if err := p.QueryRow(ctx, "nonsense").Scan(&n); err == nil {
		t.Error("no error")
	}
	if _, err := p.Exec(ctx, "nonsense"); err == nil {
		t.Error("no error")
	}
	if _, err := p.Query(ctx, "nonsense"); err == nil {
		t.Error("no error")
	}
	if used() {
		t.Error("a statement that is over still has its place")
	}

	// Whoever leaves the line has no connection, and none is lost.
	tx := begin()
	left, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	if _, err := p.Exec(left, "select 7"); !errors.Is(err, context.DeadlineExceeded) || connections.Stat().AcquiredConns() != 1 {
		t.Error("in line:", err)
	}
	if err := p.QueryRow(left, "select 7").Scan(&n); !errors.Is(err, context.DeadlineExceeded) {
		t.Error("in line:", err)
	}
	if _, err := p.Query(left, "select 7"); !errors.Is(err, context.DeadlineExceeded) {
		t.Error("in line:", err)
	}
	if _, err := p.Begin(left); !errors.Is(err, context.DeadlineExceeded) {
		t.Error("in line:", err)
	}
	tx.Rollback(ctx)
	connections.Close()
	if _, err := p.Begin(ctx); err == nil {
		t.Error("no error")
	}
	if _, err := p.Query(ctx, "select 7"); err == nil {
		t.Error("no error")
	}
	if used() {
		t.Error("a place was lost")
	}
}
