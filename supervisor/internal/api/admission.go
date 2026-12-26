package api

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"

	"aviary/supervisor/internal/capacity"
	"aviary/supervisor/internal/metrics"
	"aviary/supervisor/internal/store"
)

var (
	errRequestBusy = refusal(http.StatusTooManyRequests, "request_busy", "too many concurrent requests, retry later")
	errA2ABusy     = coded(a2a.ErrServerError, errRequestBusy.Error(), errRequestBusy.body.Code)
)

const (
	// turnWait is how long a request waits in line before it is refused.
	turnWait = 2 * time.Second
	// readFirst is the most of a message that is read before its turn. No
	// cancellation is longer, and few answers are.
	readFirst = 64 << 10
)

// admission limits what requests take at once, all together and for each
// caller. The store itself limits how many of them use the database.
type admission struct {
	// calls are the requests at work, and bodies the bytes of those that are
	// parsed in memory.
	calls, bodies *capacity.Limit[store.Person]
	// connections are the requests that wait or pass something on, for hours
	// if need be, and take little else: event streams, terminals, files, and
	// whatever waits for a task or a sandbox.
	connections *capacity.Limit[store.Person]
	// controls are a reserve. A message to an agent that finds no place at
	// work is read there, since it may be a cancellation or an answer.
	controls  *capacity.Limit[store.Person]
	downloads *capacity.Limit[store.Person]
	metrics   *metrics.Metrics
}

func newAdmission(maxMessage int64, m *metrics.Metrics) admission {
	// Allow a full-size configured message even when it exceeds the usual share.
	share := min(math.MaxInt64/2, max(8<<20, maxMessage))
	return admission{
		// Everyone who had a connection may come back at the same time.
		calls:       capacity.New[store.Person](64, 32, 1024),
		bodies:      capacity.New[store.Person](2*share, share, 128),
		connections: capacity.New[store.Person](1024, 512, 0),
		controls:    capacity.New[store.Person](4, 2, 128),
		downloads:   capacity.New[store.Person](16, 8, 8),
		metrics:     m,
	}
}

type placeKey struct{}

// place is where a request counts: among those at work or in the reserve,
// until it leaves, and among the connections. The SDK can start a stream on a
// different goroutine while the HTTP handler is returning, so close gives back
// whatever it has by then, and nothing can be taken after it.
type place struct {
	mu sync.Mutex
	// free gives back the place at work with what the body takes, or the
	// place in the reserve. It is nil while the request has neither.
	free             func()
	reserved, closed bool
	// began is when the request came to its place at work or in the reserve.
	began time.Time
	// disconnect gives back the connection, if there is one.
	disconnect func()
	// turnBy is when the request has waited long enough. unsized tells that
	// it did not say how long its body is.
	turnBy  time.Time
	unsized bool
}

func placeOf(ctx context.Context) *place {
	p, _ := ctx.Value(placeKey{}).(*place)
	return p
}

// since tells the store from when on the request is in line for the database:
// since it began to work, as long as it does. What waits or passes something on
// is in line anew each time that it looks at something.
func (p *place) since() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.free == nil {
		return time.Now()
	}
	return p.began
}

func (p *place) leave() {
	if p.free != nil {
		p.free()
	}
	p.free, p.reserved = nil, false
}

func (p *place) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	p.leave()
	if p.disconnect != nil {
		p.disconnect()
	}
}

// takeTurn has an operation on tasks that was read in the reserve, and is no
// cancellation or answer, wait in line like every other request. It gives the
// reserve back first.
func (a *admission) takeTurn(ctx context.Context) error {
	p := placeOf(ctx)
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case p.closed:
		return context.Canceled
	case !p.reserved:
		return nil
	case p.unsized:
		// It may be as long as a message can be, and would wait in memory.
		return refusedBusy(ctx, capacity.ErrBusy)
	}
	p.leave()
	var err error
	p.free, err = a.calls.Acquire(ctx, personOf(ctx), 1, time.Until(p.turnBy))
	p.began = time.Now()
	return refusedBusy(ctx, err)
}

// connect counts the request among the connections. It gives the reserve back
// for the next cancellation, but stays at work until finishWork.
func (a *admission) connect(ctx context.Context) error {
	p := placeOf(ctx)
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return context.Canceled
	}
	if p.disconnect == nil {
		free, err := a.connections.Acquire(ctx, personOf(ctx), 1, 0)
		if err != nil {
			return err
		}
		closed := a.metrics.Opened()
		p.disconnect = func() { closed(); free() }
	}
	if p.reserved {
		p.leave()
	}
	return nil
}

// finishWork gives back the place at work of a connection that from now on only
// waits, or passes something on.
func finishWork(ctx context.Context) {
	if p := placeOf(ctx); p != nil {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.leave()
	}
}

// stayOpen connects a request that has nothing more to do.
func (a *admission) stayOpen(ctx context.Context) error {
	err := a.connect(ctx)
	if err == nil {
		finishWork(ctx)
	}
	return err
}

// aside has a request wait for something as a connection, and take its turn
// again once it has it. One that had no place at work goes on without.
func (a *admission) aside(ctx context.Context, wait func() error) error {
	p := placeOf(ctx)
	if p == nil {
		return wait()
	}
	p.mu.Lock()
	working := p.free != nil
	p.mu.Unlock()
	if err := a.stayOpen(ctx); err != nil {
		return err
	}
	if err := wait(); err != nil || !working {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return context.Canceled
	}
	var err error
	p.free, err = a.calls.Acquire(ctx, personOf(ctx), 1, capacity.Forever)
	return err
}

// connectFor connects the answer to an operation that has taken effect: one
// that waits for the task, or one that was read in the reserve. Even an
// immediate result can block on history or a slow reader.
func (a *admission) connectFor(ctx context.Context, id uuid.UUID, waits bool) error {
	if p := placeOf(ctx); p != nil && !waits {
		p.mu.Lock()
		waits = p.reserved
		p.mu.Unlock()
	}
	if !waits {
		return nil
	}
	err := a.connect(ctx)
	if errors.Is(err, capacity.ErrBusy) {
		return busyTask(id)
	}
	return err
}

// admit runs after authentication, before the agent or registry lookup.
// Both A2A bindings must parse the request before they can distinguish
// an answer from a new task. Their handlers admit the operation itself.
func (a *api) admit(next http.Handler) http.Handler {
	return handler(func(w http.ResponseWriter, r *http.Request) error {
		if probe(r) || r.URL.Path == "/v1/auth" {
			next.ServeHTTP(w, r)
			return nil
		}
		ctx := r.Context()
		who := personOf(ctx)
		agent := strings.HasPrefix(r.URL.Path, "/a2a/")
		p := &place{turnBy: time.Now().Add(turnWait), unsized: r.ContentLength < 0}
		// A POST can be a cancellation or an answer on either binding, which
		// must not stand in line.
		early := agent && r.Method == http.MethodPost && r.ContentLength <= readFirst
		wait := func() time.Duration {
			if early {
				return 0
			}
			return time.Until(p.turnBy)
		}
		// Charge unknown lengths at the maximum. Uploads stream the file.
		size, most := r.ContentLength, int64(maxBodyBytes)
		if agent {
			most = a.driver.MaxMessageBytes()
		}
		switch {
		case size < 0, agent && size > most:
			size = most
		case !agent:
			size = min(size, 8<<20)
		}
		// A long body waits unread, and without a place that others could use.
		body, err := a.bodies.Acquire(ctx, who, size, wait())
		if err == nil {
			var work func()
			if work, err = a.calls.Acquire(ctx, who, 1, wait()); err == nil {
				p.free, p.began = func() { work(); body() }, time.Now()
			} else {
				body()
			}
		}
		if errors.Is(err, capacity.ErrBusy) && early {
			// Only the decoded operation can claim this reserve.
			p.free, err = a.controls.Acquire(ctx, who, 1, time.Until(p.turnBy))
			p.reserved, p.began = true, time.Now()
		}
		if err != nil {
			return err
		}
		defer p.close()
		ctx = store.ByPerson(context.WithValue(ctx, placeKey{}, p), who, p.since)
		next.ServeHTTP(w, r.WithContext(ctx))
		return nil
	})
}

// A stopped reader must eventually release the transfer, even if the
// backing store has already supplied the last bytes.
type transfer struct{ http.ResponseWriter }

func (w transfer) Write(p []byte) (int, error) {
	_ = http.NewResponseController(w.ResponseWriter).SetWriteDeadline(time.Now().Add(30 * time.Second))
	return w.ResponseWriter.Write(p)
}

// Even a one-byte range costs a reader and an upstream request.
func (a *api) download(ctx context.Context, size int64) (func(), error) {
	cost := int64(4)
	if size >= 0 {
		cost = 1 + min(3, size>>20)
	}
	done, err := a.downloads.Acquire(ctx, personOf(ctx), cost, 150*time.Millisecond)
	if err != nil {
		return nil, err
	}
	if err := a.stayOpen(ctx); err != nil {
		done()
		return nil, err
	}
	return done, nil
}

// refusedBusy returns the A2A error for a request that found no place.
func refusedBusy(ctx context.Context, err error) error {
	if errors.Is(err, capacity.ErrBusy) {
		callerOf(ctx).busy.Store(true)
		return errA2ABusy
	}
	return err
}
