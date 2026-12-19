package api

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/google/uuid"

	"aviary/supervisor/internal/events/memory"
	"aviary/supervisor/internal/store"
)

func TestLargeTaskQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		closing := make(chan struct{})
		q := newTaskResponses(closing)
		ctx := t.Context()
		if err := q.acquire(ctx); err != nil {
			t.Fatal(err)
		}
		defer func() { <-q.active }()
		queued := func(ctx context.Context) <-chan error {
			result := make(chan error, 1)
			go func() { result <- q.acquire(ctx) }()
			synctest.Wait()
			return result
		}
		cancelled, cancel := context.WithCancel(ctx)
		first := queued(cancelled)
		cancel()
		if err := <-first; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}

		start := time.Now()
		waiters := make([]<-chan error, cap(q.waiting))
		for i := range waiters {
			waiters[i] = queued(ctx)
		}
		if err := q.acquire(ctx); !errors.Is(err, a2a.ErrServerError) || time.Since(start) != 0 {
			t.Fatal("full queue did not refuse immediately", err)
		}
		for _, result := range waiters {
			if err := <-result; !errors.Is(err, a2a.ErrServerError) || time.Since(start) != taskQueueWait {
				t.Fatal("wrong wait deadline", err, time.Since(start))
			}
		}

		last := queued(ctx)
		close(closing)
		if err := <-last; !errors.Is(err, context.Canceled) || len(q.waiting) != 0 {
			t.Fatal("waiter survived shutdown", err)
		}
	})
}

type blockedTaskWriter struct {
	*httptest.ResponseRecorder
	conn net.Conn
}

func (w blockedTaskWriter) SetWriteDeadline(at time.Time) error { return w.conn.SetWriteDeadline(at) }
func (w blockedTaskWriter) Write(b []byte) (int, error)         { return w.conn.Write(b) }

func TestLargeTaskBlockedWrite(t *testing.T) {
	for _, stop := range []string{"slow client", "cancel", "shutdown"} {
		t.Run(stop, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				closing := make(chan struct{})
				q := newTaskResponses(closing)
				server, client := net.Pipe()
				defer server.Close()
				defer client.Close()
				w := blockedTaskWriter{httptest.NewRecorder(), server}
				written := make(chan error, 1)
				finish := make(chan struct{})
				serve := q.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					response := r.Context().Value(taskResponseKey{}).(*taskResponse)
					active, err := response.start(r.Context())
					if err != nil {
						written <- err
						return
					}
					_, err = w.Write([]byte("task"))
					written <- err
					<-finish
					if active.Err() == nil {
						t.Error("read context still active")
					}
				}))
				start := time.Now()
				go serve.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "/", nil))
				synctest.Wait()
				want := time.Duration(0)
				switch stop {
				case "cancel":
					cancel()
				case "shutdown":
					close(closing)
				default:
					want = largeTaskTimeout
				}
				err := <-written
				synctest.Wait()
				if !errors.Is(err, os.ErrDeadlineExceeded) || time.Since(start) != want {
					t.Errorf("write stopped after %s: %v", time.Since(start), err)
				}
				if len(q.active) != 1 {
					t.Error("slot released before the SDK returned")
				}
				close(finish)
				synctest.Wait()
				if len(q.active) != 0 {
					t.Fatal("slot leaked")
				}
			})
		})
	}
}

type admittedWriter struct {
	*httptest.ResponseRecorder
	admitted func()
}

func (w admittedWriter) SetWriteDeadline(time.Time) error {
	w.admitted()
	return nil
}

func TestLargeTaskBindings(t *testing.T) {
	ctx, st, turn, cp := newRecordedTurn(t)
	progress := messageProgress(1, 0, strings.Repeat("x", historyBytes))
	if _, err := st.FinishTurnRecord(ctx, cp.WriterID, cp, &progress, store.Outcome{StopReason: "end_turn"}); err != nil {
		t.Fatal(err)
	}
	h := answerHandler(st, memory.New())
	q := newTaskResponses(nil)
	rest := q.wrap(a2asrv.NewRESTHandler(h))
	rpc := q.wrap(a2asrv.NewJSONRPCHandler(h))
	path := "/tasks?contextId=" + turn.SessionID.String() + "&pageSize=1"
	get := func() *http.Request {
		return httptest.NewRequestWithContext(ctx, "POST", "/", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"GetTask","params":{"id":"`+turn.ID.String()+`"}}`))
	}

	// A saturated queue refuses either binding before either reads the
	// large body. Requests for just the status still go through.
	q.active <- struct{}{}
	for range cap(q.waiting) {
		q.waiting <- struct{}{}
	}
	for _, req := range []struct {
		handler http.Handler
		request *http.Request
	}{
		{rest, httptest.NewRequestWithContext(ctx, "GET", path, nil)},
		{rpc, get()},
	} {
		w := httptest.NewRecorder()
		req.handler.ServeHTTP(w, req.request)
		if !strings.Contains(w.Body.String(), "task_response_busy") {
			t.Fatalf("missing retry code: %.500s", w.Body.String())
		}
	}
	status := httptest.NewRecorder()
	rest.ServeHTTP(status, httptest.NewRequestWithContext(ctx, "GET", path+"&historyLength=0", nil))
	var page a2a.ListTasksResponse
	if err := json.Unmarshal(status.Body.Bytes(), &page); err != nil || len(page.Tasks) != 1 || len(page.Tasks[0].History) != 0 {
		t.Fatalf("status while busy: %.500s, %v", status.Body.String(), err)
	}
	<-q.active
	for range cap(q.waiting) {
		<-q.waiting
	}

	// A new, small turn becomes the first match between the size check
	// and admission. The result and its cursor must use the new snapshot.
	var next store.Turn
	w := admittedWriter{httptest.NewRecorder(), func() {
		var err error
		next, _, err = st.CreateTurn(ctx, uuid.New(), turn.SessionID, nil, store.Person{}, "", 0)
		if err != nil {
			t.Fatal(err)
		}
	}}
	rest.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", path, nil))
	page = a2a.ListTasksResponse{}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || page.TotalSize != 2 || len(page.Tasks) != 1 || string(page.Tasks[0].ID) != next.ID.String() || page.NextPageToken != "2" || len(q.active) != 0 {
		t.Fatalf("refreshed page: %.500s, %v", w.Body.String(), err)
	}
}

func TestTaskContent(t *testing.T) {
	turn := store.Turn{ID: uuid.New(), State: store.TurnCompleted}
	v := &turnView{turn: turn, items: []json.RawMessage{
		json.RawMessage(`{"type":"message","text":"first"}`),
		json.RawMessage(`{"type":"thought","text":"hidden"}`),
		json.RawMessage(`{"type":"message","text":"second"}`),
		json.RawMessage(`{"type":"message","content":[{"type":"resource_link","uri":"https://example.org/file"}]}`),
	}}
	limit := 2
	task, err := taskOf(t.Context(), v, named{}, nil, true, &limit)
	if err != nil || len(task.History) != 2 || len(task.Artifacts) != 1 {
		t.Fatal(task, err)
	}
	parts := task.Artifacts[0].Parts
	if len(parts) != 3 || parts[0].Text() != "first" || parts[1].Text() != "\n\nsecond" || task.History[0].Parts[0].Text() != "second" ||
		parts[2].Content != a2a.URL("https://example.org/file") || parts[2].Content != task.History[1].Parts[0].Content {
		t.Fatalf("history or artifact changed: %+v", task)
	}
}
