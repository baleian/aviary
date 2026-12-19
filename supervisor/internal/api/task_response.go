package api

import (
	"context"
	"net/http"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
)

const (
	taskQueueWait    = 5 * time.Second
	largeTaskTimeout = 30 * time.Second
)

// Only a turn that exceeds a whole history page needs a slot. ListTasks
// and GetTask share it across both bindings of this Supervisor.
type taskResponses struct {
	active, waiting chan struct{}
	closing         <-chan struct{}
}

func newTaskResponses(closing <-chan struct{}) *taskResponses {
	return &taskResponses{active: make(chan struct{}, 1), waiting: make(chan struct{}, 8), closing: closing}
}

type taskResponseKey struct{}

type taskResponse struct {
	queue  *taskResponses
	writer http.ResponseWriter
	finish func()
}

// The SDK encodes and writes the result after the task method returns.
// Cancellation stops work, but only returning from ServeHTTP frees the slot.
func (q *taskResponses) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		response := &taskResponse{queue: q, writer: w}
		defer func() {
			if response.finish != nil {
				response.finish()
			}
		}()
		ctx := context.WithValue(r.Context(), taskResponseKey{}, response)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (q *taskResponses) acquire(ctx context.Context) error {
	busy := func() error {
		return coded(a2a.ErrServerError, "a large task is being served, retry later", "task_response_busy")
	}
	select {
	case q.waiting <- struct{}{}:
		defer func() { <-q.waiting }()
	default:
		return busy()
	}
	timer := time.NewTimer(taskQueueWait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-q.closing:
		return context.Canceled
	case <-timer.C:
		return busy()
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
		return busy()
	default:
		return nil
	}
}

func (r *taskResponse) start(ctx context.Context) (context.Context, error) {
	q := r.queue
	if err := q.acquire(ctx); err != nil {
		return nil, err
	}
	controller := http.NewResponseController(r.writer)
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
