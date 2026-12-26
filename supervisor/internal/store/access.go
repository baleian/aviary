package store

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"aviary/supervisor/internal/capacity"
)

// pool is the connections to the database. Requests share them with lease
// renewal, handoff and final writes, so each statement and each transaction of
// a request takes a place first. It has the place for as long as it has the
// connection and no longer: whatever else a request waits for, such as a
// sandbox or a slow client, keeps nobody from the database.
//
// Whoever has a transaction open must not use the pool as well. It would wait
// for a second place while it holds the first.
type pool struct {
	connections *pgxpool.Pool
	access
	waits waits
}

// waits adds up how long requests wait for their places. Those that still do
// count too, so that the sum grows while nothing else moves.
type waits struct {
	mu    sync.Mutex
	count int64
	sum   time.Duration
	since time.Time
}

// add has so many more wait from now on, or fewer, and returns the sum.
func (w *waits) add(count int64) time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := time.Now()
	w.sum += time.Duration(w.count) * now.Sub(w.since)
	w.count, w.since = w.count+count, now
	return w.sum
}

type access struct {
	ordinary, external *capacity.Limit[source]
}

// source is whose requests share the places evenly.
type source struct {
	person  Person
	sandbox uuid.UUID
}

func newAccess(n int64) access {
	external := max(1, n-1)
	ordinary := max(1, n-2)
	return access{
		ordinary: capacity.New[source](ordinary, max(1, ordinary-1), accessLine),
		external: capacity.New[source](external, max(1, external-1), accessLine),
	}
}

// A sandbox can ask for any number of things at once. Beyond this it is
// refused with capacity.ErrBusy.
const (
	accessLine = 1024
	accessWait = 2 * time.Second
)

type requestKey struct{}

// request is on whose behalf a context uses the database.
type request struct {
	source
	since   func() time.Time
	reserve bool
}

// ByPerson returns a context for a request of the person. What it does in the
// database waits for its turn and is not refused: the API limits how many
// requests there are. since tells from when on the request is in line. If
// that were each time that it uses the database, what needs one use, such as
// a stream that looks for changes, would crowd out what needs ten.
func ByPerson(ctx context.Context, who Person, since func() time.Time) context.Context {
	return context.WithValue(ctx, requestKey{}, request{source: source{person: who}, since: since})
}

// BySandbox returns a context for a request of the session's sandbox, before
// the running turn's sender is known.
func BySandbox(ctx context.Context, session uuid.UUID) context.Context {
	return context.WithValue(ctx, requestKey{}, request{source: source{sandbox: session}, since: time.Now})
}

// WithReserve lets the request use the place that others leave free. Only
// short checks and actions on existing tasks may do so.
func WithReserve(ctx context.Context) context.Context {
	by, ok := ctx.Value(requestKey{}).(request)
	if !ok {
		return ctx
	}
	by.reserve = true
	return context.WithValue(ctx, requestKey{}, by)
}

// Internal returns a context for what the Supervisor itself has to write, such
// as a lease or how something ended, although it began with a request. It
// takes no place.
func Internal(ctx context.Context) context.Context {
	return context.WithValue(ctx, requestKey{}, nil)
}

// enter waits for a place, and returns the function that gives it back.
func (a access) enter(ctx context.Context) (func(), error) {
	by, ok := ctx.Value(requestKey{}).(request)
	if !ok {
		return func() {}, nil
	}
	wait := capacity.Forever
	if by.sandbox != uuid.Nil {
		wait = accessWait
	}
	since, ordinary := by.since(), func() {}
	if !by.reserve {
		var err error
		if ordinary, err = a.ordinary.AcquireSince(ctx, by.source, 1, wait, since); err != nil {
			return nil, err
		}
		// It must not go ahead of whoever waits for the reserve.
		since = time.Now()
	}
	external, err := a.external.AcquireSince(ctx, by.source, 1, wait, since)
	if err != nil {
		ordinary()
		return nil, err
	}
	return sync.OnceFunc(func() { external(); ordinary() }), nil
}

// DatabaseWait returns how long the uses of the database have waited for a
// connection, in all.
func (s *Store) DatabaseWait() time.Duration {
	return s.pool.waits.add(0) + s.pool.connections.Stat().EmptyAcquireWaitTime()
}

func (p *pool) enter(ctx context.Context) (func(), error) {
	p.waits.add(1)
	defer p.waits.add(-1)
	return p.access.enter(ctx)
}

func (p *pool) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	leave, err := p.enter(ctx)
	if err != nil {
		return pgconn.CommandTag{}, err
	}
	defer leave()
	return p.connections.Exec(ctx, sql, args...)
}

func (p *pool) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	leave, err := p.enter(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := p.connections.Query(ctx, sql, args...)
	if err != nil {
		leave()
		return nil, err
	}
	return placedRows{rows, leave}, nil
}

// QueryRow sends the query once the row is scanned.
func (p *pool) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return row(func(dest ...any) error {
		leave, err := p.enter(ctx)
		if err != nil {
			return err
		}
		defer leave()
		return p.connections.QueryRow(ctx, sql, args...).Scan(dest...)
	})
}

func (p *pool) Begin(ctx context.Context) (pgx.Tx, error) {
	return p.BeginTx(ctx, pgx.TxOptions{})
}

func (p *pool) BeginTx(ctx context.Context, options pgx.TxOptions) (pgx.Tx, error) {
	leave, err := p.enter(ctx)
	if err != nil {
		return nil, err
	}
	tx, err := p.connections.BeginTx(ctx, options)
	if err != nil {
		leave()
		return nil, err
	}
	return placedTx{tx, leave}, nil
}

type row func(dest ...any) error

func (r row) Scan(dest ...any) error { return r(dest...) }

type placedRows struct {
	pgx.Rows
	leave func()
}

func (r placedRows) Next() bool {
	more := r.Rows.Next()
	if !more {
		r.leave()
	}
	return more
}

func (r placedRows) Close() {
	r.Rows.Close()
	r.leave()
}

type placedTx struct {
	pgx.Tx
	leave func()
}

func (t placedTx) Commit(ctx context.Context) error {
	defer t.leave()
	return t.Tx.Commit(ctx)
}

func (t placedTx) Rollback(ctx context.Context) error {
	defer t.leave()
	return t.Tx.Rollback(ctx)
}
