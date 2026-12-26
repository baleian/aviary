package api

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"

	"aviary/supervisor/internal/capacity"
	"aviary/supervisor/internal/store"
)

const (
	historyBytes = 10 << 20
	// Estimate the cost of concurrent responses before reading the items.
	// The same items can appear in history, an artifact and Activity.
	// Leave room in a caller's share for another task while writing a list.
	turnEstimate = 64 << 10
	taskBytes    = 4 * turnEstimate
	taskPage     = (8 << 20) / taskBytes
	pageWait     = 150 * time.Millisecond
	pageTimeout  = 30 * time.Second
	// retryRead is how long a call that waits for its task leaves alone what
	// it could not read, and retryFor how long it puts up with that.
	retryRead = time.Second
	retryFor  = time.Minute
)

// Session and A2A previews share the same per-caller and process limits.
type taskResponses struct {
	pages *capacity.Limit[store.Person]
	// serving ends when no more is sent, whether a client reads or not.
	serving context.Context
}

func newTaskResponses(serving context.Context) *taskResponses {
	return &taskResponses{pages: capacity.New[store.Person](2*historyBytes, historyBytes, 8), serving: serving}
}

type taskResponseKey struct{}

type taskResponse struct {
	http.ResponseWriter
	queue  *taskResponses
	ctx    context.Context
	cancel context.CancelFunc
	// The SDK produces SSE events on a separate goroutine. Join the
	// initial read and encode before releasing its reservation, even on disconnect.
	initial sync.Mutex
	closed  bool
	pageReservation
	// The SDK can send a keepalive while the first page is being prepared.
	pageDeadline  atomic.Pointer[time.Time]
	writing, data bool
	// begun is set once a call that waits has sent its status, and broken if
	// it then had to tell an error.
	begun, broken bool
}

func responseOf(ctx context.Context) *taskResponse {
	response, _ := ctx.Value(taskResponseKey{}).(*taskResponse)
	return response
}

// alive writes a blank line, which may stand before a JSON value. Whatever is
// in between would close a connection on which nothing passes, and a client
// that went away shows: the request's context ends. The status goes ahead of
// the first line.
func (r *taskResponse) alive() {
	if r == nil {
		return
	}
	if r.Header().Get("Content-Type") == "" {
		r.Header().Set("Content-Type", "application/json")
	}
	r.begun = true
	if _, err := r.Write([]byte("\n")); err == nil {
		r.Flush()
	}
}

func (r *taskResponse) WriteHeader(status int) {
	if r.begun {
		r.broken = status != http.StatusOK
		return
	}
	r.ResponseWriter.WriteHeader(status)
}

func (q *taskResponses) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parent, cancel := context.WithCancel(r.Context())
		defer cancel()
		stop := context.AfterFunc(q.serving, cancel)
		defer stop()
		// A cancelled request can still be blocked writing to a slow peer.
		stopped := make(chan struct{})
		interrupt := context.AfterFunc(parent, func() {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now())
			close(stopped)
		})
		defer func() {
			if !interrupt() {
				<-stopped
			}
		}()
		response := &taskResponse{queue: q, ResponseWriter: w, ctx: parent, cancel: cancel}
		defer response.release(true)
		ctx := context.WithValue(parent, taskResponseKey{}, response)
		next.ServeHTTP(response, r.WithContext(ctx))
		if response.broken {
			// Cut it off, so that the error does not pass for a task.
			panic(http.ErrAbortHandler)
		}
	})
}

func (r *taskResponse) Write(b []byte) (int, error) {
	if r.broken {
		return len(b), nil
	}
	// One budget covers id, data and the flush. Time waiting for the
	// next event does not count against the next write.
	if !r.writing {
		if at := r.pageDeadline.Load(); at != nil {
			r.deadline(*at)
		} else {
			r.deadline(time.Now().Add(pageTimeout))
		}
		r.writing = true
	}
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
// keepalive can precede the initial task while it waits for capacity.
func (r *taskResponse) Flush() {
	if err := http.NewResponseController(r.ResponseWriter).Flush(); err != nil {
		r.cancel()
		return
	}
	if r.data {
		r.release(false)
		r.data = false
	}
	r.writing = false
	r.deadline(time.Time{})
}

// A concurrent disconnect must win over arming or clearing a deadline.
func (r *taskResponse) deadline(at time.Time) {
	controller := http.NewResponseController(r.ResponseWriter)
	_ = controller.SetWriteDeadline(at)
	if r.ctx.Err() != nil {
		_ = controller.SetWriteDeadline(time.Now())
	}
}

// release gives up the room for a page, and its deadline.
func (r *taskResponse) release(closed bool) {
	if r == nil {
		return
	}
	r.initial.Lock()
	defer r.initial.Unlock()
	r.closed = closed
	r.freePage()
	r.pageDeadline.Store(nil)
}

var errTaskBusy = coded(a2a.ErrServerError, "task history is busy, retry later", "task_response_busy")

type pageReservation struct {
	cost   int64
	finish func()
}

// Charge only the selected turns, before reading their items. A refresh
// can select a larger page, even within the same request.
func (r *pageReservation) admit(ctx context.Context, q *taskResponses, perTurn int64) func(int) error {
	return func(count int) error {
		cost := max(taskBytes, int64(count)*perTurn)
		if r.finish != nil && r.cost >= cost {
			return nil
		}
		r.freePage()
		r.cost = cost
		var err error
		r.finish, err = q.pages.Acquire(ctx, personOf(ctx), cost, 0)
		return err
	}
}

func (r *pageReservation) freePage() {
	if r.finish != nil {
		r.finish()
		r.finish = nil
	}
}

// A keepalive may block while the first page is still being selected.
func (r *taskResponse) beginPage(ctx context.Context) (context.Context, context.CancelFunc) {
	if r == nil {
		return context.WithTimeout(ctx, pageTimeout)
	}
	deadline := time.Now().Add(pageTimeout)
	r.pageDeadline.Store(&deadline)
	// Leave the binding time to report a read timeout before writes expire.
	return context.WithDeadline(ctx, deadline.Add(-time.Second))
}

func (a *api) history(ctx context.Context, session uuid.UUID, query store.HistoryQuery) (historyPage, error) {
	finishLookup(ctx)
	perTask := int64(turnEstimate)
	if query.Items {
		query.Limit = min(query.Limit, taskPage)
		perTask = taskBytes
	}
	response := responseOf(ctx)
	ctx, cancel := response.beginPage(ctx)
	defer cancel()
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
	query.Admit = response.admit(ctx, response.queue, perTask)
	page, err := read()
	if errors.Is(err, capacity.ErrBusy) {
		// Wait outside the transaction and reselect the entire page. A larger
		// replacement must pass admission again.
		response.finish, err = response.queue.pages.Acquire(ctx, personOf(ctx), response.cost, pageWait)
		if err == nil {
			page, err = read()
		}
		if errors.Is(err, capacity.ErrBusy) {
			return historyPage{}, errTaskBusy
		}
	}
	return page, err
}
