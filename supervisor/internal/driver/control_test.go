package driver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/metrics"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/sandbox/sandboxtest"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
	"aviary/supervisor/internal/turnrecord"
)

type delayedRunner struct {
	*sandboxtest.Service
	name   string
	client *sandbox.Runner
}

func (s delayedRunner) Runner(name string) *sandbox.Runner {
	if name == s.name {
		return s.client
	}
	return s.Service.Runner(name)
}

func TestStopDeadlineQuarantinesOnlyOneSession(t *testing.T) {
	t.Run("cancel", func(t *testing.T) { checkQuarantine(t, false) })
	t.Run("output limit", func(t *testing.T) { checkQuarantine(t, true) })
}

func checkQuarantine(t *testing.T, overLimit bool) {
	i := install(t, func(c *Config) { c.CancelGrace = 400 * time.Millisecond })
	sender := store.Person{Issuer: "test", Subject: "alice"}
	session := i.idleAs(sender)
	name := sandbox.ID("", session.ID)
	target := i.service.Runners.Runner(name)
	var stops, probes, commands atomic.Int32
	var stopped, unreachable atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		req.Body = io.NopCloser(bytes.NewReader(body))
		var cmd struct{ Stop, Inspect json.RawMessage }
		if json.Unmarshal(body, &cmd) != nil {
			t.Error("invalid command")
			return
		}
		switch {
		case cmd.Stop != nil:
			stops.Add(1)
			<-req.Context().Done()
			stopped.Store(true)
			return
		case cmd.Inspect != nil:
			probes.Add(1)
			if unreachable.Load() {
				panic(http.ErrAbortHandler)
			}
		default:
			commands.Add(1)
		}
		target.ServeHTTP(w, req)
	}))
	t.Cleanup(server.Close)
	service := delayedRunner{i.service, name, sandbox.RunnerAt(server.URL)}
	makeDriver := func(sweep time.Duration) *Driver {
		config := i.config
		config.Sweep = sweep
		return New(config, service, storetest.Open(t, i.database), redisStreams(t), metrics.New(nil))
	}
	first := makeDriver(i.config.Sweep)
	i.events = first.events
	leave := i.start(first)
	turn, err := first.Accept(ctx, store.Submission{AgentID: session.AgentID, SessionID: session.ID, Message: sent("one"), Sender: sender})
	if err != nil {
		t.Fatal(err)
	}
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("approval.requested", asks)
	i.eventually("waiting for approval", func() bool { return i.turn(turn.ID).WaitingSince != nil })
	if overLimit {
		for range store.MaxTurnEvents - 2 {
			given.Tell("hidden", nil)
		}
	} else {
		i.cancel(turn.ID, true)
	}
	i.eventually("stop in flight", func() bool { return stops.Load() == 1 })
	queued := i.send(first, session, "behind")
	other := i.send(first, &store.Session{AgentID: session.AgentID}, "independent")
	second := i.service.Turn(t)
	if second.ID != other.ID.String() {
		t.Fatalf("ran %s instead of independent turn", second.ID)
	}
	second.Tell("started", started)
	second.Tell("finished", finished)
	if got := i.ended(other.ID); got.State != store.TurnCompleted {
		t.Fatal(got)
	}
	i.eventually("stop RPC cancelled and follower retired", func() bool {
		return stopped.Load() && i.turn(turn.ID).Failure != nil
	})
	i.left(first, turn.ID)
	leave()
	blocked, err := i.store.FollowTurn(ctx, turn.ID)
	if err != nil || blocked.Clock.Deadline == nil || !overLimit && blocked.Clock.Deadline.After(blocked.CancelRequestedAt.Add(i.config.CancelGrace)) ||
		overLimit && (blocked.Failure == nil || blocked.Failure.Reason != store.FailureOutputLimit || blocked.RecordedSeq != store.MaxTurnEvents-1) ||
		blocked.EndedAt != nil || i.turn(queued.ID).State != store.TurnQueued {
		t.Fatalf("unconfirmed stop: %+v %v", blocked, err)
	}
	if room, err := i.store.HasWorkerRoom(ctx, sender, other.SessionID, 1); err != nil || room {
		t.Fatalf("quarantine released the worker place: %v %v", room, err)
	}
	if _, err := first.Workspace(ctx, session.ID, sender); !errors.Is(err, store.ErrSessionBusy) {
		t.Fatalf("workspace during quarantine: %v", err)
	}
	answer := turnrecord.Answer{OptionID: "once", By: &turnrecord.Person{Issuer: sender.Issuer, Subject: sender.Subject}, Message: json.RawMessage(`{"messageId":"late"}`)}
	if _, _, err := i.store.AnswerTurnRequest(ctx, turn.ID, "1", answer); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("answer during quarantine: %v", err)
	}
	before, seen := commands.Load(), probes.Load()
	unreachable.Store(true)
	// Nothing renews the leases of a sweep by hand.
	next := makeDriver(time.Second)
	next.sweep(t.Context())
	i.left(next, turn.ID)
	next.sweep(t.Context())
	i.left(next, turn.ID)
	if current, err := i.store.FollowTurn(ctx, turn.ID); err != nil || current.Checkpoint != blocked.Checkpoint ||
		current.Clock.Deadline == nil || !current.Clock.Deadline.Equal(*blocked.Clock.Deadline) ||
		!current.Quarantined || !current.StatusChangedAt.Equal(blocked.StatusChangedAt) {
		t.Fatalf("probe changed writer, deadline or quarantine status: %+v, %v", current, err)
	}
	if probes.Load() != seen+1 || stops.Load() != 1 || commands.Load() != before || i.turn(turn.ID).EndedAt != nil {
		t.Fatalf("quarantine sent commands: inspect %d stop %d other %d", probes.Load()-seen, stops.Load(), commands.Load()-before)
	}
	given.Tell("finished", map[string]string{"stop_reason": "cancelled"})
	unreachable.Store(false)
	// Even successful inspection cannot release the session if the final write fails.
	storetest.Exec(t, i.database, "alter table turns add constraint refuse_end check (ended_at is null) not valid")
	refused := makeDriver(time.Second)
	refused.sweep(t.Context())
	i.left(refused, turn.ID)
	if open := i.turn(turn.ID); open.EndedAt != nil || !open.Quarantined {
		t.Fatalf("failed end released turn: %+v", open)
	}
	if next, err := i.store.NextTurns(ctx, 10); err != nil || len(next) != 0 {
		t.Fatalf("ready before commit: %+v %v", next, err)
	}
	storetest.Exec(t, i.database, "alter table turns drop constraint refuse_end")
	recovered := makeDriver(time.Second)
	recovered.sweep(t.Context())
	want := store.TurnCancelled
	if overLimit {
		want = store.TurnFailed
	}
	if ended := i.ended(turn.ID); ended.State != want || !ended.OutcomeUnknown || stops.Load() != 1 || commands.Load() != before {
		t.Fatalf("confirmation: %+v, stops %d, commands %d", ended, stops.Load(), commands.Load()-before)
	}
	i.left(recovered, turn.ID)
	if next, err := i.store.NextTurns(ctx, 10); err != nil || len(next) != 1 || next[0].TurnID != queued.ID {
		t.Fatalf("ready after commit: %+v %v", next, err)
	}
	i.start(recovered)
	i.start(next)
	after := i.service.Turn(t)
	after.Tell("started", started)
	after.Tell("finished", finished)
	if after.ID != queued.ID.String() || i.ended(queued.ID).State != store.TurnCompleted || i.service.Activations() != 3 {
		t.Fatalf("turns after release: %v, activations %d", i.service.Given(), i.service.Activations())
	}
}

func TestSleepingTakeoverWaitsForInput(t *testing.T) {
	i := install(t)
	i.service.KeepProcesses()
	first, leave := i.supervisor()
	turn := i.send(first, i.session(store.Agent{}), "ask twice")
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("approval.requested", asks)
	given.Tell("approval.requested", map[string]any{"id": "2", "options": asks["options"]})
	i.eventually("both questions recorded", func() bool { return len(i.told(turn.ID)) == 3 })
	leave()
	if _, err := i.service.Suspend(ctx, given.Sandbox, false); err != nil {
		t.Fatal(err)
	}
	previous, err := i.store.FollowTurn(ctx, turn.ID)
	if err != nil {
		t.Fatal(err)
	}
	prior := i.service.Woken(given.Sandbox)
	next, _ := i.supervisor()
	i.eventually("new writer", func() bool {
		seen, err := i.store.FollowTurn(ctx, turn.ID)
		return err == nil && seen.Checkpoint.WriterID != previous.Checkpoint.WriterID
	})
	time.Sleep(2 * i.config.Sweep)
	if got := i.service.Woken(given.Sandbox); got != prior {
		t.Fatalf("woke for an unanswered request: %d -> %d", prior, got)
	}
	i.answer(turn.ID, "2", nil)
	if id, option := given.Answered(t); id != "2" || option != "once" {
		t.Fatalf("got %q %q", id, option)
	}
	given.Tell("approval.resolved", map[string]string{"id": "2", "outcome": "selected", "option_id": "once"})
	given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "cancelled"})
	given.Tell("finished", finished)
	i.left(next, turn.ID)
	if got := i.ended(turn.ID); got.State != store.TurnCompleted {
		t.Fatal(got)
	}
}

func TestUnconfirmedAnswerAcrossHandoff(t *testing.T) {
	t.Run("first send fails", func(t *testing.T) { testAnswerHandoff(t, true) })
	t.Run("every send accepted", func(t *testing.T) { testAnswerHandoff(t, false) })
}

func TestSurfaceInputWithLostReplies(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("surface.update", map[string]any{"id": "form", "message": map[string]string{"name": "mail"}})
	given.Tell("surface.waiting", map[string]string{"id": "form", "request": "1"})
	for range 3 {
		readRecording(t, c, r)
	}
	readAnswers(t, d, r, c)

	execution := r.execution()
	var inspections, answers atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var command map[string]json.RawMessage
		if err := json.NewDecoder(req.Body).Decode(&command); err != nil {
			t.Error(err)
			return
		}
		switch {
		case command["inspect"] != nil:
			if inspections.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			status, err := runner.Inspect(req.Context(), execution)
			if err != nil {
				t.Error(err)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{
				"execution": execution, "state": status.State, "after": 0, "through": status.Through,
				"generation": status.Generation, "waiting": status.Waiting,
			})
		case command["answer_surface"] != nil:
			if answers.Add(1) <= 2 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			given.Tell("surface.answered", map[string]string{"id": "form", "request": "1", "text": "yes"})
			panic(http.ErrAbortHandler)
		default:
			t.Errorf("unexpected command %v", command)
		}
	}))
	defer server.Close()
	c.runner = sandbox.RunnerAt(server.URL)
	r.surface = time.Now().Add(-d.config.SurfaceAwake)
	readAnswers(t, d, r, c)
	if step, wake := c.plan(r, d.config, time.Now()); step != waitForInput || wake.IsZero() || c.parked {
		t.Fatalf("failed inspection did not defer sleep: %v, %v", step, wake)
	}
	i.answer(r.turn.ID, "1", json.RawMessage(`{"text":"yes"}`))
	readAnswers(t, d, r, c)
	if step, _ := c.plan(r, d.config, time.Now()); step != waitForInput || answers.Load() != 2 {
		t.Fatalf("persistent outage: step %v after %d attempts", step, answers.Load())
	}
	readAnswers(t, d, r, c)
	// The prompt retry saw the resolution before its SSE event was applied.
	c.runner = runner
	if r.awaiting != awaitingRunner || c.recording.caughtUp() || answers.Load() != 3 {
		t.Fatal("lost reply settled the answer or caused a duplicate delivery")
	}
	readRecording(t, c, r)
	readAnswers(t, d, r, c)
	s := checkpoint(t, i, r, 4, 4)
	if !s.Requests[0].Resolved || len(s.Items) != 2 || r.awaiting != noWait || given.AnswerCount() != 0 {
		t.Fatal("did not settle the answer exactly once")
	}
}

func testAnswerHandoff(t *testing.T, failFirst bool) {
	i := install(t, func(c *Config) { c.CancelGrace = time.Second })
	target := i.service.Runners.Runner("actor")
	var answers, streams, answerStream atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		req.Body = io.NopCloser(bytes.NewReader(body))
		var cmd struct {
			Events json.RawMessage
			Answer json.RawMessage `json:"answer_approval"`
		}
		if json.Unmarshal(body, &cmd) != nil {
			t.Error("invalid control message")
			return
		}
		if cmd.Events != nil {
			streams.Add(1)
		}
		if cmd.Answer != nil {
			if answers.Add(1) == 1 && failFirst {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			answerStream.Store(streams.Load())
		}
		target.ServeHTTP(w, req)
	}))
	t.Cleanup(server.Close)
	driver := func() *Driver {
		return New(i.config, startService{i.service, sandbox.RunnerAt(server.URL)}, i.store, i.events, metrics.New(nil))
	}
	first := driver()
	leave := i.start(first)
	turn := i.send(first, i.session(store.Agent{}), "questions")
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("approval.requested", asks)
	given.Tell("approval.requested", map[string]any{"id": "2", "options": asks["options"]})
	i.eventually("two requests", func() bool { return len(i.told(turn.ID)) == 3 })
	i.answer(turn.ID, "1", nil)
	given.Answered(t)
	before, err := i.store.FollowTurn(ctx, turn.ID)
	if err != nil || before.Clock.Waiting == nil || before.Clock.Deadline == nil {
		t.Fatalf("no recovery deadline: %+v attempts %d, %v", before.Clock, answers.Load(), err)
	}
	if streams.Load() != 1 {
		t.Fatalf("a control reply restarted the event stream: %d streams", streams.Load())
	}
	given.Cut()
	i.eventually("reconnected and retried", func() bool { return answerStream.Load() >= 2 })
	leave()
	retried, err := i.store.FollowTurn(ctx, turn.ID)
	if err != nil || retried.Checkpoint.RecordedSeq != before.Checkpoint.RecordedSeq || retried.Checkpoint.Digest != before.Checkpoint.Digest || retried.Clock.Replay.Through != 0 || retried.Clock.Deadline == nil || !retried.Clock.Deadline.Equal(*before.Clock.Deadline) {
		t.Fatalf("retry rewrote recovery: %+v, %v", retried.Clock, err)
	}
	sent := answers.Load()
	next := driver()
	i.start(next)
	i.eventually("successor retries accepted answer", func() bool { return answers.Load() > sent })
	after, err := i.store.FollowTurn(ctx, turn.ID)
	if err != nil || after.Clock.Deadline == nil || !before.Clock.Deadline.Equal(*after.Clock.Deadline) || after.Checkpoint.WriterID == before.Checkpoint.WriterID {
		t.Fatalf("deadline changed: %+v, %v", after.Clock, err)
	}
	if ended := i.ended(turn.ID); !failed(ended, store.FailureRunner) || ended.EndedAt.Before(*before.Clock.Deadline) || !ended.OutcomeUnknown {
		t.Fatalf("ended: %+v", ended)
	}
	i.left(next, turn.ID)
}

func TestUnconfirmedAnswerOnHealthyStream(t *testing.T) {
	i := install(t, func(c *Config) { c.CancelGrace = 500 * time.Millisecond })
	target := i.service.Runners.Runner("actor")
	var streams, keepalives, answers atomic.Int32
	firstSend := make(chan time.Time, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		req.Body = io.NopCloser(bytes.NewReader(body))
		var cmd struct {
			Events json.RawMessage
			Answer json.RawMessage `json:"answer_approval"`
		}
		if json.Unmarshal(body, &cmd) != nil {
			t.Error("invalid control message")
			return
		}
		switch {
		case cmd.Answer != nil:
			if answers.Add(1) == 1 {
				firstSend <- time.Now()
			}
			w.WriteHeader(http.StatusNoContent)
		case cmd.Events != nil:
			streams.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "id: 1\nevent: started\ndata: {}\n\n")
			for n, id := range []string{"1", "2"} {
				data, _ := json.Marshal(map[string]any{"id": id, "options": asks["options"]})
				fmt.Fprintf(w, "id: %d\nevent: approval.requested\ndata: %s\n\n", n+2, data)
			}
			w.(http.Flusher).Flush()
			tick := time.NewTicker(20 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-req.Context().Done():
					return
				case <-tick.C:
					fmt.Fprint(w, ": keepalive\n\n")
					w.(http.Flusher).Flush()
					keepalives.Add(1)
				}
			}
		default:
			target.ServeHTTP(w, req)
		}
	}))
	t.Cleanup(server.Close)
	driver := New(i.config, startService{i.service, sandbox.RunnerAt(server.URL)}, i.store, i.events, metrics.New(nil))
	i.start(driver)
	turn := i.send(driver, i.session(store.Agent{}), "questions")
	// Inspect must describe the same questions as the keepalive stream.
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("approval.requested", asks)
	given.Tell("approval.requested", map[string]any{"id": "2", "options": asks["options"]})
	i.eventually("two requests", func() bool { return len(i.told(turn.ID)) == 3 })
	i.answer(turn.ID, "1", nil)
	i.eventually("HTTP 204 on both send and retry", func() bool { return answers.Load() >= 2 })
	before, err := i.store.FollowTurn(ctx, turn.ID)
	if err != nil || before.Clock.Waiting == nil || before.Clock.Deadline == nil || before.Clock.Deadline.After((<-firstSend).Add(i.config.CancelGrace)) {
		t.Fatalf("missing or late recovery deadline: %+v, %v", before.Clock, err)
	}
	if ended := i.ended(turn.ID); !failed(ended, store.FailureRunner) || ended.EndedAt.Before(*before.Clock.Deadline) || !ended.OutcomeUnknown {
		t.Fatalf("ended: %+v", ended)
	}
	if streams.Load() != 1 || keepalives.Load() < 2 {
		t.Fatalf("streams %d keepalives %d", streams.Load(), keepalives.Load())
	}
}

func TestUnconfirmedAnswerWithOverlappingRequests(t *testing.T) {
	i := install(t, func(c *Config) { c.CancelGrace = time.Second })
	driver, _ := i.supervisor()
	turn := i.send(driver, i.session(store.Agent{}), "questions")
	given := i.service.Turn(t)
	current := func() store.FollowedTurn {
		t.Helper()
		seen, err := i.store.FollowTurn(ctx, turn.ID)
		if err != nil {
			t.Fatal(err)
		}
		return seen
	}
	given.Tell("started", started)
	given.Tell("approval.requested", asks)
	i.eventually("first question", func() bool { return len(i.told(turn.ID)) == 2 })
	original := current()
	i.answer(turn.ID, "1", nil)
	given.Answered(t)
	if single := current(); single.Clock.Waiting != nil || single.Clock.Deadline != nil || single.Checkpoint.Revision() != original.Checkpoint.Revision()+1 {
		t.Fatalf("MaxTurn already bounds the only answer: %+v", single.Clock)
	}

	// The next question pauses MaxTurn before the first answer is confirmed.
	given.Tell("approval.requested", map[string]any{"id": "2", "options": asks["options"]})
	i.eventually("paused with a deadline", func() bool { return current().Clock.Deadline != nil })
	before := current()
	given.Tell("surface.update", map[string]any{"id": "mail", "message": map[string]string{}})
	given.Tell("surface.waiting", map[string]string{"id": "mail", "request": "3"})
	i.eventually("surface request", func() bool { return len(i.told(turn.ID)) == 5 })
	i.answer(turn.ID, "3", json.RawMessage(`{"text":"Send"}`))
	given.Replied(t)
	given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
	given.Tell("message.delta", map[string]string{"text": "after approval"})
	i.eventually("approval processed", func() bool {
		told := i.told(turn.ID)
		return told[len(told)-1] == "message.delta"
	})
	if partial := current(); partial.Checkpoint.RecordedSeq != 7 || partial.Clock.Deadline == nil || !partial.Clock.Deadline.Equal(*before.Clock.Deadline) {
		t.Fatalf("lost the pending surface answer: %+v", partial.Clock)
	}
	given.Tell("surface.answered", map[string]string{"id": "mail", "request": "3", "text": "Send"})
	i.eventually("all answers confirmed", func() bool { return current().Clock.Deadline == nil })
	confirmed := current()
	time.Sleep(time.Until(*before.Clock.Deadline) + i.config.Sweep)
	if waiting := current(); waiting.Clock.Waiting == nil || waiting.Clock.Deadline != nil || waiting.Checkpoint != confirmed.Checkpoint || waiting.Checkpoint.RecordedSeq != 8 {
		t.Fatalf("only human input remains: %+v, revision %d", waiting.Clock, waiting.Checkpoint.Revision())
	}
	given.Tell("approval.resolved", map[string]string{"id": "2", "outcome": "cancelled"})
	given.Tell("finished", finished)
	if ended := i.ended(turn.ID); ended.State != store.TurnCompleted {
		t.Fatal(ended)
	}
}

func TestStreamBackpressureAndShutdown(t *testing.T) {
	t.Run("waiting for SSE", func(t *testing.T) { checkStreamShutdown(t, 1) })
	t.Run("consumer blocked", func(t *testing.T) { checkStreamShutdown(t, 3) })
}

func checkStreamShutdown(t *testing.T, count int) {
	disconnected := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		defer close(disconnected)
		_, _ = io.Copy(io.Discard, req.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		for n := 1; n <= count; n++ {
			if _, err := fmt.Fprintf(w, "id: %d\nevent: message.delta\ndata: {\"text\":\"x\"}\n\n", n); err != nil {
				return
			}
		}
		w.(http.Flusher).Flush()
		<-req.Context().Done()
	}))
	defer server.Close()
	e := sandbox.Execution{Owner: sandbox.Owner{SessionID: uuid.New(), TurnID: uuid.New(), TurnSeq: 1, ControlSeq: 1}, ExecutionID: uuid.New()}
	reading, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := replay(reading, sandbox.RunnerAt(server.URL), e)
	select {
	case event := <-s.events:
		if event.Seq != 1 {
			t.Fatalf("first event: %+v", event)
		}
		if count == 1 {
			s.release(event)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no first event")
	}
	// Leave subsequent events unread, as while a database write is blocked.
	cancel()
	ended := make(chan error, 1)
	go func() { ended <- s.close() }()
	select {
	case err := <-ended:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("reader: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reader did not join")
	}
	select {
	case <-disconnected:
	case <-time.After(5 * time.Second):
		t.Fatal("server still serving a retired follower")
	}
}

type delayedResume struct {
	*sandboxtest.Service
	resumed, cancelled, reply chan struct{}
	egress                    atomic.Int32
}

func (s *delayedResume) Resume(ctx context.Context, name string) (sandbox.Sandbox, error) {
	seen, err := s.Service.Resume(ctx, name)
	if err != nil {
		return sandbox.Sandbox{}, err
	}
	close(s.resumed)
	<-ctx.Done()
	close(s.cancelled)
	<-s.reply
	return seen, nil
}

func (s *delayedResume) SetEgress(ctx context.Context, name string, egress sandbox.Egress) error {
	s.egress.Add(1)
	return s.Service.SetEgress(ctx, name, egress)
}

func TestLeaseLossDuringResume(t *testing.T) {
	i := install(t, func(c *Config) { c.Sweep = time.Minute })
	s := &delayedResume{Service: i.service, resumed: make(chan struct{}), cancelled: make(chan struct{}), reply: make(chan struct{})}
	release := sync.OnceFunc(func() { close(s.reply) })
	defer release()
	first := New(i.config, s, i.store, i.events, metrics.New(nil))
	turn := i.send(first, i.session(store.Agent{}), "resume")
	// Skip the dispatcher's capacity check: the follower must own Resume.
	if at, err := i.store.DispatchTurn(ctx, turn.ID); err != nil || at.IsZero() {
		t.Fatalf("dispatch: %v %v", at, err)
	}
	first.sweep(t.Context())
	select {
	case <-s.resumed:
	case <-time.After(5 * time.Second):
		t.Fatal("resume did not start")
	}
	seen, err := i.store.FollowTurn(ctx, turn.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := i.log.Leave(ctx, turn.ID, seen.Checkpoint.WriterID); err != nil {
		t.Fatal(err)
	}
	first.renew(t.Context())
	select {
	case <-s.cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("resume was not cancelled")
	}
	first.mu.Lock()
	reserved := first.following[turn.ID] != nil
	first.mu.Unlock()
	if !reserved {
		t.Fatal("released before joining the pending resume")
	}
	release()
	i.left(first, turn.ID)
	if s.egress.Load() != 0 || i.service.Activations() != 0 || i.turn(turn.ID).State != store.TurnDispatching {
		t.Fatal("late resume issued a new command")
	}
	next := i.driverWithLog(i.log)
	next.sweep(t.Context())
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("finished", finished)
	if got := i.ended(turn.ID); got.State != store.TurnCompleted || i.service.Activations() != 1 {
		t.Fatalf("takeover: %+v", got)
	}
	i.left(next, turn.ID)
}
