package api

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"

	"aviary/supervisor/internal/capacity"
	"aviary/supervisor/internal/store"
)

const (
	historyBytes     = 10 << 20 // Stored bodies per A2A page before encoding.
	taskQueueWait    = 5 * time.Second
	largeTaskTimeout = 30 * time.Second
	taskWaiters      = 8
)

// Large task snapshots share one slot across operations and bindings.
type taskResponses struct {
	pages, waiting *capacity.Limit[store.Person]
	active         chan struct{}
	closing        <-chan struct{}
}

func newTaskResponses(closing <-chan struct{}) *taskResponses {
	return &taskResponses{
		pages:   capacity.New[store.Person](2*historyBytes, historyBytes, 8),
		waiting: capacity.New[store.Person](taskWaiters, taskWaiters/2, 0),
		active:  make(chan struct{}, 1), closing: closing,
	}
}

type taskResponseKey struct{}

type taskResponse struct {
	http.ResponseWriter
	queue  *taskResponses
	cancel context.CancelFunc
	// The SDK produces SSE events on a separate goroutine. Join the
	// initial read and encode before releasing its slot, even on disconnect.
	initial           sync.Mutex
	closed, streaming bool
	data              bool
	finish            func()
}

func (q *taskResponses) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parent, cancel := context.WithCancel(r.Context())
		defer cancel()
		response := &taskResponse{queue: q, ResponseWriter: w, cancel: cancel}
		defer response.release(true)
		ctx := context.WithValue(parent, taskResponseKey{}, response)
		next.ServeHTTP(response, r.WithContext(ctx))
	})
}

func (r *taskResponse) Write(b []byte) (int, error) {
	if bytes.HasPrefix(b, []byte("data:")) {
		r.data = true
	}
	n, err := r.ResponseWriter.Write(b)
	if err != nil {
		r.cancel()
	}
	return n, err
}

// The SDK flushes each SSE event and each keepalive separately. A
// keepalive can precede the initial task while it waits for a slot.
func (r *taskResponse) Flush() {
	if err := http.NewResponseController(r.ResponseWriter).Flush(); err != nil {
		r.cancel()
	}
	if r.data {
		r.release(false)
		r.data = false
	}
}

func (r *taskResponse) release(closed bool) {
	r.initial.Lock()
	defer r.initial.Unlock()
	r.closed = closed
	if r.finish != nil {
		r.freePage()
		if !closed {
			_ = http.NewResponseController(r.ResponseWriter).SetWriteDeadline(time.Time{})
		}
	}
}

var errTaskBusy = coded(a2a.ErrServerError, "task history is busy, retry later", "task_response_busy")

func (q *taskResponses) acquire(ctx context.Context) error {
	done, err := q.waiting.Acquire(ctx, personOf(ctx), 1, 0)
	if errors.Is(err, capacity.ErrBusy) {
		return errTaskBusy
	}
	if err != nil {
		return err
	}
	defer done()
	timer := time.NewTimer(taskQueueWait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-q.closing:
		return context.Canceled
	case <-timer.C:
		return errTaskBusy
	case q.active <- struct{}{}:
	}
	// A cancellation or timeout can race the handoff.
	select {
	case <-ctx.Done():
		<-q.active
		return ctx.Err()
	case <-q.closing:
		<-q.active
		return context.Canceled
	case <-timer.C:
		<-q.active
		return errTaskBusy
	default:
		return nil
	}
}

func (r *taskResponse) start(ctx context.Context) (context.Context, error) {
	q := r.queue
	if err := q.acquire(ctx); err != nil {
		return nil, err
	}
	controller := http.NewResponseController(r.ResponseWriter)
	deadline := time.Now().Add(largeTaskTimeout)
	if err := controller.SetWriteDeadline(deadline); err != nil {
		<-q.active
		return nil, err
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	done, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		select {
		case <-done:
			return
		case <-q.closing:
		case <-ctx.Done():
		}
		cancel()
		// Context cancellation alone does not interrupt a blocked Write.
		_ = controller.SetWriteDeadline(time.Now())
	}()
	r.finish = func() {
		close(done)
		<-stopped
		cancel()
		<-q.active
	}
	return ctx, nil
}

// A page can change on a refresh. Admit its new cost before reading any
// bodies, and keep the charge until the binding finishes writing them.
func (r *taskResponse) freePage() {
	if r.finish != nil {
		r.finish()
		r.finish = nil
	}
}

func (a *api) history(ctx context.Context, session uuid.UUID, query store.HistoryQuery) (historyPage, error) {
	finishLookup(ctx)
	response, _ := ctx.Value(taskResponseKey{}).(*taskResponse)
	read := func() (historyPage, error) {
		var done func()
		var err error
		if query.Tasks != nil {
			done, err = a.request(ctx, false)
		} else {
			done, err = a.store.Request(ctx, personOf(ctx), false)
		}
		if errors.Is(err, capacity.ErrBusy) {
			return historyPage{}, errTaskBusy
		}
		if err != nil {
			return historyPage{}, err
		}
		defer done()
		return a.readHistory(ctx, session, query)
	}
	if response == nil {
		return read()
	}
	query.RequireFit = true
	factor := int64(1)
	if response.streaming {
		// The binding buffers the whole frame including history, artifact and activity.
		factor = 3
		query.Budget /= 3
	}
	var reserved int64
	query.Admit = func(size int64) error {
		cost := max(256<<10, size*factor)
		if reserved >= cost {
			return nil
		}
		response.freePage()
		reserved = cost
		var err error
		response.finish, err = response.queue.pages.Acquire(ctx, personOf(ctx), cost, 0)
		return err
	}
	page, err := read()
	if errors.Is(err, capacity.ErrBusy) {
		// Wait outside the transaction and reselect the entire page. A larger
		// replacement must pass admission again.
		response.finish, err = response.queue.pages.Acquire(ctx, personOf(ctx), reserved, 150*time.Millisecond)
		if err == nil {
			page, err = read()
		}
		if errors.Is(err, capacity.ErrBusy) {
			return historyPage{}, errTaskBusy
		}
	}
	if !errors.Is(err, store.ErrHistoryBudget) {
		if err == nil {
			_ = http.NewResponseController(response.ResponseWriter).SetWriteDeadline(time.Now().Add(largeTaskTimeout))
		}
		return page, err
	}
	response.freePage()
	ctx, err = response.start(ctx)
	if err != nil {
		return historyPage{}, err
	}
	query.RequireFit, query.Admit = false, nil
	return read()
}
