package driver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/events/eventstest"
	"aviary/supervisor/internal/events/resp"
	"aviary/supervisor/internal/metrics"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/sandbox/runnertest"
	"aviary/supervisor/internal/sandbox/sandboxtest"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

// The runner stays in the parent so its execution and history survive SIGKILL.
// The child sees the same already awake sandbox throughout its lifetime.
type crashSandbox struct {
	delayedRunner
	seen sandbox.Sandbox
}

func (s crashSandbox) Sandbox(context.Context, string) (sandbox.Sandbox, error) { return s.seen, nil }
func (s crashSandbox) SetEgress(context.Context, string, sandbox.Egress) error  { return nil }

func redisStreams(t *testing.T) *events.Streams {
	client, err := resp.Open(eventstest.URL(t, "redis"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return events.New(client, time.Hour)
}

const crashWorker = "AVIARY_TEST_CRASH_WORKER"

type workerConfig struct {
	Database, Runner string
	Actor            sandbox.Sandbox
}

func (c workerConfig) start(t *testing.T) func() {
	t.Helper()
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.CommandContext(t.Context(), binary, "-test.run=^TestSupervisorCrash$")
	child.Env = append(os.Environ(), crashWorker+"="+string(data))
	var output bytes.Buffer
	child.Stdout, child.Stderr = &output, &output
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	kill := func() {
		if child.ProcessState != nil {
			return
		}
		err := child.Process.Kill()
		wait := child.Wait()
		if err != nil || child.ProcessState == nil || child.ProcessState.Exited() || t.Failed() || strings.Contains(output.String(), "DATA RACE") {
			t.Errorf("worker: kill %v, wait %v\n%s", err, wait, output.String())
		}
	}
	t.Cleanup(kill)
	return kill
}

func TestSupervisorCrash(t *testing.T) {
	if data := os.Getenv(crashWorker); data != "" {
		var c workerConfig
		if err := json.Unmarshal([]byte(data), &c); err != nil {
			t.Fatal(err)
		}
		service := crashSandbox{delayedRunner{sandboxtest.New(t), c.Actor.Name, sandbox.RunnerAt(c.Runner)}, c.Actor}
		New(testConfig(), service, storetest.Open(t, c.Database), redisStreams(t), metrics.New(nil)).Run(t.Context())
		return
	}
	for _, point := range []string{
		"prepared", "granted", "before claim", "before adopt", "activated",
		"started", "first item", "unsaved suffix", "tool", "pieces", "byte limit", "event limit", "time limit", "saved", "confirmed",
		"waiting", "answer accepted", "answer sent", "answer confirmed", "finished", "committed",
		"lost", "cancelled and lost",
	} {
		t.Run(point, func(t *testing.T) { crashAt(t, point) })
	}
}

// Delay a request or lose its response independently of the process that
// sent it. The successor talks to the same runner without the delay.
type crashRunner struct {
	target   *runnertest.Runner
	point    string
	blocked  atomic.Bool
	stops    atomic.Int32
	delayed  []byte
	resolved chan struct{}
	external string
	t        *testing.T
}

func (r *crashRunner) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	body, err := io.ReadAll(req.Body)
	var cmd map[string]json.RawMessage
	if err != nil || json.Unmarshal(body, &cmd) != nil {
		http.Error(w, "invalid command", 400)
		return
	}
	req.Body = io.NopCloser(bytes.NewReader(body))
	if cmd["stop"] != nil {
		r.stops.Add(1)
	}
	if cmd["activate"] != nil && r.external != "" {
		r.target.ServeHTTP(w, req)
		reply, err := http.Post(r.external, "application/json", bytes.NewReader(cmd["activate"]))
		if err == nil {
			reply.Body.Close()
			r.t.Error("external call unexpectedly received a reply")
		}
		return
	}
	// Hold the HTTP reply until the harness has emitted its resolution.
	// Before that event a retry on the next sweep would be legitimate.
	if cmd["answer_approval"] != nil && (r.blocked.Load() || r.point != "answer accepted" && r.point != "answer sent") {
		reply := httptest.NewRecorder()
		r.target.ServeHTTP(reply, req)
		select {
		case <-r.resolved:
			w.WriteHeader(reply.Code)
		case <-req.Context().Done():
		}
		return
	}
	if r.blocked.Load() {
		if r.point == "before adopt" && cmd["adopt"] != nil {
			r.release(200, "active")
		}
		r.target.ServeHTTP(w, req)
		return
	}
	switch {
	case r.point == "prepared" && cmd["prepare"] != nil,
		r.point == "activated" && cmd["activate"] != nil,
		r.point == "confirmed" && cmd["confirm"] != nil,
		r.point == "answer sent" && cmd["answer_approval"] != nil:
		r.target.ServeHTTP(httptest.NewRecorder(), req)
	case (r.point == "granted" || r.point == "before claim" || r.point == "before adopt") && cmd["activate"] != nil,
		r.point == "saved" && cmd["confirm"] != nil,
		r.point == "answer accepted" && cmd["answer_approval"] != nil:
		r.delayed = body
	default:
		r.target.ServeHTTP(w, req)
		return
	}
	r.blocked.Store(true)
	<-req.Context().Done()
}

func (r *crashRunner) release(code int, reason string) {
	req := httptest.NewRequest("POST", "/control", bytes.NewReader(r.delayed))
	reply := httptest.NewRecorder()
	r.target.ServeHTTP(reply, req)
	if reply.Code != code || !strings.Contains(reply.Body.String(), reason) {
		r.t.Errorf("delayed command: %d %s, want %d %s", reply.Code, reply.Body.String(), code, reason)
	}
}

func crashAt(t *testing.T, point string) {
	i := install(t)
	i.events = redisStreams(t)
	session := i.idle()
	name := sandbox.ID("", session.ID)
	r := &crashRunner{target: i.service.Runners.Runner(name), point: point, t: t, resolved: make(chan struct{})}
	next := New(i.config, i.service, i.store, i.events, metrics.New(nil))
	turn := i.send(next, session, "once")
	if _, _, err := next.create(ctx, session.ID, "", "opencode", sandbox.Egress{}); err != nil {
		t.Fatal(err)
	}
	actor, err := i.service.Resume(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	if at, err := i.store.DispatchTurn(ctx, turn.ID); err != nil || at.IsZero() {
		t.Fatal(at, err)
	}

	lost := point == "lost" || point == "cancelled and lost"
	var calls atomic.Int32
	if lost {
		external := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
			var execution sandbox.Execution
			granted, err := i.store.Turn(ctx, turn.ID)
			if err != nil || json.NewDecoder(req.Body).Decode(&execution) != nil || execution.Owner.TurnID != turn.ID || execution.ExecutionID != granted.ExecutionID {
				t.Error("external call does not match grant")
			}
			calls.Add(1)
			panic(http.ErrAbortHandler)
		}))
		t.Cleanup(external.Close)
		r.external = external.URL
	}
	server := httptest.NewServer(r)
	t.Cleanup(server.Close)
	next.sandboxes = delayedRunner{i.service, name, sandbox.RunnerAt(server.URL)}
	kill := workerConfig{i.database, server.URL, actor}.start(t)
	saved := func() storetest.Record {
		record, err := storetest.ReadRecord(ctx, i.store, turn.ID)
		if err != nil {
			t.Fatal(err)
		}
		return record
	}
	waitFor := func(n uint64) {
		t.Helper()
		i.eventually("output is published", func() bool {
			tail, err := i.events.Tail(ctx, turn.ID)
			return err == nil && tail == events.OutputID(n)
		})
	}
	crashed := false
	crash := func(at string, seq uint64) {
		t.Helper()
		if point != at {
			return
		}
		kill()
		before := saved()
		output := seq
		switch point {
		case "committed":
			output--
		case "pieces":
			output = 3 // They are not told by themselves.
		}
		if before.Checkpoint.RecordedSeq != seq || before.Checkpoint.LastOutputSeq != output || (before.Turn.ExecutionID != uuid.Nil) != (point != "prepared") {
			t.Fatalf("before takeover: %+v", before.Checkpoint)
		}
		if point == "before claim" {
			r.release(200, "active")
		}
		if lost {
			if point == "cancelled and lost" {
				i.cancel(turn.ID, false)
			}
			i.service.Lose(name)
		}
		crashed = true
		if point == "committed" {
			next.sweep(t.Context())
			i.left(next, turn.ID)
			return
		}
		i.start(next)
	}

	switch point {
	case "prepared", "granted", "before claim", "before adopt", "activated":
		i.eventually("control request is in flight", r.blocked.Load)
		crash(point, 0)
	}
	if point == "granted" {
		end := i.ended(turn.ID)
		if !failed(end, store.FailureRunner) || !end.OutcomeUnknown || !end.RecordIncomplete || end.StartedAt != nil || i.service.Activations() != 0 || r.stops.Load() != 1 {
			t.Fatalf("unconfirmed grant: %+v, activations %d, stops %d", end, i.service.Activations(), r.stops.Load())
		}
		r.release(409, "stale_control")
		following := i.send(next, session, "next")
		startedNext := i.service.Turn(t)
		r.release(404, "execution_missing")
		startedNext.Tell("started", started)
		startedNext.Tell("finished", finished)
		if i.ended(following.ID).State != store.TurnCompleted || startedNext.ID != following.ID.String() || i.service.Activations() != 3 {
			t.Fatal("delayed activation affected the next turn")
		}
		return
	}
	given := i.service.Turn(t)
	given.Tell("started", started)
	waitFor(1)
	crash("started", 1)
	if lost {
		crash(point, 1)
		end := i.ended(turn.ID)
		if !end.OutcomeUnknown || !end.RecordIncomplete || end.LastOutputSeq != 1 || point == "lost" && !failed(end, store.FailureSandboxLost) || point != "lost" && end.State != store.TurnCancelled {
			t.Fatalf("lost runner: %+v", end)
		}
		if calls.Load() != 1 || i.service.Activations() != 1 || r.stops.Load() != 0 {
			t.Fatalf("external calls %d, activations %d, stops %d", calls.Load(), i.service.Activations(), r.stops.Load())
		}
		return
	}

	given.Tell("message.delta", map[string]string{"text": "one"})
	waitFor(2)
	crash("first item", 2)
	given.Tell("message.delta", map[string]string{"text": " two"})
	waitFor(3)
	crash("unsaved suffix", 2)
	seq := uint64(3)
	text := "one two"
	var dropped int
	switch point {
	case "time limit":
		i.eventually("idle output is saved", func() bool { return i.turn(turn.ID).LastOutputSeq == seq })
		crash(point, seq)
	case "tool":
		given.Tell("tool.call", map[string]string{"id": "t1"})
		seq++
	case "pieces":
		// The writer has saved a part of a body and nothing that names it.
		output := strings.Repeat("abcd", checkpointBytes)
		value := v1.Body{At: "/output", ID: "4", End: int64(len(output))}
		piece := func(n int) {
			given.Tell("body", map[string]any{"body": "4", "start": n * checkpointBytes, "text": output[n*checkpointBytes : (n+1)*checkpointBytes]})
		}
		piece(0)
		piece(1)
		i.eventually("pieces are saved", func() bool { return saved().Checkpoint.RecordedSeq == 5 })
		crash(point, 5)
		piece(2)
		piece(3)
		given.Tell("tool.call", map[string]any{"id": "t1", "output": "abcd", "bodies": []v1.Body{value}})
		seq = 8
		i.eventually("the tool is saved with its output", func() bool {
			record := saved()
			return len(record.Items) == 2 && strings.Contains(string(record.Items[1].Item), `"`+output+`"`)
		})
	case "byte limit":
		suffix := strings.Repeat("x", checkpointBytes)
		given.Tell("message.delta", map[string]string{"text": suffix})
		text += suffix
		seq++
	case "event limit":
		for range checkpointEvents - 1 {
			given.Tell("message.delta", map[string]string{"text": "z"})
		}
		text += strings.Repeat("z", checkpointEvents-1)
		seq += checkpointEvents - 1
	case "saved", "confirmed":
		for range 15 {
			given.Tell("message.delta", map[string]string{"text": longPiece})
			text += longPiece
			seq++
		}
		i.eventually("confirmation is in flight", r.blocked.Load)
		dropped = int(seq)
	}
	if seq > 3 {
		waitFor(seq)
		if !crashed {
			crash(point, seq)
		}
	}
	given.Tell("approval.requested", asks)
	waitFor(seq + 1)
	crash("waiting", seq+1)
	i.answer(turn.ID, "1", nil)
	if point == "answer accepted" || point == "answer sent" {
		i.eventually("answer is in flight", r.blocked.Load)
		crash(point, seq+1)
	}
	if request, option := given.Answered(t); request != "1" || option != "once" {
		t.Fatal(request, option)
	}
	if point == "answer accepted" || point == "saved" {
		r.release(409, "stale_control")
	}
	if n := given.Confirmed(); n < dropped || dropped == 0 && n != 0 {
		t.Fatalf("the runner dropped %d events, want %d", n, dropped)
	}
	given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
	close(r.resolved)
	waitFor(seq + 2)
	crash("answer confirmed", seq+2)
	if point == "finished" {
		// The runner ends before the successor attaches.
		kill()
	}
	given.Tell("finished", map[string]any{"stop_reason": "end_turn", "usage": store.Usage{TotalTokens: 7}})
	crash("finished", seq+2)
	end := i.ended(turn.ID)
	crash("committed", seq+3)
	record := saved()
	if !crashed || end.State != store.TurnCompleted || end.RecordIncomplete || end.OutcomeUnknown || record.Checkpoint.RecordedSeq != seq+3 || end.LastOutputSeq != seq+2 {
		t.Fatalf("after takeover: %+v, %+v", end, record.Checkpoint)
	}
	var message struct{ Text string }
	if len(record.Items) == 0 || json.Unmarshal(record.Items[0].Item, &message) != nil || message.Text != text {
		t.Fatal("text changed after replay")
	}
	if tokens := i.sessionOf(session.ID).Usage.TotalTokens; tokens != 7 {
		t.Fatalf("session was charged %d tokens, want 7", tokens)
	}
	if given.AnswerCount() != 1 || len(record.Requests) != 1 || !record.Requests[0].Resolved {
		t.Fatalf("answers %d, requests %+v", given.AnswerCount(), record.Requests)
	}
	if !slices.Equal(i.service.Given(), []string{turn.ID.String()}) || i.service.Activations() != 1 || r.stops.Load() != 0 {
		t.Fatalf("runs %v, activations %d, stops %d", i.service.Given(), i.service.Activations(), r.stops.Load())
	}
}
