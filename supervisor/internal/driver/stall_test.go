package driver

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/sandbox/runnertest"
	"aviary/supervisor/internal/store"
)

const stall = 500 * time.Millisecond

func stalls(config *Config) {
	config.MaxTurn, config.MaxStall, config.CancelGrace = 0, stall, time.Second
}

func (i *installation) checkStalled(turn store.Turn) {
	i.t.Helper()
	ended := i.ended(turn.ID)
	if !failed(ended, store.FailureStalled) || ended.Failure.Message != "the turn made no progress for 500ms" || ended.OutcomeUnknown || ended.RecordIncomplete {
		i.t.Errorf("ended turn = %+v, failure = %+v", ended, ended.Failure)
	}
}

// A turn without progress is told to stop as a person would tell it. Its
// sandbox lives on with the agent's files, and its record is whole.
func TestATurnWithoutProgressIsStopped(t *testing.T) {
	begin := func(t *testing.T) (*installation, store.Turn, *runnertest.Turn, func()) {
		t.Parallel()
		i := install(t, stalls)
		driver, leave := i.supervisor()
		turn := i.send(driver, i.session(store.Agent{}), "hello")
		given := i.service.Turn(t)
		given.Tell("started", started)
		given.Tell("message.delta", map[string]string{"text": "on it"})
		return i, turn, given, leave
	}
	t.Run("the harness stops", func(t *testing.T) {
		i, turn, given, _ := begin(t)
		given.Stopped(t)
		given.Tell("message.delta", map[string]string{"text": ", or not"})
		given.Tell("finished", map[string]string{"stop_reason": "cancelled"})
		i.checkStalled(turn)
		if got := i.items(turn.ID); got != `[{"text":"on it, or not","type":"message"}]` {
			t.Errorf("items = %s", got)
		}
		if told := i.toldAll(turn.ID); told[len(told)-1] != events.TurnFailed {
			t.Errorf("events = %v", told)
		}
		if i.service.State(given.Sandbox) != sandbox.Running {
			t.Errorf("sandbox state = %s", i.service.State(given.Sandbox))
		}
	})
	t.Run("the harness does not stop", func(t *testing.T) {
		i, turn, _, _ := begin(t)
		i.checkStalled(turn)
	})
	t.Run("the harness is done first", func(t *testing.T) {
		i, turn, given, _ := begin(t)
		given.Stopped(t)
		given.Tell("finished", finished)
		if ended := i.ended(turn.ID); ended.State != store.TurnCompleted || ended.Failure != nil {
			t.Errorf("ended turn = %+v, failure = %+v", ended, ended.Failure)
		}
	})
	t.Run("only the sandbox is told of", func(t *testing.T) {
		i, turn, given, _ := begin(t)
		over := time.After(4 * stall)
		for i.turn(turn.ID).CancelRequestedAt == nil {
			select {
			case <-over:
				t.Fatal("reports of the sandbox kept the turn running")
			case <-time.After(stall / 10):
				given.Tell("resources.update", map[string]any{"cpu": map[string]any{"used": 1, "limit": 2}})
				given.Tell("context.update", map[string]int{"used": 30, "size": 200})
			}
		}
		i.checkStalled(turn)
	})
	t.Run("another Supervisor goes on counting", func(t *testing.T) {
		i, turn, given, leave := begin(t)
		quiet := time.Now()
		time.Sleep(3 * stall / 4)
		leave()
		i.supervisor()
		given.Stopped(t)
		if took := time.Since(quiet); took < stall || took > 3*stall/2 {
			t.Errorf("stopped after %v, want about %v", took, stall)
		}
		i.checkStalled(turn)
	})
}

// What a command prints is progress long before the runner tells of it.
func TestATurnWithProgressThatNobodyIsToldOfGoesOn(t *testing.T) {
	t.Parallel()
	i := install(t, stalls)
	driver, leave := i.supervisor()
	turn := i.send(driver, i.session(store.Agent{}), "build it")
	given := i.service.Turn(t)
	given.Tell("started", started)
	for n := range 30 {
		time.Sleep(stall / 10)
		given.Progress()
		if n == 15 {
			leave()
			i.supervisor()
		}
	}
	if seen := i.turn(turn.ID); seen.CancelRequestedAt != nil || seen.EndedAt != nil {
		t.Fatalf("stopped a turn whose command printed: %+v, %+v", seen, seen.Failure)
	}
	if told := i.told(turn.ID); !slices.Equal(told, []string{events.TurnStarted}) {
		t.Fatalf("events = %v", told)
	}
	given.Stopped(t)
	i.checkStalled(turn)
}

func TestTheTimeThatAPersonTakesIsNotWithoutProgress(t *testing.T) {
	for _, sleeps := range []bool{false, true} {
		t.Run(map[bool]string{false: "awake", true: "asleep"}[sleeps], func(t *testing.T) {
			t.Parallel()
			i := install(t, stalls, func(c *Config) {
				if sleeps {
					c.Idle = 50 * time.Millisecond
				}
			})
			i.service.KeepProcesses()
			driver, _ := i.supervisor()
			turn := i.send(driver, i.session(store.Agent{}), "hello")
			given := i.service.Turn(t)
			given.Tell("started", started)
			given.Tell("approval.requested", asks)
			if sleeps {
				i.eventually("the sandbox sleeps", func() bool { return i.service.State(given.Sandbox) == sandbox.Asleep })
			}
			time.Sleep(3 * stall)
			if seen := i.turn(turn.ID); seen.CancelRequestedAt != nil || seen.EndedAt != nil {
				t.Fatalf("stopped a turn that a person can answer: %+v, %+v", seen, seen.Failure)
			}
			i.answer(turn.ID, "1", nil)
			given.Answered(t)
			answered := time.Now()
			given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
			given.Stopped(t)
			if took := time.Since(answered); took < stall {
				t.Errorf("stopped %v after the answer, want %v", took, stall)
			}
			i.checkStalled(turn)
		})
	}
}

// Zero limits neither how long a turn takes to start, nor how long it runs,
// nor how long it goes without progress.
func TestATurnWithoutLimits(t *testing.T) {
	unlimited := func(c *Config) { c.MaxStartup, c.MaxTurn, c.MaxStall, c.CancelGrace = 0, 0, 0, time.Second }
	t.Run("runs", func(t *testing.T) {
		t.Parallel()
		i := install(t, unlimited)
		driver, leave := i.supervisor()
		turn := i.send(driver, i.session(store.Agent{}), "hello")
		given := i.service.Turn(t)
		time.Sleep(200 * time.Millisecond)
		given.Tell("started", started)
		time.Sleep(200 * time.Millisecond)
		leave()
		i.supervisor()
		time.Sleep(200 * time.Millisecond)
		if seen := i.turn(turn.ID); seen.State != store.TurnRunning || seen.CancelRequestedAt != nil {
			t.Fatalf("turn = %+v, %+v", seen, seen.Failure)
		}
		given.Tell("message.delta", map[string]string{"text": "done"})
		given.Tell("finished", finished)
		if ended := i.ended(turn.ID); ended.State != store.TurnCompleted {
			t.Fatalf("ended turn = %+v, %+v", ended, ended.Failure)
		}
	})
	t.Run("is cancelled", func(t *testing.T) {
		t.Parallel()
		i := install(t, unlimited)
		driver, _ := i.supervisor()
		turn := i.send(driver, i.session(store.Agent{}), "hello")
		given := i.service.Turn(t)
		given.Tell("started", started)
		i.eventually("it runs", func() bool { return i.turn(turn.ID).StartedAt != nil })
		i.cancel(turn.ID, true)
		given.Stopped(t)
		if ended := i.ended(turn.ID); ended.State != store.TurnCancelled {
			t.Fatalf("ended turn = %+v, %+v", ended, ended.Failure)
		}
	})
	t.Run("cannot start yet", func(t *testing.T) {
		t.Parallel()
		i := install(t, unlimited)
		i.service.Slow(true)
		driver, _ := i.supervisor()
		turn := i.send(driver, i.session(store.Agent{}), "hello")
		i.eventually("it leaves the queue", func() bool { return i.turn(turn.ID).State == store.TurnDispatching })
		time.Sleep(300 * time.Millisecond)
		i.service.Slow(false)
		given := i.service.Turn(t)
		given.Tell("started", started)
		given.Tell("finished", finished)
		if ended := i.ended(turn.ID); ended.State != store.TurnCompleted {
			t.Fatalf("ended turn = %+v, %+v", ended, ended.Failure)
		}
	})
}

// call has the turn, which runs, send a message to another session, or to a
// new one, and wait for the answer.
func (i *installation) call(driver *Driver, caller store.Turn, target *store.Session) store.Turn {
	i.t.Helper()
	i.eventually("the caller runs", func() bool { return i.turn(caller.ID).StartedAt != nil })
	called, err := driver.Accept(ctx, store.Submission{
		AgentID: target.AgentID, SessionID: target.ID, Message: sent("for the caller"), Sender: target.Owner,
		Delegation: caller.Delegate(), Waiter: caller.SessionID,
	})
	if err != nil {
		i.t.Fatal(err)
	}
	target.ID = called.SessionID
	return called
}

func (i *installation) given(turn store.Turn) *runnertest.Turn {
	i.t.Helper()
	given := i.service.TurnWith(i.t, turn.ID.String())
	given.Tell("started", started)
	return given
}

func TestATurnThatWaitsForAnotherGoesOn(t *testing.T) {
	t.Run("while that one works", func(t *testing.T) {
		t.Parallel()
		i := install(t, stalls)
		driver, leave := i.supervisor()
		caller := i.send(driver, i.session(store.Agent{}), "ask the other agent")
		waits := i.given(caller)
		called := i.call(driver, caller, i.session(store.Agent{}))
		works := i.given(called)
		for n := range 30 {
			time.Sleep(stall / 10)
			works.Tell("message.delta", map[string]string{"text": "."})
			if n == 15 {
				leave()
				driver, _ = i.supervisor()
			}
		}
		works.Tell("finished", finished)
		if ended := i.ended(called.ID); ended.State != store.TurnCompleted {
			t.Fatalf("called turn = %+v, %+v", ended, ended.Failure)
		}
		// The answer is new to it: it has as long again.
		time.Sleep(stall / 2)
		if seen := i.turn(caller.ID); seen.CancelRequestedAt != nil || seen.EndedAt != nil {
			t.Fatalf("stopped a turn that just got its answer: %+v, %+v", seen, seen.Failure)
		}
		waits.Stopped(t)
		i.checkStalled(caller)
	})
	t.Run("and gets the failure of one that stalls", func(t *testing.T) {
		t.Parallel()
		i := install(t, stalls)
		driver, _ := i.supervisor()
		caller := i.send(driver, i.session(store.Agent{}), "ask the other agent")
		waits := i.given(caller)
		called := i.call(driver, caller, i.session(store.Agent{}))
		i.given(called)
		i.checkStalled(called)
		time.Sleep(stall / 2)
		if seen := i.turn(caller.ID); seen.CancelRequestedAt != nil || seen.EndedAt != nil {
			t.Fatalf("stopped with the turn that it waited for: %+v, %+v", seen, seen.Failure)
		}
		waits.Tell("message.delta", map[string]string{"text": "I will do it myself"})
		waits.Tell("finished", finished)
		if ended := i.ended(caller.ID); ended.State != store.TurnCompleted {
			t.Fatalf("caller = %+v, %+v", ended, ended.Failure)
		}
	})
}

// Turns that wait for each other never end by themselves.
func TestTurnsThatWaitForEachOtherEnd(t *testing.T) {
	// A calls B, which calls the session of A and waits behind A.
	t.Run("a call back", func(t *testing.T) {
		t.Parallel()
		i := install(t, stalls)
		driver, _ := i.supervisor()
		first, second := i.session(store.Agent{}), i.session(store.Agent{})
		a := i.send(driver, first, "ask the other agent")
		waits := i.given(a)
		b := i.call(driver, a, second)
		i.given(b)
		back := i.call(driver, b, first)
		i.checkStalled(b)
		if seen := i.turn(a.ID); seen.CancelRequestedAt != nil || i.turn(back.ID).State != store.TurnQueued {
			t.Fatalf("the caller = %+v, the call back = %+v", seen, i.turn(back.ID))
		}
		waits.Tell("message.delta", map[string]string{"text": "I will do it myself"})
		waits.Tell("finished", finished)
		if ended := i.ended(a.ID); ended.State != store.TurnCompleted {
			t.Fatalf("caller = %+v, %+v", ended, ended.Failure)
		}
		i.given(back).Tell("finished", finished)
		if ended := i.ended(back.ID); ended.State != store.TurnCompleted {
			t.Fatalf("call back = %+v, %+v", ended, ended.Failure)
		}
	})
	// A and B each call the session in which the other runs.
	t.Run("two calls", func(t *testing.T) {
		t.Parallel()
		i := install(t, stalls)
		driver, _ := i.supervisor()
		first, second := i.session(store.Agent{}), i.session(store.Agent{})
		a, b := i.send(driver, first, "one"), i.send(driver, second, "two")
		i.given(a)
		i.given(b)
		behindB, behindA := i.call(driver, a, second), i.call(driver, b, first)
		i.checkStalled(a)
		i.checkStalled(b)
		for _, called := range []store.Turn{behindA, behindB} {
			i.given(called).Tell("finished", finished)
			if ended := i.ended(called.ID); ended.State != store.TurnCompleted {
				t.Fatalf("called turn = %+v, %+v", ended, ended.Failure)
			}
		}
	})
	t.Run("a turn whose stop is unconfirmed", func(t *testing.T) {
		t.Parallel()
		i := install(t, stalls, func(c *Config) { c.CancelGrace = 300 * time.Millisecond })
		target := i.idle()
		way := i.cutOff(target)
		driver := i.driverWithLog(i.log)
		driver.sandboxes = way.service
		i.start(driver)
		caller := i.send(driver, i.session(store.Agent{}), "ask the other agent")
		i.given(caller)
		called := i.call(driver, caller, target)
		i.given(called)
		i.eventually("the called turn is quarantined", func() bool { return i.turn(called.ID).Quarantined })
		i.checkStalled(caller)
	})
}

// A busy turn is asked about no more often than it could stall.
func TestProgressIsCheckedOnceItCanHaveStalled(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	d.config.MaxTurn, d.config.MaxStall = 0, time.Hour
	c := openRecording(t, d, r, runner, time.Minute)
	given := i.service.Turn(t)
	given.Tell("started", started)
	readRecording(t, c, r)
	readAnswers(t, d, r, c)
	check := func(from time.Time, stalled time.Duration) {
		t.Helper()
		step, wake := c.plan(r, d.config, time.Now())
		if in := wake.Sub(from) - (d.config.MaxStall - stalled); step != waitForInput || in.Abs() > 5*time.Second {
			t.Fatalf("step %v, looks again %v after, want %v", step, wake.Sub(from), d.config.MaxStall-stalled)
		}
	}
	check(time.Now(), 0)
	if step, _ := c.plan(r, d.config, time.Now().Add(d.config.MaxStall+time.Second)); step != checkProgress {
		t.Fatal(step)
	}
	if err := d.checkProgress(ctx, r, c); err != nil {
		t.Fatal(err)
	}
	check(time.Now(), 0)
	c.disconnect()
	if !c.stallsAt.IsZero() {
		t.Fatal("judges a turn whose runner is out of reach")
	}
	// It goes on from what the runner counted, whoever asks.
	d.config.MaxStall = 200 * time.Millisecond
	time.Sleep(d.config.MaxStall)
	c = openRecording(t, d, r, runner, time.Minute)
	soon := func() time.Time { return time.Now().Add(d.again() + time.Second) }
	if step, _ := c.plan(r, d.config, soon()); step != waitForInput || c.stallsAt.After(soon()) {
		t.Fatal("judged before it had read what the runner told", step)
	}
	readRecording(t, c, r)
	readAnswers(t, d, r, c)
	if step, _ := c.plan(r, d.config, soon()); step != checkProgress {
		t.Fatal(step)
	}
	if err := d.checkProgress(ctx, r, c); err != nil || !r.cancelled() || r.turn.Clock.Limit == nil || !strings.Contains(r.turn.Clock.Limit.Message, "200ms") {
		t.Fatalf("clock = %+v, %v", r.turn.Clock, err)
	}
	if step, _ := c.plan(r, d.config, time.Now()); step != cancelExecution {
		t.Fatal(step)
	}
	if seen := i.turn(r.turn.ID); seen.CancelRequestedAt == nil || seen.CancelledBy != (store.Person{}) || seen.ID == uuid.Nil {
		t.Fatalf("turn = %+v", seen)
	}
}
