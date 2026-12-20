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
	"aviary/supervisor/internal/store"
)

var (
	errRequestBusy = refusal(http.StatusTooManyRequests, "request_busy", "too many concurrent requests, retry later")
	errA2ABusy     = coded(a2a.ErrServerError, errRequestBusy.Error(), errRequestBusy.body.Code)
)

// Keep connections separate from the bytes needed to parse requests. A
// subscription can outlive its initial message by hours.
type admission struct {
	calls, bodies, downloads     *capacity.Limit[store.Person]
	controls, replies, immediate *capacity.Limit[store.Person]
}

func newAdmission(maxMessage int64) admission {
	// Allow a full-size configured message even when it exceeds the usual share.
	share := min(math.MaxInt64/2, max(8<<20, maxMessage))
	return admission{
		calls:     capacity.New[store.Person](64, 32, 0),
		controls:  capacity.New[store.Person](4, 2, 0),
		replies:   capacity.New[store.Person](4, 2, 0),
		immediate: capacity.New[store.Person](2, 1, 0),
		bodies:    capacity.New[store.Person](2*share, share, 0),
		downloads: capacity.New[store.Person](16, 8, 8),
	}
}

type requestWork struct {
	bodyDone, lookupDone func()
	control              *controlSlot
}

// The SDK can start a stream on a different goroutine while the HTTP
// handler is returning. Close whichever slot still holds the connection.
type controlSlot struct {
	mu   sync.Mutex
	free func()
}

func (c *controlSlot) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.free()
	c.free = nil
}

// Even an immediate result can block on history or a slow reader. Move
// the connection before reading the task and count it through the last
// write. Ordinary requests already have a connection for the whole call.
func (h a2aHandler) reserveReply(ctx context.Context, id uuid.UUID, mayWait bool) error {
	work, ok := ctx.Value(workKey{}).(*requestWork)
	if !ok || work.control == nil {
		return nil
	}
	c := work.control
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.free == nil {
		return context.Canceled
	}
	who := personOf(ctx)
	free, err := h.calls.Acquire(ctx, who, 1, 0)
	if errors.Is(err, capacity.ErrBusy) {
		free, err = h.replies.Acquire(ctx, who, 1, 0)
	}
	if errors.Is(err, capacity.ErrBusy) && !mayWait {
		// A queued cancellation can still return its result when all
		// replies are busy. At most half the control slots may stay
		// with immediate results, leaving room for the next action.
		free, err = h.immediate.Acquire(ctx, who, 1, 0)
		if err == nil {
			control := c.free
			c.free = func() { free(); control() }
			return nil
		}
	}
	if errors.Is(err, capacity.ErrBusy) {
		return busyTask(id)
	}
	if err != nil {
		return err
	}
	c.free()
	c.free = free
	return nil
}

type workKey struct{}

func finishLookup(ctx context.Context) {
	if work, ok := ctx.Value(workKey{}).(*requestWork); ok {
		work.lookupDone()
	}
}

func finishBody(ctx context.Context) {
	if work, ok := ctx.Value(workKey{}).(*requestWork); ok {
		work.bodyDone()
	}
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
		work := &requestWork{bodyDone: func() {}, lookupDone: func() {}}
		done, err := a.calls.Acquire(ctx, who, 1, 0)
		if err == nil && r.ContentLength != 0 {
			// Charge unknown lengths at the maximum. Uploads stream the file.
			size := r.ContentLength
			if agent {
				if size < 0 || size > a.driver.MaxMessageBytes() {
					size = a.driver.MaxMessageBytes()
				}
			} else {
				if size < 0 {
					size = maxBodyBytes
				}
				size = min(size, 8<<20)
			}
			var body func()
			body, err = a.bodies.Acquire(ctx, who, size, 0)
			if err != nil {
				done()
			} else {
				work.bodyDone = sync.OnceFunc(body)
				defer work.bodyDone()
			}
		}
		if err == nil {
			defer done()
		} else {
			// A POST can be a cancellation or an answer on either binding.
			// Only the decoded operation can claim this reserve.
			if !agent || r.Method != http.MethodPost {
				return err
			}
			spare, err := a.controls.Acquire(ctx, who, 1, 0)
			if err != nil {
				return err
			}
			work.control = &controlSlot{free: spare}
			defer work.control.close()
		}
		if !agent {
			release, err := a.store.Request(ctx, who, false)
			if err != nil {
				return err
			}
			work.lookupDone = sync.OnceFunc(release)
			defer work.lookupDone()
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, workKey{}, work)))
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

// Transfer a file without holding a database place. Even a one-byte
// range costs a reader and an upstream request.
func (a *api) download(ctx context.Context, size int64) (func(), error) {
	finishLookup(ctx)
	cost := int64(4)
	if size >= 0 {
		cost = 1 + min(3, size>>20)
	}
	return a.downloads.Acquire(ctx, personOf(ctx), cost, 150*time.Millisecond)
}

// An incoming operation may still be refused before it takes effect.
func (h a2aHandler) request(ctx context.Context, control bool) (func(), error) {
	if work, ok := ctx.Value(workKey{}).(*requestWork); ok && work.control != nil && !control {
		return nil, errA2ABusy
	}
	release, err := h.store.Request(ctx, personOf(ctx), control)
	if errors.Is(err, capacity.ErrBusy) {
		return nil, errA2ABusy
	}
	return release, err
}

// A stream opened by an answer can outlive the admission that let it
// start. Charge subsequent reads normally and preserve the task ID if
// the result cannot be delivered.
func (h a2aHandler) observe(ctx context.Context, id uuid.UUID, control bool) (func(), error) {
	release, err := h.store.Request(ctx, personOf(ctx), control)
	if errors.Is(err, capacity.ErrBusy) {
		return nil, busyTask(id)
	}
	return release, err
}
