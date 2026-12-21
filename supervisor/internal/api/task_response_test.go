package api

import (
	"bytes"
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
		waiters := make([]<-chan error, taskWaiters)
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
		if err := <-last; !errors.Is(err, context.Canceled) {
			t.Fatal("waiter survived shutdown", err)
		}
		free, err := q.waiting.Acquire(ctx, store.Person{}, taskWaiters, 0)
		if err != nil {
			t.Fatal("waiter leaked", err)
		}
		free()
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
	free, err := q.waiting.Acquire(ctx, store.Person{}, taskWaiters, 0)
	if err != nil {
		t.Fatal(err)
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
	history := httptest.NewRecorder()
	turns := httptest.NewRequestWithContext(ctx, "GET", "/v1/sessions/"+turn.SessionID.String()+"/turns", nil)
	turns.SetPathValue("session", turn.SessionID.String())
	h.responses = q
	handler(h.listTurns).ServeHTTP(history, turns)
	if history.Code != 200 || !strings.Contains(history.Body.String(), "excerpts") || history.Body.Len() > 8192 {
		t.Errorf("session preview blocked by a large task: %d, %d bytes", history.Code, history.Body.Len())
	}
	status := httptest.NewRecorder()
	rest.ServeHTTP(status, httptest.NewRequestWithContext(ctx, "GET", path+"&historyLength=0", nil))
	var page a2a.ListTasksResponse
	if err := json.Unmarshal(status.Body.Bytes(), &page); err != nil || len(page.Tasks) != 1 || len(page.Tasks[0].History) != 0 {
		t.Fatalf("status while busy: %.500s, %v", status.Body.String(), err)
	}
	<-q.active
	free()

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
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || page.TotalSize != 2 || len(page.Tasks) != 1 || string(page.Tasks[0].ID) != next.ID.String() || page.NextPageToken == "" || len(q.active) != 0 {
		t.Fatalf("refreshed page: %.500s, %v", w.Body.String(), err)
	}
	last := httptest.NewRecorder()
	rest.ServeHTTP(last, httptest.NewRequestWithContext(ctx, "GET", path+"&historyLength=0&pageToken="+page.NextPageToken, nil))
	page = a2a.ListTasksResponse{}
	if err := json.Unmarshal(last.Body.Bytes(), &page); err != nil || page.TotalSize != 2 || len(page.Tasks) != 1 || string(page.Tasks[0].ID) != turn.ID.String() || page.NextPageToken != "" {
		t.Fatalf("page after admission: %.500s, %v", last.Body.String(), err)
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

type snapshotWriter struct {
	*httptest.ResponseRecorder
	released chan struct{}
}

func (w *snapshotWriter) SetWriteDeadline(at time.Time) error {
	if at.IsZero() {
		close(w.released)
	}
	return nil
}

func TestLargeTaskSubscription(t *testing.T) {
	ctx, st, turn, cp := newRecordedTurn(t)
	h := answerHandler(st, memory.New())
	if ok, err := h.events.Follow(ctx, turn.ID, cp.WriterID, time.Minute); err != nil || !ok {
		t.Fatal(ok, err)
	}
	prefix := strings.Repeat("A", 4<<20)
	cp, err := st.SaveTurnCheckpoint(ctx, cp.WriterID, cp, messageProgress(2, 0, prefix))
	if err != nil {
		t.Fatal(err)
	}

	q := newTaskResponses(nil)
	for _, rpc := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		server := q.wrap(a2asrv.NewRESTHandler(h))
		req := httptest.NewRequestWithContext(ctx, "GET", "/tasks/"+turn.ID.String()+":subscribe", nil)
		if rpc {
			server = q.wrap(a2asrv.NewJSONRPCHandler(h))
			req = httptest.NewRequestWithContext(ctx, "POST", "/", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"SubscribeToTask","params":{"id":"`+turn.ID.String()+`"}}`))
		}
		w := &snapshotWriter{httptest.NewRecorder(), make(chan struct{})}
		done := make(chan struct{})
		go func() {
			defer close(done)
			server.ServeHTTP(w, req)
		}()
		select {
		case <-w.released:
			if len(q.active) != 0 || !w.Flushed || !bytes.Contains(w.Body.Bytes(), []byte(prefix[:512])) || w.Body.Len() > 8192 || !strings.Contains(w.Body.String(), "end=4194304") {
				t.Error("slot must cover the snapshot through flush only")
			}
		case <-done:
			t.Errorf("stream ended early: %.200s", w.Body.Bytes())
		case <-ctx.Done():
			t.Error("snapshot still holds the slot")
		}
		cancel()
		<-done
	}
}

func TestLargeTaskKeepalive(t *testing.T) {
	q := newTaskResponses(nil)
	w := &snapshotWriter{httptest.NewRecorder(), make(chan struct{})}
	serve := q.wrap(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		response := req.Context().Value(taskResponseKey{}).(*taskResponse)
		if _, err := response.start(req.Context()); err != nil {
			t.Fatal(err)
		}
		for _, line := range []string{": keep-alive\n\n", "id: snapshot\n", "data: {}\n\n"} {
			if _, err := w.Write([]byte(line)); err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(line, ":") {
				w.(http.Flusher).Flush()
			}
			if len(q.active) != 1 {
				t.Fatal("premature release")
			}
		}
		w.(http.Flusher).Flush()
		if len(q.active) != 0 {
			t.Fatal("slot held for live events")
		}
	}))
	serve.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
}

type stopOnCancel struct {
	*memory.Log
	stop func()
}

func (l stopOnCancel) Announce(ctx context.Context, channel string, id uuid.UUID) error {
	l.stop()
	return l.Log.Announce(ctx, channel, id)
}

func TestLargeTaskCancelWhileBusy(t *testing.T) {
	ctx, st, turn, cp := newRecordedTurn(t)
	q := newTaskResponses(nil)
	q.active <- struct{}{}
	free, err := q.waiting.Acquire(ctx, store.Person{}, taskWaiters, 0)
	if err != nil {
		t.Fatal(err)
	}
	h := answerHandler(st, stopOnCancel{memory.New(), func() {
		saved, err := st.FollowTurn(ctx, turn.ID)
		if err != nil {
			t.Fatal(err)
		}
		progress := messageProgress(2, 0, strings.Repeat("x", historyBytes))
		end, err := st.FinishTurnRecord(ctx, cp.WriterID, saved.Checkpoint, &progress, store.Outcome{StopReason: "cancelled"})
		if err != nil || end.State != store.TurnCancelled {
			t.Fatal(end.State, err)
		}
	}})
	server := q.wrap(a2asrv.NewRESTHandler(h))
	request := func() *http.Request {
		return httptest.NewRequestWithContext(ctx, "POST", "/tasks/"+turn.ID.String()+":cancel", nil)
	}
	busy := httptest.NewRecorder()
	server.ServeHTTP(busy, request())
	if !strings.Contains(busy.Body.String(), "task_response_busy") || !strings.Contains(busy.Body.String(), turn.ID.String()) {
		t.Fatalf("missing recovery information: %.300s", busy.Body.Bytes())
	}
	end, err := st.Turn(ctx, turn.ID)
	if err != nil || end.State != store.TurnCancelled {
		t.Fatal("response queue blocked cancellation", err)
	}

	<-q.active
	free()
	w := admittedWriter{httptest.NewRecorder(), func() {
		if len(q.active) != 1 {
			t.Error("no admission for cancellation result")
		}
	}}
	server.ServeHTTP(w, request())
	var task a2a.Task
	if err := json.Unmarshal(w.Body.Bytes(), &task); err != nil || task.Status.State != a2a.TaskStateCanceled || len(task.Artifacts[0].Parts[0].Text()) != 1024 || !strings.Contains(w.Body.String(), "end=10485760") || len(q.active) != 0 {
		t.Fatalf("lost cancellation result: %.200s, %v", w.Body.Bytes(), err)
	}
}

// Small responses also compete for memory. One caller reaching its share
// must leave a page for someone else, across both protocols.
func TestSharedHistoryBudget(t *testing.T) {
	ctx, st, turn, cp := newRecordedTurn(t)
	progress := messageProgress(1, 0, "done")
	if _, err := st.FinishTurnRecord(ctx, cp.WriterID, cp, &progress, store.Outcome{StopReason: "end_turn"}); err != nil {
		t.Fatal(err)
	}
	h := answerHandler(st, memory.New())
	q := newTaskResponses(nil)
	alice := store.Person{Issuer: "test", Subject: "alice"}
	bob := store.Person{Issuer: "test", Subject: "bob"}
	free, err := q.pages.Acquire(ctx, alice, historyBytes, 0)
	if err != nil {
		t.Fatal(err)
	}
	rpc := q.wrap(a2asrv.NewJSONRPCHandler(h))
	result := httptest.NewRecorder()
	rpc.ServeHTTP(result, httptest.NewRequestWithContext(fromPerson(ctx, alice), "POST", "/", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"GetTask","params":{"id":"`+turn.ID.String()+`"}}`)))
	if !strings.Contains(result.Body.String(), "task_response_busy") || !strings.Contains(result.Body.String(), turn.ID.String()) {
		t.Fatal(result.Body.String())
	}
	h.responses = q
	for i, who := range []store.Person{alice, bob, alice} {
		if i == 2 {
			free()
		}
		req := httptest.NewRequestWithContext(fromPerson(ctx, who), "GET", "/v1/sessions/"+turn.SessionID.String()+"/turns", nil)
		req.SetPathValue("session", turn.SessionID.String())
		w := httptest.NewRecorder()
		handler(h.listTurns).ServeHTTP(w, req)
		if i == 0 {
			if w.Code != 429 {
				t.Errorf("preview exceeded shared limit: %d", w.Code)
			}
			continue
		}
		if w.Code != 200 || !strings.Contains(w.Body.String(), "done") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	release, err := q.pages.Acquire(ctx, store.Person{}, 2*historyBytes, 0)
	if err != nil {
		t.Fatal("page budget leaked", err)
	}
	release()
}
