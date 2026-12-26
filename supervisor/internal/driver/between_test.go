package driver

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/sandbox/runnertest"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

// A call that wakes a sandbox up or puts it to sleep is cut short when its
// Supervisor goes, or whoever asked for it. The sandbox then stays as it is, on
// its worker, until something makes such a call again.

// used returns a session whose first turn has ended, and its sandbox's name.
func (i *installation) used(d *Driver) (*store.Session, string) {
	i.t.Helper()
	session := i.session(store.Agent{})
	turn := i.send(d, session, "one")
	given := i.service.Turn(i.t)
	given.Tell("started", started)
	given.Tell("finished", finished)
	i.ended(turn.ID)
	return session, given.Sandbox
}

// goesOn checks that the turn runs in the sandbox that its session has, and
// returns it as the runner got it.
func (i *installation) goesOn(turn store.Turn, name string) *runnertest.Turn {
	i.t.Helper()
	given := i.service.Turn(i.t)
	if given.ID != turn.ID.String() || given.Sandbox != name {
		i.t.Fatalf("turn %s runs in %s, want %s in %s", given.ID, given.Sandbox, turn.ID, name)
	}
	given.Tell("started", started)
	given.Tell("finished", finished)
	if ended := i.ended(turn.ID); ended.State != store.TurnCompleted {
		i.t.Fatalf("ended turn = %+v, %+v", ended, ended.Failure)
	}
	return given
}

func (i *installation) becomes(name string, state sandbox.State) {
	i.t.Helper()
	i.eventually("the sandbox is "+string(state), func() bool { return i.service.State(name) == state })
}

// leftWaking has a person ask for the workspace of the session, whose sandbox
// sleeps, and go away before it is awake.
func (i *installation) leftWaking(d *Driver, session *store.Session, name string) {
	i.t.Helper()
	if _, err := i.service.Suspend(ctx, name, false); err != nil {
		i.t.Fatal(err)
	}
	i.service.Slow(true)
	asks, leave := context.WithCancel(ctx)
	left := make(chan error, 1)
	go func() {
		_, err := d.Workspace(asks, session.ID, store.Person{})
		left <- err
	}()
	i.becomes(name, sandbox.Waking)
	leave()
	if err := <-left; !errors.Is(err, context.Canceled) {
		i.t.Fatal("the request ended with", err)
	}
	i.service.Slow(false)
}

func TestATurnGoesOnAfterItsSandboxWasLeftInBetween(t *testing.T) {
	t.Run("waking for it", func(t *testing.T) {
		t.Parallel()
		i := install(t)
		driver, leave := i.supervisor()
		session, name := i.used(driver)
		if _, err := i.service.Suspend(ctx, name, false); err != nil {
			t.Fatal(err)
		}
		agent, err := i.store.Agent(ctx, session.AgentID)
		if err != nil {
			t.Fatal(err)
		}
		agent.Instructions = "Answer in one word."
		if _, err := i.store.ReplaceAgent(ctx, agent); err != nil {
			t.Fatal(err)
		}
		i.service.Slow(true)
		turn := i.send(driver, session, "two")
		i.eventually("it leaves the queue", func() bool { return i.turn(turn.ID).State == store.TurnDispatching })
		i.becomes(name, sandbox.Waking)
		leave()
		i.service.Slow(false)
		if state := i.service.State(name); state != sandbox.Waking {
			t.Fatal("the sandbox is", state)
		}
		i.supervisor()
		if given := i.goesOn(turn, name); !given.Fresh {
			t.Error("the harness goes on without its new instructions")
		}
	})
	t.Run("waking for a person who left", func(t *testing.T) {
		t.Parallel()
		i := install(t)
		driver, leave := i.supervisor()
		session, name := i.used(driver)
		i.leftWaking(driver, session, name)
		leave()
		// If it is recorded that the sandbox has a worker, the turn is
		// dispatched without waking it.
		if seen := i.sessionOf(session.ID); seen.SandboxState != store.SandboxAwake {
			if err := i.store.SetSandboxState(ctx, session.ID, seen.SandboxUID, seen.SandboxVersion+1, store.SandboxAwake); err != nil {
				t.Fatal(err)
			}
		}
		driver, _ = i.supervisor()
		i.goesOn(i.send(driver, session, "two"), name)
	})
	t.Run("falling asleep", func(t *testing.T) {
		t.Parallel()
		i := install(t, func(c *Config) { c.Idle = 50 * time.Millisecond })
		driver, leave := i.supervisor()
		session, name := i.used(driver)
		i.service.Slow(true)
		i.becomes(name, sandbox.FallingAsleep)
		leave()
		i.service.Slow(false)
		i.config.Idle = 0 // Only the turn needs it.
		driver, _ = i.supervisor()
		i.goesOn(i.send(driver, session, "two"), name)
	})
}

// The place of a sandbox that nobody asks for again is free after a while, or
// as soon as another session needs it, whatever was recorded of it last.
func TestASandboxLeftInBetweenGivesItsPlaceBack(t *testing.T) {
	record := func(i *installation, session *store.Session, name, state string, since int64) {
		i.t.Helper()
		seen, err := i.service.Sandbox(ctx, name)
		if err != nil {
			i.t.Fatal(err)
		}
		storetest.Exec(i.t, i.database, "update sessions set sandbox_state = $2, sandbox_version = $3 where id = $1", session.ID, state, seen.Version-since)
	}
	asleep := func(i *installation, session *store.Session, name string) {
		i.t.Helper()
		i.becomes(name, sandbox.Asleep)
		i.eventually("that is recorded", func() bool { return i.sessionOf(session.ID).SandboxState == store.SandboxAsleep })
	}
	t.Run("waking", func(t *testing.T) {
		t.Parallel()
		i := install(t)
		driver, leave := i.supervisor()
		session, name := i.used(driver)
		i.leftWaking(driver, session, name)
		leave()
		record(i, session, name, store.SandboxAwake, 0)
		i.config.Idle = 50 * time.Millisecond
		i.supervisor()
		asleep(i, session, name)
	})
	t.Run("falling asleep", func(t *testing.T) {
		t.Parallel()
		i := install(t, func(c *Config) { c.Idle = 50 * time.Millisecond })
		driver, leave := i.supervisor()
		session, name := i.used(driver)
		i.service.Slow(true)
		i.becomes(name, sandbox.FallingAsleep)
		leave()
		i.service.Slow(false)
		record(i, session, name, store.SandboxAsleep, 1)
		i.supervisor()
		asleep(i, session, name)
	})
	t.Run("needed by another", func(t *testing.T) {
		t.Parallel()
		i := install(t)
		driver, _ := i.supervisor()
		session, name := i.used(driver)
		i.leftWaking(driver, session, name)
		i.service.Room(1)
		other := i.session(store.Agent{})
		i.goesOn(i.send(driver, other, "one"), sandbox.Name(other.ID))
		asleep(i, session, name)
	})
}

// neverAwake never gets the named sandbox awake, as if its node hung.
type neverAwake struct {
	Sandboxes
	name    string
	reached chan struct{}
}

func (s neverAwake) Resume(ctx context.Context, name string) (sandbox.Sandbox, error) {
	if name != s.name {
		return s.Sandboxes.Resume(ctx, name)
	}
	select {
	case s.reached <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return sandbox.Sandbox{}, ctx.Err()
}

// Nothing waits for a wake-up that nobody needs, however long it takes: not
// the sandboxes of a worker that goes away, and not the session's messages.
func TestFinishingAWakeUpHoldsNothingUp(t *testing.T) {
	t.Parallel()
	i := install(t)
	driver, leave := i.supervisor()
	left, name := i.used(driver)
	_, other := i.used(driver)
	i.leftWaking(driver, left, name)
	leave()
	i.config.Idle = 50 * time.Millisecond
	driver = i.driverWithLog(i.log)
	s := neverAwake{driver.sandboxes, name, make(chan struct{}, 1)}
	driver.sandboxes = s
	// In use, so that only an evacuation puts it to sleep.
	id, _ := sandbox.SessionOf(other)
	workspace, err := driver.Workspace(ctx, id, store.Person{})
	if err != nil {
		t.Fatal(err)
	}
	defer workspace.Close()
	i.start(driver)
	select {
	case <-s.reached:
	case <-time.After(5 * time.Second):
		t.Fatal("nobody finishes the wake-up")
	}
	i.service.Drain(other)
	turn := i.send(driver, left, "I am back")
	i.becomes(other, sandbox.Asleep)
	i.eventually("the message leaves the queue", func() bool { return i.turn(turn.ID).State != store.TurnQueued })
}

// Sandboxes are listed a while before anything is done about one of them.
func TestOnlyAWakeUpThatStillGoesOnIsFinished(t *testing.T) {
	i, driver, session := runningSandbox(t)
	name := session.Sandbox
	i.leftWaking(driver, &session, name)
	listed, err := i.service.Sandbox(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-driver.wake:
	default:
	}
	driver.finishWaking(ctx, session, listed)
	if state := i.service.State(name); state != sandbox.Running || len(driver.wake) != 1 {
		t.Errorf("the sandbox is %s, and the queue was told %d times that it can have a place", state, len(driver.wake))
	}
	if _, err := i.service.Suspend(ctx, name, false); err != nil {
		t.Fatal(err)
	}
	driver.finishWaking(ctx, session, listed)
	if state := i.service.State(name); state != sandbox.Asleep {
		t.Error("the sandbox that sleeps again is", state)
	}
}

// What a sandbox did since it last slept is only on its worker until then, so
// the next Supervisor finishes what the last one had begun for a worker that
// goes away.
func TestAnEvacuationGoesOnAfterItWasCutShort(t *testing.T) {
	t.Parallel()
	i := install(t)
	driver, leave := i.supervisor()
	session, name := i.used(driver)
	i.service.Slow(true)
	i.service.Drain(name)
	i.becomes(name, sandbox.FallingAsleep)
	leave()
	i.service.Slow(false)
	driver, _ = i.supervisor()
	i.becomes(name, sandbox.Asleep)
	if n := i.service.Durable(name); n != 1 {
		t.Errorf("put to sleep durably %d times, want once", n)
	}
	i.goesOn(i.send(driver, session, "two"), name)
}

// Substrate has a sandbox crash whose worker began to go away before it was
// awake. Nothing has run in it since its snapshot, to which it goes back.
func TestASandboxLeftWakingOnAWorkerThatGoesAwayGoesBackToItsSnapshot(t *testing.T) {
	t.Parallel()
	i := install(t)
	driver, leave := i.supervisor()
	session, name := i.used(driver)
	i.leftWaking(driver, session, name)
	leave()
	i.service.Drain(name)
	driver, _ = i.supervisor()
	i.becomes(name, sandbox.Asleep)
	i.goesOn(i.send(driver, session, "two"), name)
}

func TestBackgroundWorkGoesOnAfterItsSandboxWasLeftInBetween(t *testing.T) {
	t.Parallel()
	b := install(t).background()
	d, leave := b.supervisor()
	b.prompt(d, func() { b.emit(1, "terminal.update", `{"terminalId":"job"}`) })
	leave()
	name := b.sandbox(b.session)
	b.service.Drain(name)
	d.evacuate(ctx)
	b.service.Slow(true)
	_, leave = b.supervisor()
	b.becomes(name, sandbox.Waking)
	leave()
	b.service.Slow(false)
	b.supervisor()
	b.becomes(name, sandbox.Running)
	b.eventually("the work is followed", func() bool { r := b.receiver(); return r.Busy && r.RecoverBy == nil })
	b.emit(1, "terminal.update", `{"terminalId":"job","exitStatus":{}}`)
	b.eventually("its end is saved", func() bool { return !b.receiver().Busy })
}

// Nothing is left to receive of work that has ended.
func TestASandboxLeftInBetweenIsNotWokenForWorkThatHasEnded(t *testing.T) {
	t.Parallel()
	b := install(t).background()
	d, leave := b.supervisor()
	b.prompt(d, func() { b.emit(1, "terminal.update", `{"terminalId":"job"}`) })
	b.emit(1, "terminal.update", `{"terminalId":"job","exitStatus":{}}`)
	b.eventually("its end is saved", func() bool { return !b.receiver().Busy })
	leave()
	storetest.Exec(t, b.database, "update session_receivers set tail_until = now() + interval '1 hour', recover_by = now() + interval '1 hour'")
	name := b.sandbox(b.session)
	b.service.Slow(true)
	short, done := context.WithTimeout(ctx, 10*time.Millisecond)
	defer done()
	if _, err := b.service.Suspend(short, name, true); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("the sleep was not cut short:", err)
	}
	b.service.Slow(false)
	b.supervisor()
	b.eventually("another Supervisor has nothing to recover", func() bool { return b.receiver().RecoverBy == nil })
	if woken, state := b.service.Woken(name), b.service.State(name); woken != 1 || state != sandbox.FallingAsleep {
		t.Errorf("woken %d times, and %s", woken, state)
	}
}

// The harness of a turn that is given up does not go on in a sandbox that was
// left in between.
func TestATurnWhoseSandboxWasLeftInBetweenCanBeGivenUp(t *testing.T) {
	// The time to stop is over before anybody looks.
	giveUp := func(i *installation, turn store.Turn) store.Turn {
		i.t.Helper()
		i.cancel(turn.ID, false)
		storetest.Exec(i.t, i.database, "update turns set cancel_requested_at = cancel_requested_at - interval '1 minute' where id = '"+turn.ID.String()+"'")
		i.supervisor()
		ended := i.ended(turn.ID)
		if ended.State != store.TurnCancelled {
			i.t.Fatalf("ended turn = %+v, %+v", ended, ended.Failure)
		}
		return ended
	}
	t.Run("waking", func(t *testing.T) {
		t.Parallel()
		i := install(t)
		driver, leave := i.supervisor()
		_, turn, given, busy := i.asleep(driver)
		busy.Tell("finished", finished)
		i.service.Room(0)
		i.service.Slow(true)
		i.answer(turn.ID, "1", nil)
		i.becomes(given.Sandbox, sandbox.Waking)
		leave()
		i.service.Slow(false)
		if ended := giveUp(i, turn); !ended.OutcomeUnknown {
			t.Errorf("ended turn = %+v", ended)
		}
		given.Stopped(t)
	})
	t.Run("falling asleep", func(t *testing.T) {
		t.Parallel()
		i := install(t, func(c *Config) { c.Idle = 50 * time.Millisecond })
		i.service.KeepProcesses()
		driver, leave := i.supervisor()
		turn := i.send(driver, i.session(store.Agent{}), "ask")
		given := i.service.Turn(t)
		given.Tell("started", started)
		i.service.Slow(true)
		given.Tell("approval.requested", asks)
		i.becomes(given.Sandbox, sandbox.FallingAsleep)
		leave()
		i.service.Slow(false)
		giveUp(i, turn)
		if state := i.service.State(given.Sandbox); state != sandbox.Asleep {
			t.Error("the sandbox is", state)
		}
	})
}

// Whoever finishes a wake-up tells the runner of the turns that were stopped
// while the sandbox slept, whose harness its snapshot holds.
func TestAStoppedTurnEndsAlsoIfNobodyNeedsItsSandbox(t *testing.T) {
	t.Parallel()
	i := install(t, func(c *Config) { c.CancelGrace = time.Minute })
	driver, leave := i.supervisor()
	session, turn, given, busy := i.asleep(driver)
	i.cancel(turn.ID, true)
	i.ended(turn.ID)
	busy.Tell("finished", finished)
	i.service.Room(0)
	i.leftWaking(driver, session, given.Sandbox)
	leave()
	i.config.Idle = 50 * time.Millisecond
	i.supervisor()
	i.becomes(given.Sandbox, sandbox.Asleep)
	if !given.Left() {
		t.Error("the runner was not told that the turn had ended")
	}
}

// A restore that is cut short begins again, so nothing that wakes a sandbox up
// cuts it short after the time that it gives everything else.
func TestSandboxesHaveTimeToWakeUp(t *testing.T) {
	uncut := func(i *installation, name string) {
		i.t.Helper()
		if n := i.service.Cut(name); n != 0 {
			i.t.Errorf("cut short %d times", n)
		}
	}
	t.Run("for a turn without limits", func(t *testing.T) {
		t.Parallel()
		i := install(t, func(c *Config) { c.MaxStartup, c.MaxTurn = 0, 0 })
		driver, _ := i.supervisor()
		session, name := i.used(driver)
		if err := driver.suspend(ctx, session.ID, name, i.service.UID(name)); err != nil {
			t.Fatal(err)
		}
		i.service.Slow(true)
		turn := i.send(driver, session, "two")
		i.becomes(name, sandbox.Waking)
		time.Sleep(100 * time.Millisecond)
		i.service.Slow(false)
		i.goesOn(turn, name)
		uncut(i, name)
	})
	t.Run("for an answer", func(t *testing.T) {
		t.Parallel()
		i := install(t, func(c *Config) { c.CancelGrace = 200 * time.Millisecond })
		driver, _ := i.supervisor()
		_, turn, given, busy := i.asleep(driver)
		busy.Tell("finished", finished)
		i.service.Room(0)
		i.service.Slow(true)
		i.answer(turn.ID, "1", nil)
		i.becomes(given.Sandbox, sandbox.Waking)
		time.Sleep(2 * i.config.CancelGrace)
		i.service.Slow(false)
		given.Answered(t)
		uncut(i, given.Sandbox)
	})
	t.Run("for background work", func(t *testing.T) {
		t.Parallel()
		b := install(t).background()
		driver, leave := b.supervisor()
		b.prompt(driver, func() { b.emit(1, "terminal.update", `{"terminalId":"job"}`) })
		leave()
		name := b.sandbox(b.session)
		b.service.Drain(name)
		driver.evacuate(ctx)
		b.service.Slow(true)
		b.supervisor()
		b.becomes(name, sandbox.Waking)
		time.Sleep(storeTimeout + 200*time.Millisecond)
		b.service.Slow(false)
		b.eventually("the work is followed", func() bool { r := b.receiver(); return r.Busy && r.RecoverBy == nil })
		uncut(b.installation, name)
	})
}

type unanswered struct{ Sandboxes }

func (unanswered) Sandbox(ctx context.Context, _ string) (sandbox.Sandbox, error) {
	<-ctx.Done()
	return sandbox.Sandbox{}, ctx.Err()
}

// What waits for a sandbox to wake up can take long, so to look at the sandbox
// has a limit of its own.
func TestLookingAtASandboxEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		_, err := New(Config{}, unanswered{}, nil, nil, nil).lookupActor(t.Context(), "sandbox", "uid")
		if took := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || took != storeTimeout {
			t.Fatalf("ended with %v after %v", err, took)
		}
	})
}
