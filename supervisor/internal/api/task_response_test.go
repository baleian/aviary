package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"iter"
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
	"github.com/jackc/pgx/v5"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/capacity"
	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/events/memory"
	"aviary/supervisor/internal/metrics"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
	"aviary/supervisor/internal/turnrecord"
)

func pageHeld(t *testing.T, q *taskResponses) bool {
	t.Helper()
	done, err := q.pages.Acquire(t.Context(), store.Person{}, 2*historyBytes, 0)
	if errors.Is(err, capacity.ErrBusy) {
		return true
	}
	if err != nil {
		t.Fatal(err)
	}
	done()
	return false
}

func TestTaskPageQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		closing, stop := context.WithCancel(t.Context())
		defer stop()
		q := newTaskResponses(closing)
		release, err := q.pages.Acquire(t.Context(), store.Person{}, 2*historyBytes, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		queued := func(ctx context.Context) <-chan error {
			result := make(chan error, 1)
			handler := q.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, err := q.pages.Acquire(r.Context(), store.Person{}, 1, pageWait)
				result <- err
			}))
			go handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, "GET", "/", nil))
			synctest.Wait()
			return result
		}
		cancelled, cancel := context.WithCancel(t.Context())
		first := queued(cancelled)
		cancel()
		if err := <-first; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		start := time.Now()
		var waiters [8]<-chan error
		for i := range waiters {
			waiters[i] = queued(t.Context())
		}
		if err := <-queued(t.Context()); !errors.Is(err, capacity.ErrBusy) || time.Since(start) != 0 {
			t.Fatal("full queue did not refuse immediately", err)
		}
		for _, result := range waiters {
			if err := <-result; !errors.Is(err, capacity.ErrBusy) || time.Since(start) != pageWait {
				t.Fatal("wrong wait deadline", err, time.Since(start))
			}
		}
		last := queued(t.Context())
		stop()
		if err := <-last; !errors.Is(err, context.Canceled) {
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
				closing, shutdown := context.WithCancel(t.Context())
				defer shutdown()
				q := newTaskResponses(closing)
				server, client := net.Pipe()
				defer server.Close()
				defer client.Close()
				w := blockedTaskWriter{httptest.NewRecorder(), server}
				written := make(chan error, 1)
				finish := make(chan struct{})
				serve := q.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					response := r.Context().Value(taskResponseKey{}).(*taskResponse)
					var err error
					response.finish, err = q.pages.Acquire(r.Context(), store.Person{}, 256<<10, 0)
					until := time.Now().Add(pageTimeout / 2)
					response.pageDeadline.Store(&until)
					if err != nil {
						written <- err
						return
					}
					_, err = w.Write([]byte("task"))
					written <- err
					<-finish
					if r.Context().Err() == nil {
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
					shutdown()
				default:
					want = pageTimeout / 2
				}
				err := <-written
				synctest.Wait()
				if !errors.Is(err, os.ErrDeadlineExceeded) || time.Since(start) != want {
					t.Errorf("write stopped after %s: %v", time.Since(start), err)
				}
				if !pageHeld(t, q) {
					t.Error("reservation released before the SDK returned")
				}
				close(finish)
				synctest.Wait()
				if pageHeld(t, q) {
					t.Fatal("reservation leaked")
				}
			})
		})
	}
}

// Leave the stream open after the initial task so the SDK has to write
// both idle keepalives and a later update.
type slowSubscription struct {
	a2asrv.RequestHandler
	update    chan struct{}
	readDelay time.Duration
}

func (s slowSubscription) SubscribeToTask(ctx context.Context, req *a2a.SubscribeToTaskRequest) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		if s.readDelay > 0 {
			response := ctx.Value(taskResponseKey{}).(*taskResponse)
			response.initial.Lock()
			read, cancel := response.beginPage(ctx)
			var err error
			response.finish, err = response.queue.pages.Acquire(read, store.Person{}, taskBytes, 0)
			if err == nil {
				select {
				case <-read.Done():
					err = read.Err()
				case <-time.After(s.readDelay):
				}
			}
			cancel()
			response.initial.Unlock()
			if err != nil {
				yield(nil, err)
				return
			}
		}
		task := &a2a.Task{ID: req.ID, Status: a2a.TaskStatus{State: a2a.TaskStateWorking}}
		if !yield(task, nil) {
			return
		}
		select {
		case <-s.update:
			yield(a2a.NewStatusUpdateEvent(task, a2a.TaskStateWorking, a2a.NewMessage(a2a.MessageRoleAgent, a2a.NewTextPart(strings.Repeat("x", 8192)))), nil)
			<-ctx.Done()
		case <-ctx.Done():
		}
	}
}

type bufferedStream struct {
	blockedTaskWriter
	body *bufio.Writer
}

func (w bufferedStream) Write(p []byte) (int, error) { return w.body.Write(p) }
func (w bufferedStream) FlushError() error           { return w.body.Flush() }
func (w bufferedStream) Flush()                      { _ = w.FlushError() }

func TestTaskStreamWriteDeadline(t *testing.T) {
	for _, binding := range []string{"rest", "rpc"} {
		for _, stop := range []string{"initial keepalive", "read timeout", "blocked error", "update", "keepalive", "cancel", "shutdown"} {
			t.Run(binding+"/"+stop, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) { checkStreamWrite(t, binding, stop) })
			})
		}
	}
}

func checkStreamWrite(t *testing.T, binding, stop string) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	closing, shutdown := context.WithCancel(t.Context())
	defer shutdown()
	s := slowSubscription{update: make(chan struct{})}
	switch stop {
	case "initial keepalive":
		s.readDelay = keepalive + time.Second
	case "read timeout", "blocked error":
		s.readDelay = pageTimeout + time.Second
	}
	alive := a2asrv.WithTransportKeepAlive(keepalive)
	handler := a2asrv.NewRESTHandler(s, alive)
	req := httptest.NewRequestWithContext(ctx, "GET", "/tasks/task:subscribe", nil)
	if binding == "rpc" {
		handler = a2asrv.NewJSONRPCHandler(s, alive)
		req = httptest.NewRequestWithContext(ctx, "POST", "/", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"SubscribeToTask","params":{"id":"task"}}`))
	}
	server, peer := net.Pipe()
	defer server.Close()
	defer peer.Close()
	w := bufferedStream{blockedTaskWriter{httptest.NewRecorder(), server}, bufio.NewWriter(server)}
	a := &api{
		admission: newAdmission(8<<20, metrics.New(nil)),
		driver:    driver.New(driver.Config{MaxMessageBytes: 8 << 20}, nil, nil, nil, nil),
	}
	a.calls = capacity.New[store.Person](2, 2, 0)
	req.URL.Path = "/a2a" + req.URL.Path
	q := newTaskResponses(closing)
	wrapped := a.logged(a.admit(http.StripPrefix("/a2a", q.wrap(handler))))
	start := time.Now()
	done := make(chan struct{})
	go func() {
		defer close(done)
		wrapped.ServeHTTP(w, req)
	}()
	read := func(want string) {
		var frame [4096]byte
		n, err := peer.Read(frame[:])
		if err != nil || !strings.Contains(string(frame[:n]), want) {
			t.Fatalf("want %s, got %q, %v", want, frame[:n], err)
		}
	}
	if s.readDelay > 0 {
		if stop == "initial keepalive" {
			time.Sleep(keepalive)
		} else {
			read(": keep-alive")
		}
		if !pageHeld(t, q) {
			t.Fatal("first page released during read")
		}
	} else {
		// Keep reading past the page deadline, then stop. The large
		// update blocks in Write and the short comment in Flush.
		read("data:")
		for range 3 {
			read(": keep-alive")
		}
		if stop == "keepalive" {
			time.Sleep(keepalive)
		} else {
			close(s.update)
		}
		start = time.Now()
	}
	synctest.Wait()
	other, err := a.calls.Acquire(t.Context(), store.Person{}, 1, 0)
	if err != nil {
		t.Fatal("other requests blocked", err)
	}
	defer other()
	if _, err := a.calls.Acquire(t.Context(), store.Person{}, 1, 0); !errors.Is(err, capacity.ErrBusy) {
		t.Fatal("connection not held", err)
	}
	wait := pageTimeout
	switch stop {
	case "read timeout":
		if err := peer.SetReadDeadline(start.Add(pageTimeout + time.Second)); err != nil {
			t.Fatal(err)
		}
		if binding == "rpc" {
			read(`"error":{"code":-32603`)
		} else {
			read(`"status":"DEADLINE_EXCEEDED"`)
		}
		wait = time.Since(start)
		if wait >= pageTimeout || ctx.Err() != nil {
			t.Fatalf("no time left for an error at %s: %v", wait, ctx.Err())
		}
	case "cancel":
		cancel()
		wait = 0
	case "shutdown":
		shutdown()
		wait = 0
	}
	select {
	case <-done:
		if elapsed := time.Since(start); elapsed != wait {
			t.Fatalf("blocked for %s, want %s", elapsed, wait)
		}
	case <-time.After(wait - time.Since(start) + time.Second):
		t.Fatal("stalled stream kept its connection")
	}
	if pageHeld(t, q) {
		t.Fatal("page not released")
	}
	free, err := a.calls.Acquire(t.Context(), store.Person{}, 1, 0)
	if err != nil {
		t.Fatal("connection not released", err)
	}
	free()
}

// waitingCall answers once look is done, as SendMessage does.
type waitingCall struct {
	a2asrv.RequestHandler
	closing <-chan struct{}
	look    func(last bool) (bool, error)
}

func (c waitingCall) SendMessage(ctx context.Context, _ *a2a.SendMessageRequest) (a2a.SendMessageResult, error) {
	if err := waitFor(ctx, c.closing, nil, c.look); err != nil {
		return nil, err
	}
	return &a2a.Task{ID: "task", Status: a2a.TaskStatus{State: a2a.TaskStateCompleted}}, nil
}

// A call that waits sends a blank line now and then. From the first one on, it
// answers with the task or not at all. What passes by does not end it.
func TestWaitingCall(t *testing.T) {
	busy, gone := busyTask(uuid.New()), store.ErrNotFound
	for _, test := range []struct {
		name string
		// done is when the task is, and stops when the Supervisor does. fails
		// is what looking for the task meets.
		done, stops time.Duration
		fails       func(after time.Duration) error
		took        time.Duration
		lines       int
		want        error
	}{
		{"soon", 10 * time.Second, 0, nil, 15 * time.Second, 0, nil},
		{"late", 40 * time.Second, 0, nil, 45 * time.Second, 2, nil},
		{"stopped", time.Hour, 20 * time.Second, nil, 20 * time.Second, 1, nil},
		{"busy at first", time.Minute, 0, func(time.Duration) error { return busy }, 0, 0, busy},
		{"busy for ever", time.Hour, 0, func(after time.Duration) error {
			if after > 0 {
				return busy
			}
			return nil
		}, retryFor + retryRead, 4, busy},
		{"busy for a while", 25 * time.Second, 0, func(after time.Duration) error {
			if after > 10*time.Second && after < 32*time.Second {
				return busy
			}
			return nil
		}, 32 * time.Second, 2, nil},
		{"gone later", time.Hour, 0, func(after time.Duration) error {
			if after > 20*time.Second {
				return gone
			}
			return nil
		}, 30 * time.Second, 1, gone},
	} {
		for _, binding := range []string{"rest", "rpc"} {
			t.Run(test.name+"/"+binding, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					start := time.Now()
					closing := make(chan struct{})
					if test.stops > 0 {
						time.AfterFunc(test.stops, func() { close(closing) })
					}
					call := waitingCall{closing: closing, look: func(last bool) (bool, error) {
						if test.fails != nil {
							if err := test.fails(time.Since(start)); err != nil {
								return false, err
							}
						}
						return last || time.Since(start) >= test.done, nil
					}}
					message := `{"message":{"messageId":"m","role":"ROLE_USER","parts":[{"text":"hi"}]}}`
					handler, path := a2asrv.NewRESTHandler(call), "/message:send"
					if binding == "rpc" {
						handler, path = a2asrv.NewJSONRPCHandler(call), "/"
						message = `{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":` + message + `}`
					}
					w, cut := httptest.NewRecorder(), false
					func() {
						defer func() { cut = recover() == http.ErrAbortHandler }()
						newTaskResponses(t.Context()).wrap(handler).ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "POST", path, strings.NewReader(message)))
					}()
					told := w.Body.String()
					if lines := len(told) - len(strings.TrimLeft(told, "\n")); lines != test.lines || time.Since(start) != test.took {
						t.Errorf("%d blank lines in %v, want %d in %v", lines, time.Since(start), test.lines, test.took)
					}
					if test.want != nil && binding == "rest" && test.lines > 0 {
						// Nothing after the status could tell the error.
						if !cut || strings.TrimSpace(told) != "" {
							t.Fatalf("cut off %v after %q", cut, told)
						}
						return
					}
					var answer struct {
						Task   *a2a.Task
						Result struct{ Task *a2a.Task }
						Error  json.RawMessage
					}
					if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil || cut || !strings.Contains(w.Header().Get("Content-Type"), "json") {
						t.Fatalf("%v, cut off %v: %s %q", err, cut, w.Header(), told)
					}
					task := answer.Task
					if binding == "rpc" {
						task = answer.Result.Task
					}
					if (test.want == nil) != (task != nil && task.ID == "task") || (test.want != nil) != (answer.Error != nil) {
						t.Fatalf("answered %q", told)
					}
				})
			})
		}
	}
}

// A client that went away does not keep a call waiting.
func TestWaitingCallWithoutClient(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server, client := net.Pipe()
		defer server.Close()
		client.Close()
		start := time.Now()
		var err error
		newTaskResponses(t.Context()).wrap(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			err = waitFor(r.Context(), nil, nil, func(bool) (bool, error) { return false, nil })
		})).ServeHTTP(blockedTaskWriter{httptest.NewRecorder(), server}, httptest.NewRequestWithContext(t.Context(), "POST", "/", nil))
		if err == nil || time.Since(start) != keepalive {
			t.Fatalf("waited %v: %v", time.Since(start), err)
		}
	})
}

// A call that waits looks for its task again if it could not read it, and
// keeps no room until then: the turn may go on for hours before it is due.
func TestDueTask(t *testing.T) {
	database := storetest.New(t)
	ctx, st, turn, cp := recordedTurnIn(t, database)
	db, err := pgx.Connect(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(context.Background())
	change := func(sql string) {
		if _, err := db.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	h, q := answerHandler(st, memory.New()), newTaskResponses(t.Context())
	q.wrap(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		due := func() (*a2a.Task, error) { return h.due(r.Context(), turn.ID, true, false, nil) }
		empty := func() {
			t.Helper()
			if pageHeld(t, q) || responseOf(r.Context()).pageDeadline.Load() != nil {
				t.Error("the call keeps room for a page, or its deadline")
			}
		}
		if task, err := due(); task != nil || err != nil {
			t.Fatalf("while the turn runs: %v, %v", task, err)
		}
		if _, err := st.FinishTurnRecord(ctx, cp.WriterID, cp, nil, store.Outcome{StopReason: "end_turn"}); err != nil {
			t.Fatal(err)
		}
		free, err := q.pages.Acquire(ctx, store.Person{}, 2*historyBytes, 0)
		if err != nil {
			t.Fatal(err)
		}
		var refusal *a2a.Error
		if task, err := due(); task != nil || !errors.As(err, &refusal) || !strings.Contains(refusal.Error(), turn.ID.String()) {
			t.Errorf("without room: %v, %v", task, err)
		}
		free()
		empty()
		// The items are read last, once there is room for them.
		change("alter table turn_items rename column fields to gone")
		if task, err := due(); task != nil || err == nil {
			t.Errorf("without its items: %v, %v", task, err)
		}
		empty()
		change("alter table turn_items rename column gone to fields")
		if task, err := due(); err != nil || task.Status.State != a2a.TaskStateCompleted {
			t.Fatalf("with room: %v, %v", task, err)
		}
	})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, "POST", "/", nil))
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
	progress := messageProgress(1, "", strings.Repeat("x", historyBytes))
	if _, err := st.FinishTurnRecord(ctx, cp.WriterID, cp, &progress, store.Outcome{StopReason: "end_turn"}); err != nil {
		t.Fatal(err)
	}
	h := answerHandler(st, memory.New())
	q := newTaskResponses(t.Context())
	rest := q.wrap(a2asrv.NewRESTHandler(h))
	rpc := q.wrap(a2asrv.NewJSONRPCHandler(h))
	path := "/tasks?contextId=" + turn.SessionID.String() + "&pageSize=1"
	get := func() *http.Request {
		return httptest.NewRequestWithContext(ctx, "POST", "/", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"GetTask","params":{"id":"`+turn.ID.String()+`"}}`))
	}

	// A large original fits in one ordinary reservation on both bindings.
	free, err := q.pages.Acquire(ctx, store.Person{}, 2*historyBytes-taskBytes, 0)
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
		if w.Code != 200 || w.Body.Len() > 8192 || !strings.Contains(w.Body.String(), "end=10485760") {
			t.Fatalf("unexpected preview: %.500s", w.Body.String())
		}
	}
	free()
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
	next, _, err := st.CreateTurn(ctx, uuid.New(), turn.SessionID, nil, store.Person{}, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	rest.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", path, nil))
	page = a2a.ListTasksResponse{}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || page.TotalSize != 2 || len(page.Tasks) != 1 || string(page.Tasks[0].ID) != next.ID.String() || page.NextPageToken == "" || pageHeld(t, q) {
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
	v := &turnView{turn: turn, items: []turnrecord.Item{
		{Seq: 1, Item: json.RawMessage(`{"type":"message","text":"first"}`)},
		{Seq: 2, Item: json.RawMessage(`{"type":"thought","text":"hidden"}`)},
		{Seq: 3, Item: json.RawMessage(`{"type":"message","text":"second"}`)},
		{Seq: 4, Item: json.RawMessage(`{"type":"message","content":[{"type":"resource_link","uri":"https://example.org/file"}]}`)},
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
	cp, err := st.SaveTurnCheckpoint(ctx, cp.WriterID, cp, messageProgress(2, "", prefix))
	if err != nil {
		t.Fatal(err)
	}

	q := newTaskResponses(t.Context())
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
			if pageHeld(t, q) || !w.Flushed || !bytes.Contains(w.Body.Bytes(), []byte(prefix[:512])) || w.Body.Len() > 8192 || !strings.Contains(w.Body.String(), "end=4194304") {
				t.Error("reservation must cover the snapshot through flush only")
			}
		case <-done:
			t.Errorf("stream ended early: %.200s", w.Body.Bytes())
		case <-ctx.Done():
			t.Error("snapshot still holds the reservation")
		}
		cancel()
		<-done
	}
}

func TestLargeTaskKeepalive(t *testing.T) {
	q := newTaskResponses(t.Context())
	w := httptest.NewRecorder()
	serve := q.wrap(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		response := req.Context().Value(taskResponseKey{}).(*taskResponse)
		var err error
		response.finish, err = q.pages.Acquire(req.Context(), store.Person{}, 256<<10, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range []string{": keep-alive\n\n", "id: snapshot\n", "data: {}\n\n"} {
			if _, err := w.Write([]byte(line)); err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(line, ":") {
				w.(http.Flusher).Flush()
			}
			if !pageHeld(t, q) {
				t.Fatal("premature release")
			}
		}
		w.(http.Flusher).Flush()
		if pageHeld(t, q) {
			t.Fatal("reservation held for live events")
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
	q := newTaskResponses(t.Context())
	free, err := q.pages.Acquire(ctx, store.Person{}, 2*historyBytes, 0)
	if err != nil {
		t.Fatal(err)
	}
	h := answerHandler(st, stopOnCancel{memory.New(), func() {
		saved, err := st.FollowTurn(ctx, turn.ID)
		if err != nil {
			t.Fatal(err)
		}
		progress := messageProgress(2, "", strings.Repeat("x", historyBytes))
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

	free()
	w := admittedWriter{httptest.NewRecorder(), func() {
		if !pageHeld(t, q) {
			t.Error("no admission for cancellation result")
		}
	}}
	server.ServeHTTP(w, request())
	var task a2a.Task
	if err := json.Unmarshal(w.Body.Bytes(), &task); err != nil || task.Status.State != a2a.TaskStateCanceled || len(task.Artifacts[0].Parts[0].Text()) != 1024 || !strings.Contains(w.Body.String(), "end=10485760") || pageHeld(t, q) {
		t.Fatalf("lost cancellation result: %.200s, %v", w.Body.Bytes(), err)
	}
}

// Whoever reads the task of an operation that has taken effect is told which
// one it is, even if others keep it from the database for too long.
func TestTaskBehindOthers(t *testing.T) {
	database := storetest.New(t)
	ctx, _, turn, _ := recordedTurnIn(t, database)
	st := storetest.Open(t, database+"?pool_max_conns=1")
	waiting, release := storetest.Stall(t, database, "providers")
	read := make(chan error, 1)
	go func() {
		_, err := st.Providers(store.ByPerson(ctx, alice, time.Now), agentOf(ctx).Space)
		read <- err
	}()
	for waiting() == 0 {
		time.Sleep(time.Millisecond)
	}
	synctest.Test(t, func(t *testing.T) {
		h := answerHandler(st, memory.New())
		h.responses = newTaskResponses(t.Context())
		start := time.Now()
		var err error
		h.responses.wrap(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			_, _, err = h.snapshot(store.ByPerson(r.Context(), bob, time.Now), turn, nil)
		})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), "POST", "/", nil))
		var refusal *a2a.Error
		if !errors.As(err, &refusal) || !strings.Contains(refusal.Error(), turn.ID.String()) || time.Since(start) >= pageTimeout {
			t.Errorf("after %v: %v", time.Since(start), err)
		}
	})
	release()
	if err := <-read; err != nil {
		t.Error("the read before it:", err)
	}
}

func TestShortSessionUsesSelectedTurns(t *testing.T) {
	ctx, st, turn, _ := newRecordedTurn(t)
	h := answerHandler(st, memory.New())
	q := h.responses
	// Other readers leave just enough room for one small response.
	free, err := q.pages.Acquire(ctx, store.Person{}, 2*historyBytes-taskBytes, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer free()
	w := admittedWriter{httptest.NewRecorder(), func() {
		if release, err := q.pages.Acquire(ctx, store.Person{}, 1, 0); !errors.Is(err, capacity.ErrBusy) {
			if release != nil {
				release()
			}
			t.Fatal("missing page reservation", err)
		}
	}}
	if err := h.turnPage(w, httptest.NewRequestWithContext(ctx, "GET", "/", nil), turn.SessionID, 100, 50); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), turn.ID.String()) {
		t.Fatal(w.Code, w.Body.String())
	}
	release, err := q.pages.Acquire(ctx, store.Person{}, taskBytes, 0)
	if err != nil {
		t.Fatal("page reservation not returned", err)
	}
	release()
}

// Small responses also compete for memory. One caller reaching its share
// must leave a page for someone else, across both protocols.
func TestSharedHistoryBudget(t *testing.T) {
	ctx, st, turn, cp := newRecordedTurn(t)
	progress := messageProgress(1, "", "done")
	if _, err := st.FinishTurnRecord(ctx, cp.WriterID, cp, &progress, store.Outcome{StopReason: "end_turn"}); err != nil {
		t.Fatal(err)
	}
	h := answerHandler(st, memory.New())
	q := newTaskResponses(t.Context())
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

// The turns take what the responses after them fill, and are listed without
// their events when there is no room for those.
func TestFollowUpsWithoutRoom(t *testing.T) {
	database := storetest.New(t)
	ctx, st, turn, _ := recordedTurnIn(t, database)
	stream := uuid.New()
	storetest.Exec(t, database, `insert into session_work (session_id, stream_id, start_seq, charged_to, parent, cancellable, state, id)
		values ($1, $2, 1, $3, 's', false, 'running', gen_random_uuid())`, turn.SessionID, stream, turn.ID)
	body := `{"data":{"text":"` + strings.Repeat("x", 200<<10) + `"}}`
	storetest.Exec(t, database, `insert into session_events (session_id, stream_id, seq, harness_id, work, name, body)
		values ($1, $2, 1, $2, 1, 'message.delta', $3)`, turn.SessionID, stream, []byte(body))
	h := answerHandler(st, memory.New())
	for _, test := range []struct {
		name string
		left int64
		has  bool
	}{{"with room", taskBytes + int64(len(body)), true}, {"a byte short", taskBytes + int64(len(body)) - 1, false}} {
		t.Run(test.name, func(t *testing.T) {
			free, err := h.responses.pages.Acquire(ctx, alice, historyBytes-test.left, 0)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequestWithContext(fromPerson(ctx, alice), "GET", "/v1/sessions/"+turn.SessionID.String()+"/turns", nil)
			req.SetPathValue("session", turn.SessionID.String())
			w := httptest.NewRecorder()
			handler(h.listTurns).ServeHTTP(w, req)
			var listed v1.Turns
			if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil || w.Code != 200 || len(listed.Turns) != 1 || len(listed.Turns[0].FollowUps) != 1 {
				t.Fatal(w.Code, w.Body.String(), err)
			}
			if events := listed.Turns[0].FollowUps[0].Events; (events != nil) != test.has {
				t.Errorf("listed with events %v, want %v", events != nil, test.has)
			}
			free()
			all, err := h.responses.pages.Acquire(ctx, alice, historyBytes, 0)
			if err != nil {
				t.Fatal("page budget leaked", err)
			}
			all()
		})
	}
}
