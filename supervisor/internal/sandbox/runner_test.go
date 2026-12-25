package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/sandbox/runnertest"
)

var ctx = context.Background()

// running starts a fake runner and returns its controls and a client of it.
func running(t *testing.T) (*runnertest.Runners, *Runner) {
	t.Helper()
	runners := runnertest.New(t)
	server := httptest.NewServer(runners.Runner("a-sandbox"))
	t.Cleanup(server.Close)
	return runners, &Runner{address: server.URL, http: server.Client(), quiet: time.Minute}
}

func testOwner() Owner {
	return Owner{SessionID: uuid.New(), TurnSeq: 1, TurnID: uuid.New(), ControlSeq: 1}
}

func runTurn(t *testing.T, runner *Runner, owner Owner, input Turn) Execution {
	t.Helper()
	held, err := runner.Prepare(ctx, owner, input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Activate(ctx, held.Execution); err != nil {
		t.Fatal(err)
	}
	return held.Execution
}

// read returns the events of the turn after the one numbered after, each as
// "seq name data".
func read(runner *Runner, turn Execution, after uint64) ([]string, error) {
	var events []string
	err := runner.Replay(ctx, turn, int64(after), func(event Event) error {
		events = append(events, fmt.Sprintf("%d %s %s", event.Seq, event.Name, event.Data))
		return nil
	})
	return events, err
}

func same(got []string, want ...string) bool {
	return strings.Join(got, "\n") == strings.Join(want, "\n")
}

// outcome waits for a result on done.
func outcome(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the result")
		return nil
	}
}

func TestARunnerIsGivenATurn(t *testing.T) {
	ctx := context.Background()
	s, runner := running(t)
	first := testOwner()
	remote, local := uuid.New(), uuid.New()
	start := Turn{
		Prompt:       []json.RawMessage{json.RawMessage(`{"type": "text", "text": "hello"}`)},
		Instructions: "be kind",
		Environment:  map[string]string{"AVIARY_LLM_MODEL": "a-model"},
		McpServers: []McpServer{
			{ID: remote, Name: "docs", Transport: "http", URL: "https://mcp.example.com/mcp", Headers: []McpHeader{{Name: "x-key", Value: "k"}}},
			{ID: local, Name: "files", Transport: "stdio", Command: "npx", Args: []string{"-y", "files"}, Env: map[string]string{"ROOT": "/home"}},
		},
	}
	held, err := runner.Prepare(ctx, first, start)
	if err != nil || len(s.Given()) != 0 {
		t.Fatalf("prepare = %+v, %v, starts = %v", held, err, s.Given())
	}
	if again := runTurn(t, runner, first, start); again != held.Execution {
		t.Fatal("retry replaced the reservation")
	}
	turn := s.Turn(t)
	if turn.Sandbox != "a-sandbox" || turn.ID != first.TurnID.String() || turn.Text != "hello" || turn.Instructions != "be kind" ||
		turn.Environment["AVIARY_LLM_MODEL"] != "a-model" || len(turn.McpServers) != 2 {
		t.Fatalf("runner got %+v", turn)
	}
	if got := turn.McpServers[0]; got.ID != remote.String() || got.Name != "docs" || got.Transport != "http" ||
		got.URL != "https://mcp.example.com/mcp" || len(got.Headers) != 1 || got.Headers[0].Name != "x-key" || got.Command != "" {
		t.Errorf("runner got the server %+v", got)
	}
	if got := turn.McpServers[1]; got.ID != local.String() || got.Transport != "stdio" || got.Command != "npx" ||
		len(got.Args) != 2 || got.Env["ROOT"] != "/home" || got.URL != "" {
		t.Errorf("runner got the server %+v", got)
	}
	// The runner runs one turn at a time.
	_, err = runner.Prepare(ctx, first, Turn{Prompt: said("changed")})
	expectRefusal(t, err, InputConflict)
	second := testOwner()
	second.SessionID, second.TurnSeq = first.SessionID, 2
	_, err = runner.Prepare(ctx, second, Turn{Prompt: said("and then")})
	expectRefusal(t, err, Busy)
	turn.Tell("finished", map[string]string{"stop_reason": "end_turn"})
	runTurn(t, runner, second, Turn{Prompt: said("and then")})
	if next := s.Turn(t); next.ID != second.TurnID.String() || next.Text != "and then" {
		t.Errorf("runner got %+v", next)
	}
}

func TestTheEventsOfATurnAreReadInTheirOrderUntilItEnds(t *testing.T) {
	ctx := context.Background()
	s, runner := running(t)
	id := runTurn(t, runner, testOwner(), Turn{Prompt: said("hello")})
	turn := s.Turn(t)
	turn.Tell("started", map[string]string{"harness_session_id": "s-1"})
	heard := make(chan Event, 16)
	done := make(chan error, 1)
	go func() {
		done <- runner.Replay(ctx, id, 0, func(event Event) error {
			heard <- event
			return nil
		})
	}()
	// Events arrive as they are sent.
	if event := <-heard; event.Seq != 1 || event.Name != "started" || string(event.Data) != `{"harness_session_id":"s-1"}` {
		t.Fatalf("first event = %+v", event)
	}
	turn.Tell("message.delta", map[string]string{"text": "hi"})
	if event := <-heard; event.Seq != 2 || event.Name != "message.delta" {
		t.Fatalf("second event = %+v", event)
	}
	turn.Tell("finished", map[string]string{"stop_reason": "end_turn"})
	turn.Tell("message.delta", map[string]string{"text": "too late"})
	if err := outcome(t, done); err != nil {
		t.Fatal(err)
	}
	if event := <-heard; event.Seq != 3 || event.Name != "finished" || len(heard) != 0 {
		t.Fatalf("last event = %+v, followed by %d more", event, len(heard))
	}
	// Reading can start after any event.
	events, err := read(runner, id, 1)
	if err != nil || !same(events, `2 message.delta {"text":"hi"}`, `3 finished {"stop_reason":"end_turn"}`) {
		t.Errorf("events after 1 = %q, %v", events, err)
	}
	if events, err := read(runner, id, 3); err != nil || len(events) != 0 {
		t.Errorf("events after 3 = %q, %v", events, err)
	}
	// each can stop the reading.
	enough := errors.New("enough")
	err = runner.Replay(ctx, id, 0, func(Event) error { return enough })
	if !errors.Is(err, enough) {
		t.Errorf("Replay = %v, want the error from each", err)
	}
}

func TestAReadingThatWasCutOffIsReadOnFromWhereItWas(t *testing.T) {
	ctx := context.Background()
	s, runner := running(t)
	id := runTurn(t, runner, testOwner(), Turn{Prompt: said("hello")})
	turn := s.Turn(t)
	turn.Tell("started", map[string]string{"harness_session_id": "s-1"})
	turn.Tell("message.delta", map[string]string{"text": "one"})
	heard := make(chan Event, 16)
	done := make(chan error, 1)
	go func() {
		done <- runner.Replay(ctx, id, 0, func(event Event) error {
			heard <- event
			return nil
		})
	}()
	<-heard
	last := <-heard
	turn.Cut()
	if err := outcome(t, done); err == nil {
		t.Fatal("Replay on a cut stream = nil, want an error")
	}
	turn.Tell("message.delta", map[string]string{"text": "two"})
	turn.Tell("finished", map[string]string{"stop_reason": "end_turn"})
	events, err := read(runner, id, last.Seq)
	if err != nil || !same(events, `3 message.delta {"text":"two"}`, `4 finished {"stop_reason":"end_turn"}`) {
		t.Errorf("resumed events = %q, %v", events, err)
	}
}

func TestWhatATurnIsToldReachesItsRunner(t *testing.T) {
	ctx := context.Background()
	s, runner := running(t)
	id := runTurn(t, runner, testOwner(), Turn{Prompt: said("hello")})
	turn := s.Turn(t)
	if err := runner.AnswerApproval(ctx, id, "1", "allow-once"); err != nil {
		t.Fatal(err)
	}
	if request, option := turn.Answered(t); request != "1" || option != "allow-once" {
		t.Errorf("answered request %q with option %q", request, option)
	}
	if _, err := runner.Stop(ctx, id, time.Minute); err != nil {
		t.Fatal(err)
	}
	turn.Stopped(t)

	// A turn that the runner does not have, because it has moved on to
	// another or restarted.
	other := id
	other.Owner.TurnID = uuid.New()
	_, err := runner.Stop(ctx, other, time.Minute)
	expectRefusal(t, err, ExecutionMissing)
	expectRefusal(t, runner.AnswerApproval(ctx, other, "1", "allow-once"), ExecutionMissing)
	_, err = read(runner, other, 0)
	expectRefusal(t, err, ExecutionMissing)
}

// saying returns a client of a server that answers event stream requests
// with what say writes.
func saying(t *testing.T, say func(w http.ResponseWriter, r *http.Request)) *Runner {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		say(w, r)
	}))
	t.Cleanup(server.Close)
	return &Runner{address: server.URL, http: server.Client(), quiet: time.Minute}
}

func testExecution() Execution {
	return Execution{Owner: testOwner(), ExecutionID: uuid.New()}
}

func TestTheLinesBetweenTheEventsOfATurnAreNoEvents(t *testing.T) {
	runner := saying(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, ": the runner is there\n\n")
		fmt.Fprint(w, "event: started\ndata: {\"harness_session_id\":\ndata: \"s-1\"}\nid: 1\n\n")
		fmt.Fprint(w, ":\n\nretry: 10\n\n")
		fmt.Fprint(w, "id:2\r\nevent:finished\r\ndata:{}\r\n\r\n")
	})
	events, err := read(runner, testExecution(), 0)
	if err != nil || !same(events, "1 started {\"harness_session_id\":\n\"s-1\"}", "2 finished {}") {
		t.Errorf("events = %q, %v", events, err)
	}
}

func TestWhatARunnerTellsWrongIsNotTaken(t *testing.T) {
	wrong := map[string]string{
		"out-of-order event":      "id: 2\nevent: started\ndata: {}\n\n",
		"repeated event":          "id: 1\nevent: started\ndata: {}\n\nid: 1\nevent: started\ndata: {}\n\n",
		"event without ID":        "event: started\ndata: {}\n\n",
		"event with invalid JSON": "id: 1\nevent: started\ndata: {\n\n",
		"event without data":      "id: 1\nevent: started\n\n",
		"oversized event":         "id: 1\nevent: started\ndata: \"" + strings.Repeat("a", eventLimit) + "\"\n\n",
	}
	for what, said := range wrong {
		runner := saying(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, said) })
		events, err := read(runner, testExecution(), 0)
		if err == nil || (len(events) != 0 && what != "repeated event") {
			t.Errorf("%s accepted: %q", what, events)
		}
		if tooLarge := errors.Is(err, ErrEventTooLarge); tooLarge != (what == "oversized event") {
			t.Errorf("%s: error = %v", what, err)
		}
	}
}

func TestARunnerThatSaysNothingIsGivenUp(t *testing.T) {
	// A runner that sends keepalives and then ends the turn.
	patient := saying(t, func(w http.ResponseWriter, _ *http.Request) {
		for range 10 {
			time.Sleep(20 * time.Millisecond)
			fmt.Fprint(w, ": the runner is there\n\n")
			w.(http.Flusher).Flush()
		}
		fmt.Fprint(w, "id: 1\nevent: finished\ndata: {}\n\n")
	})
	patient.quiet = 100 * time.Millisecond
	if events, err := read(patient, testExecution(), 0); err != nil || !same(events, "1 finished {}") {
		t.Errorf("events = %q, %v", events, err)
	}
	// A runner that sends nothing, and one that does not respond at all.
	silent := saying(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	silent.quiet = 50 * time.Millisecond
	if _, err := read(silent, testExecution(), 0); !errors.Is(err, errSilent) {
		t.Errorf("Replay from a silent runner = %v, want errSilent", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { _, _ = io.Copy(io.Discard, r.Body); <-r.Context().Done() }))
	t.Cleanup(server.Close)
	deaf := &Runner{address: server.URL, http: server.Client(), quiet: 50 * time.Millisecond}
	if _, err := read(deaf, testExecution(), 0); !errors.Is(err, errSilent) {
		t.Errorf("Replay from an unresponsive runner = %v, want errSilent", err)
	}
	// Cancelling ctx is not reported as silence.
	ctx, stop := context.WithCancel(context.Background())
	time.AfterFunc(20*time.Millisecond, stop)
	silent.quiet = time.Minute
	err := silent.Replay(ctx, testExecution(), 0, func(Event) error { return nil })
	if !errors.Is(err, context.Canceled) || errors.Is(err, errSilent) {
		t.Errorf("Replay after cancel = %v, want context.Canceled", err)
	}
}

// said returns a prompt of one text block with the text.
func said(text string) []json.RawMessage {
	block, _ := json.Marshal(map[string]string{"type": "text", "text": text})
	return []json.RawMessage{block}
}
