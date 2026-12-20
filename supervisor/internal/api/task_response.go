package api

import (
	"bytes"
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
)

const (
	taskQueueWait    = 5 * time.Second
	largeTaskTimeout = 30 * time.Second
)

// Large task snapshots share one slot across operations and bindings.
type taskResponses struct {
	active, waiting chan struct{}
	closing         <-chan struct{}
}

func newTaskResponses(closing <-chan struct{}) *taskResponses {
	return &taskResponses{active: make(chan struct{}, 1), waiting: make(chan struct{}, 8), closing: closing}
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
		r.finish()
		r.finish = nil
		if !closed {
			_ = http.NewResponseController(r.ResponseWriter).SetWriteDeadline(time.Time{})
		}
	}
}

var errTaskBusy = coded(a2a.ErrServerError, "a large task is being served, retry later", "task_response_busy")

func (q *taskResponses) acquire(ctx context.Context) error {
	select {
	case q.waiting <- struct{}{}:
		defer func() { <-q.waiting }()
	default:
		return errTaskBusy
	}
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
