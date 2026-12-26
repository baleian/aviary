package driver

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/metrics"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/sandbox/runnertest"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

// deadline returns until when the turn's runner has to be back, or nil if
// nothing is wrong with it.
func (i *installation) deadline(turn uuid.UUID) *time.Time {
	i.t.Helper()
	seen, err := i.store.FollowTurn(ctx, turn)
	if err != nil {
		i.t.Fatal(err)
	}
	return seen.Clock.Deadline
}

// A runner can be out of reach for a while, for which nobody has to do
// anything, also without a limit on how long a turn runs.
func TestATurnWhoseRunnerIsOutOfReach(t *testing.T) {
	begin := func(t *testing.T, recovery time.Duration) (*installation, *cutOff, store.Turn, *runnertest.Turn, func()) {
		t.Parallel()
		i := install(t, func(c *Config) { c.MaxTurn, c.CancelGrace, c.Recovery = 0, 300*time.Millisecond, recovery })
		session := i.idle()
		way := i.cutOff(session)
		way.stops.Store(1) // It lets stops through.
		driver := New(i.config, way.service, i.store, i.events, metrics.New(nil))
		leave := i.start(driver)
		turn := i.send(driver, session, "hello")
		given := i.service.Turn(t)
		given.Tell("started", started)
		given.Tell("message.delta", map[string]string{"text": "one"})
		i.eventually("its events are recorded", func() bool { return len(i.told(turn.ID)) == 2 })
		if at := i.deadline(turn.ID); at != nil {
			t.Fatal("a runner that answers has until", at)
		}
		way.closed.Store(true)
		given.Cut()
		return i, way, turn, given, leave
	}
	t.Run("comes back", func(t *testing.T) {
		i, way, turn, given, _ := begin(t, time.Minute)
		i.eventually("the time for it runs", func() bool { return i.deadline(turn.ID) != nil })
		if left := time.Until(*i.deadline(turn.ID)); left > time.Minute || left < 50*time.Second {
			t.Errorf("it has %v", left)
		}
		time.Sleep(2 * i.config.CancelGrace)
		given.Tell("message.delta", map[string]string{"text": " two"})
		if seen := i.turn(turn.ID); seen.EndedAt != nil || seen.Failure != nil {
			t.Fatalf("given up early: %+v, %+v", seen, seen.Failure)
		}
		way.closed.Store(false)
		i.eventually("the recovery is over", func() bool { return i.deadline(turn.ID) == nil })
		given.Tell("finished", finished)
		if ended := i.ended(turn.ID); ended.State != store.TurnCompleted {
			t.Fatalf("ended turn = %+v, %+v", ended, ended.Failure)
		}
		if got := i.items(turn.ID); got != `[{"text":"one two","type":"message"}]` {
			t.Fatal(got)
		}
	})
	t.Run("stays away", func(t *testing.T) {
		i, way, turn, given, _ := begin(t, 600*time.Millisecond)
		i.eventually("the turn is given up", func() bool { return i.turn(turn.ID).Quarantined })
		seen, err := i.store.FollowTurn(ctx, turn.ID)
		if err != nil || seen.Failure == nil || seen.Failure.Reason != store.FailureRunner ||
			!strings.HasPrefix(seen.Failure.Message, "the runner was out of reach for 600ms: runner control unavailable") {
			t.Fatalf("failure = %+v, %v", seen.Failure, err)
		}
		// Nothing can tell that its harness stopped, until it is back.
		way.closed.Store(false)
		if ended := i.ended(turn.ID); !failed(ended, store.FailureRunner) || !ended.OutcomeUnknown {
			t.Fatalf("ended turn = %+v, %+v", ended, ended.Failure)
		}
		given.Stopped(t)
	})
	t.Run("with another Supervisor", func(t *testing.T) {
		i, way, turn, _, leave := begin(t, 1500*time.Millisecond)
		i.eventually("the time for it runs", func() bool { return i.deadline(turn.ID) != nil })
		until := *i.deadline(turn.ID)
		time.Sleep(500 * time.Millisecond)
		leave()
		refused := way.refused.Load()
		i.start(New(i.config, way.service, i.store, i.events, metrics.New(nil)))
		i.eventually("the other one tries", func() bool { return way.refused.Load() > refused })
		if at := i.deadline(turn.ID); at == nil || !at.Equal(until) {
			t.Fatalf("it now has until %v, want %v", at, until)
		}
		i.eventually("the turn is given up", func() bool { return i.turn(turn.ID).Quarantined })
		if late := time.Since(until) - i.config.CancelGrace; late > 700*time.Millisecond {
			t.Fatalf("given up %v late", late)
		}
	})
}

// A runner that is back but has lost the turn cannot be waited for.
func TestATurnThatItsRunnerLostEndsAtOnce(t *testing.T) {
	i := install(t, func(c *Config) { c.MaxTurn = 0 })
	driver, _ := i.supervisor()
	turn := i.send(driver, i.session(store.Agent{}), "hello")
	given := i.service.Turn(t)
	given.Tell("started", started)
	i.eventually("it runs", func() bool { return i.turn(turn.ID).StartedAt != nil })
	i.service.Restart(given.Sandbox)
	if ended := i.ended(turn.ID); !failed(ended, store.FailureRunner) || !strings.Contains(ended.Failure.Message, "no longer has the turn") {
		t.Fatalf("ended turn = %+v, %+v", ended, ended.Failure)
	}
}

// Its worker went away, and no other has room for the sandbox: it sleeps with
// the agent's files, so nothing is left to confirm.
func TestATurnThatCannotWakeEnds(t *testing.T) {
	i := install(t, func(c *Config) { c.MaxTurn, c.Recovery = 0, 700*time.Millisecond })
	i.service.KeepProcesses()
	driver, _ := i.supervisor()
	turn := i.send(driver, i.session(store.Agent{}), "hello")
	given := i.service.Turn(t)
	given.Tell("started", started)
	i.eventually("it runs", func() bool { return i.turn(turn.ID).StartedAt != nil })
	other := uuid.New()
	if _, err := i.service.Create(ctx, sandbox.Request{Session: other}); err != nil {
		t.Fatal(err)
	}
	if _, err := i.service.Resume(ctx, sandbox.Name(other)); err != nil {
		t.Fatal(err)
	}
	i.service.Room(1)
	i.service.Drain(given.Sandbox)
	i.eventually("its sandbox sleeps", func() bool { return i.service.State(given.Sandbox) == sandbox.Asleep })
	slept := time.Now()
	ended := i.ended(turn.ID)
	if !failed(ended, store.FailureRunner) || !strings.HasPrefix(ended.Failure.Message, "the runner was out of reach for 700ms: ") ||
		!strings.Contains(ended.Failure.Message, sandbox.ErrNoWorker.Error()) || !ended.OutcomeUnknown {
		t.Fatalf("ended turn = %+v, %+v", ended, ended.Failure)
	}
	if took := time.Since(slept); took < i.config.Recovery/2 || i.service.State(given.Sandbox) != sandbox.Asleep {
		t.Fatalf("ended after %v, sandbox %s", took, i.service.State(given.Sandbox))
	}
}

// A connection can stay open and bring nothing, as when the network drops
// what is large.
func TestAReplayThatStallsIsTriedAgain(t *testing.T) {
	i := install(t, func(c *Config) { c.MaxTurn, c.CancelGrace = 0, 300*time.Millisecond })
	target := i.service.Runners.Runner("actor")
	var silent atomic.Bool
	var kept atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		req.Body = io.NopCloser(bytes.NewReader(body))
		var cmd struct{ Events json.RawMessage }
		if json.Unmarshal(body, &cmd) != nil {
			t.Error("invalid command")
			return
		}
		if cmd.Events == nil || !silent.Load() {
			target.ServeHTTP(w, req)
			return
		}
		kept.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		for req.Context().Err() == nil {
			fmt.Fprint(w, ": keepalive\n\n")
			w.(http.Flusher).Flush()
			time.Sleep(20 * time.Millisecond)
		}
	}))
	t.Cleanup(server.Close)
	driver := New(i.config, startService{i.service, sandbox.RunnerAt(server.URL)}, i.store, i.events, metrics.New(nil))
	i.start(driver)
	turn := i.send(driver, i.session(store.Agent{}), "hello")
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("message.delta", map[string]string{"text": "one"})
	i.eventually("its events are recorded", func() bool { return len(i.told(turn.ID)) == 2 })
	silent.Store(true)
	given.Cut()
	given.Tell("message.delta", map[string]string{"text": " two"})
	i.eventually("it was tried again", func() bool { return kept.Load() >= 2 })
	if seen := i.turn(turn.ID); seen.EndedAt != nil || seen.Failure != nil || i.deadline(turn.ID) == nil {
		t.Fatalf("turn = %+v, %+v, deadline %v", seen, seen.Failure, i.deadline(turn.ID))
	}
	silent.Store(false)
	given.Tell("finished", finished)
	if ended := i.ended(turn.ID); ended.State != store.TurnCompleted {
		t.Fatalf("ended turn = %+v, %+v", ended, ended.Failure)
	}
	if got := i.items(turn.ID); got != `[{"text":"one two","type":"message"}]` {
		t.Fatal(got)
	}
}

func TestBackgroundWorkWhoseRunnerIsOutOfReach(t *testing.T) {
	// refusal answers whoever wants to follow the work, unless it is nil.
	type refusal func(http.ResponseWriter)
	away := refusal(func(w http.ResponseWriter) { w.WriteHeader(http.StatusServiceUnavailable) })
	begin := func(t *testing.T, recovery time.Duration) (*background, *Driver, *atomic.Pointer[refusal], func()) {
		t.Parallel()
		b := install(t, func(c *Config) { c.CancelGrace, c.Recovery = 300*time.Millisecond, recovery }).background()
		var answer atomic.Pointer[refusal]
		follow := b.service.SessionControl
		b.service.SessionControl = func(w http.ResponseWriter, req *http.Request, op string, raw json.RawMessage) {
			if refuse := answer.Load(); refuse != nil && op == "session_events" {
				(*refuse)(w)
				return
			}
			follow(w, req, op, raw)
		}
		d, stop := b.supervisor()
		b.prompt(d, func() { b.emit(1, "terminal.update", `{"terminalId":"job"}`) })
		b.eventually("the work is followed", func() bool { r := b.receiver(); return r.Busy && r.RecoverBy == nil })
		return b, d, &answer, stop
	}
	unknown := func(b *background) {
		b.t.Helper()
		b.settled()
		if work, err := b.store.EndedWork(ctx, b.session.ID, uuid.Nil, 10); err != nil || len(work) != 1 || work[0].State != "unknown" {
			b.t.Fatalf("work = %+v, %v", work, err)
		}
	}
	t.Run("comes back", func(t *testing.T) {
		b, _, answer, stop := begin(t, time.Minute)
		answer.Store(&away)
		b.events <- ""
		b.eventually("the time for it runs", func() bool { return b.receiver().RecoverBy != nil })
		until := *b.receiver().RecoverBy
		time.Sleep(2 * b.config.CancelGrace)
		stop()
		d, _ := b.supervisor()
		control := b.receiver().Control
		b.eventually("another Supervisor follows it", func() bool { return b.receiver().Control > control })
		if r := b.receiver(); !r.Busy || r.RecoverBy == nil || !r.RecoverBy.Equal(until) {
			t.Fatalf("receiver = %+v, want until %v", r, until)
		}
		answer.Store(nil)
		b.eventually("the recovery is over", func() bool { return b.receiver().RecoverBy == nil })
		b.emit(1, "terminal.update", `{"terminalId":"job","exitStatus":{}}`)
		b.eventually("its end is saved", func() bool { return !b.receiver().Busy })
		b.prompt(d, func() {})
	})
	t.Run("finds no worker for a while", func(t *testing.T) {
		b, _, _, _ := begin(t, time.Minute)
		other := uuid.New()
		if _, err := b.service.Create(ctx, sandbox.Request{Session: other}); err != nil {
			t.Fatal(err)
		}
		if _, err := b.service.Resume(ctx, sandbox.Name(other)); err != nil {
			t.Fatal(err)
		}
		b.service.Room(1)
		b.service.Drain(b.sandbox(b.session))
		b.eventually("its worker goes away", func() bool { return b.sessionOf(b.session.ID).SandboxState == store.SandboxAsleep })
		b.events <- ""
		b.eventually("the time for it runs", func() bool { return b.receiver().RecoverBy != nil })
		time.Sleep(2 * b.config.CancelGrace)
		b.service.Room(2)
		b.eventually("the work goes on", func() bool { r := b.receiver(); return r.Busy && r.RecoverBy == nil })
		b.emit(1, "terminal.update", `{"terminalId":"job","exitStatus":{}}`)
		b.eventually("its end is saved", func() bool { return !b.receiver().Busy })
	})
	t.Run("stays away", func(t *testing.T) {
		b, _, answer, _ := begin(t, 700*time.Millisecond)
		answer.Store(&away)
		b.events <- ""
		cut := time.Now()
		unknown(b)
		if took := time.Since(cut); took < 2*b.config.CancelGrace {
			t.Fatalf("given up after %v", took)
		}
	})
	for reason, status := range map[string]int{
		"execution_missing": http.StatusNotFound, "execution_mismatch": http.StatusConflict,
		"replay_gap": http.StatusConflict, "replay_ahead": http.StatusConflict,
	} {
		t.Run(reason, func(t *testing.T) {
			b, _, answer, _ := begin(t, time.Minute)
			lost := refusal(func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				fmt.Fprintf(w, `{"reason":%q}`, reason)
			})
			answer.Store(&lost)
			b.events <- ""
			unknown(b)
		})
	}
	t.Run("without its sandbox", func(t *testing.T) {
		b, _, answer, _ := begin(t, time.Minute)
		answer.Store(&away)
		b.service.Lose(b.sandbox(b.session))
		b.events <- ""
		unknown(b)
	})
	t.Run("with another history", func(t *testing.T) {
		b, _, _, _ := begin(t, time.Minute)
		// The runner tells it again to whoever connects.
		told := fmt.Sprintf("id: %d\nevent: message.delta\ndata: {\"harness_id\":%q,\"session_id\":\"s\",\"work\":{\"start\":9},\"data\":{\"text\":\"x\"}}\n\n", b.pos.Through+1, b.pos.Harness)
		over := make(chan struct{})
		defer close(over)
		go func() {
			for {
				select {
				case b.events <- told:
				case <-over:
					return
				}
			}
		}()
		unknown(b)
	})
}

// Answers can come one after the other, faster than the driver acts on them.
func TestAnswersDuringTheEndOfARecovery(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("approval.requested", asks)
	given.Tell("approval.requested", map[string]any{"id": "2", "options": asks["options"]})
	for range 3 {
		readRecording(t, c, r)
	}
	acceptOption(t, i, r, "1")
	c.disconnect()
	readAnswers(t, d, r, c)
	if err := d.startRecovery(ctx, r, time.Now()); err != nil || r.turn.Clock.Deadline == nil {
		t.Fatal("no recovery", err)
	}
	c = openRecording(t, d, r, runner, time.Minute)
	for range 3 {
		readRecording(t, c, r)
	}
	// The second answer commits between the read and the end of the recovery.
	storetest.Exec(t, i.database, `create function answer_first() returns trigger language plpgsql as $$
		begin
			if old.control_deadline is not null and new.control_deadline is null and old.record_digest is not null
				and exists (select from turn_requests where turn_id = new.id and request_id = '2' and answered_at is null) then
				return null;
			end if;
			return new;
		end $$`)
	storetest.Exec(t, i.database, "create trigger answer_first before update on turns for each row execute function answer_first()")
	c.input = false
	if err := d.handleInput(ctx, r, c); err != nil || !c.input || given.AnswerCount() != 0 {
		t.Fatal("did not read again", err, c.input, given.AnswerCount())
	}
	acceptOption(t, i, r, "2")
	readAnswers(t, d, r, c)
	if given.AnswerCount() != 2 || i.deadline(r.turn.ID) != nil {
		t.Fatal("lost an answer or the end of the recovery", given.AnswerCount(), i.deadline(r.turn.ID))
	}
}
