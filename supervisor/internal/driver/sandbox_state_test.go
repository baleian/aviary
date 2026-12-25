package driver

import (
	"context"
	"errors"
	"testing"
	"time"

	"aviary/supervisor/internal/metrics"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/sandbox/sandboxtest"
	"aviary/supervisor/internal/store"
)

type afterSandboxRead struct {
	*sandboxtest.Service
	after func()
}

func (s afterSandboxRead) Sandbox(ctx context.Context, name string) (sandbox.Sandbox, error) {
	seen, err := s.Service.Sandbox(ctx, name)
	s.after()
	return seen, err
}

func runningSandbox(t *testing.T) (*installation, *Driver, store.Session) {
	t.Helper()
	return runningSandboxAs(t, store.Person{})
}

// runningSandboxAs returns a driver whose loops do not run. As nothing renews
// the leases of its turns, they are as long as in production.
func runningSandboxAs(t *testing.T, owner store.Person) (*installation, *Driver, store.Session) {
	t.Helper()
	i := install(t, func(c *Config) { c.Sweep = Sweep })
	d := i.driverWithLog(i.log)
	session := i.idleAs(owner)
	name, _, err := d.create(ctx, session.ID, "", "opencode", sandbox.Egress{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := i.service.Resume(ctx, name); err != nil {
		t.Fatal(err)
	}
	d.look(ctx)
	return i, d, i.sessionOf(session.ID)
}

func TestWorkspaceOrdersSandboxChanges(t *testing.T) {
	for _, late := range []bool{false, true} {
		name := "sleep recorded during wake"
		if late {
			name = "sleep recorded after wake"
		}
		t.Run(name, func(t *testing.T) {
			i, d, session := runningSandbox(t)
			asleep, err := i.service.Suspend(ctx, session.Sandbox, false)
			if err != nil {
				t.Fatal(err)
			}
			wake := func(driver *Driver) {
				t.Helper()
				ws, err := driver.Workspace(ctx, session.ID, store.Person{})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(ws.Close)
			}
			record := func(driver *Driver) {
				driver.correct(ctx, session, asleep)
			}
			service := afterSandboxRead{i.service, func() {
				if late {
					wake(d)
				} else {
					record(d)
				}
			}}
			other := New(i.config, service, i.store, i.events, metrics.New(nil))
			if late {
				record(other)
			} else {
				wake(other)
			}
			if got := i.sessionOf(session.ID); got.SandboxState != store.SandboxAwake || i.service.State(session.Sandbox) != sandbox.Running {
				t.Fatalf("actor %s, session %s", i.service.State(session.Sandbox), got.SandboxState)
			}
		})
	}
}

func TestWorkspacePreventsStaleIdleSleep(t *testing.T) {
	i, d, session := runningSandbox(t)
	idle, err := i.store.IdleSandboxes(ctx, 1)
	if err != nil || len(idle) != 1 {
		t.Fatalf("idle: %v, %v", idle, err)
	}
	other := i.driverWithLog(i.log)
	ws, err := other.Workspace(ctx, session.ID, store.Person{})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	if err := d.suspend(ctx, idle[0].SessionID, idle[0].Sandbox, idle[0].SandboxUID); !errors.Is(err, errNotIdle) {
		t.Fatalf("suspend while in use: %v", err)
	}
	if got := i.service.State(session.Sandbox); got != sandbox.Running {
		t.Fatalf("sandbox in use went to sleep: %s", got)
	}
}

func TestSandboxLateWakeCannotUndoRevert(t *testing.T) {
	i, d, session := runningSandbox(t)
	if err := d.suspend(ctx, session.ID, session.Sandbox, session.SandboxUID); err != nil {
		t.Fatal(err)
	}
	session = i.sessionOf(session.ID)
	awake, err := i.service.Resume(ctx, session.Sandbox)
	if err != nil {
		t.Fatal(err)
	}
	// Revert does not advance the snapshot generation.
	i.service.Crash(session.Sandbox, "crashed")
	crashed, err := i.service.Sandbox(ctx, session.Sandbox)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.revert(ctx, session.ID, crashed); err != nil {
		t.Fatal(err)
	}
	if err := d.recordSandbox(ctx, session.ID, session.SandboxUID, awake); err != nil {
		t.Fatal(err)
	}
	if got := i.sessionOf(session.ID); got.SandboxVersion <= awake.Version || got.SandboxState != store.SandboxAsleep {
		t.Fatalf("late wake after revert: %+v", got)
	}
}

type oldAssignments struct {
	*sandboxtest.Service
	listed []sandbox.Assignment
}

func (s oldAssignments) Draining(context.Context, []string) ([]sandbox.Assignment, error) {
	return s.listed, nil
}

func TestSandboxStaleMaintenance(t *testing.T) {
	i, d, session := runningSandbox(t)
	name := session.Sandbox
	i.service.Crash(name, "crashed")
	crashed, err := i.service.Sandbox(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.revert(ctx, session.ID, crashed); err != nil {
		t.Fatal(err)
	}
	ws, err := d.Workspace(ctx, session.ID, store.Person{})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	d.recover(ctx, session, crashed)
	if got := i.service.State(name); got != sandbox.Running {
		t.Fatalf("reverted a recovered actor: %s", got)
	}
	old := oldAssignments{i.service, []sandbox.Assignment{
		{Name: name, UID: "previous"},
		{Name: name, UID: session.SandboxUID, Worker: "previous-worker"},
	}}
	other := New(i.config, old, i.store, i.events, metrics.New(nil))
	other.evacuate(ctx)
	if got := i.service.State(name); got != sandbox.Running {
		t.Fatalf("evacuated a stale assignment: %s", got)
	}
	i.service.Drain(name)
	d.evacuate(ctx)
	if got := i.sessionOf(session.ID); got.SandboxState != store.SandboxAsleep || i.service.Durable(name) != 1 {
		t.Fatalf("current assignment: %+v", got)
	}
}

func TestWorkspaceAfterFailedSandboxSleep(t *testing.T) {
	i, d, session := runningSandbox(t)
	i.service.Operate(session.Sandbox, 1)
	if err := d.suspend(ctx, session.ID, session.Sandbox, session.SandboxUID); !errors.Is(err, sandbox.ErrOperating) {
		t.Fatalf("failed suspension: %v", err)
	}
	ws, err := d.Workspace(ctx, session.ID, store.Person{})
	if err != nil {
		t.Fatal(err)
	}
	ws.Close()
	if got := i.sessionOf(session.ID); got.SandboxState != store.SandboxAwake {
		t.Fatalf("unsuccessful suspend: %+v", got)
	}
}

// A queued cancellation can finish a later turn before the current one.
func TestSandboxMaintenanceLeavesUnfinishedTurnToItsWriter(t *testing.T) {
	for _, state := range []sandbox.State{sandbox.Crashed, sandbox.Lost} {
		t.Run(string(state), func(t *testing.T) {
			i, d, session := runningSandbox(t)
			first := i.send(d, &session, "running")
			if _, err := i.store.DispatchTurn(ctx, first.ID); err != nil {
				t.Fatal(err)
			}
			second := i.send(d, &session, "queued")
			if turn, err := d.Cancel(ctx, second.ID, store.Person{}, ""); err != nil || turn.EndedAt == nil {
				t.Fatalf("cancel queued turn = %+v, %v", turn, err)
			}
			if state == sandbox.Crashed {
				i.service.Crash(session.Sandbox, "crash")
			} else {
				i.service.Lose(session.Sandbox)
			}
			d.look(ctx)
			if got := i.sessionOf(session.ID); got.SandboxState != store.SandboxAwake {
				t.Errorf("maintenance changed the unfinished turn's sandbox to %s", got.SandboxState)
			}
			if state == sandbox.Crashed && i.service.State(session.Sandbox) != sandbox.Crashed {
				t.Error("maintenance reverted the unfinished turn's sandbox")
			}
		})
	}
}

func TestSandboxMaintenanceRequiresCompleteListing(t *testing.T) {
	i, d, changed := runningSandbox(t)
	asleep, err := i.service.Suspend(ctx, changed.Sandbox, false)
	if err != nil {
		t.Fatal(err)
	}
	missing := i.idle()
	name, _, err := d.create(ctx, missing.ID, "", "opencode", sandbox.Egress{})
	if err != nil {
		t.Fatal(err)
	}
	i.service.Lose(name)
	stray := i.idle()
	if _, err := i.service.Create(ctx, sandbox.Request{Session: stray.ID}); err != nil {
		t.Fatal(err)
	}
	i.service.Age(sandbox.Name(stray.ID), time.Hour)
	orphan, err := i.service.Sandbox(ctx, sandbox.Name(stray.ID))
	if err != nil {
		t.Fatal(err)
	}

	partial := sandboxListing{Service: i.service, listed: []sandbox.Sandbox{asleep, orphan}, err: errors.New("next page unavailable")}
	New(i.config, partial, i.store, i.events, metrics.New(nil)).look(ctx)
	check := func(wantChanged, wantMissing, wantUID string) {
		t.Helper()
		got := i.sessionOf(changed.ID)
		lost := i.sessionOf(missing.ID)
		uid := i.service.UID(orphan.Name)
		if got.SandboxState != wantChanged || lost.SandboxState != wantMissing || uid != wantUID {
			t.Errorf("changed, missing, orphan UID = %q, %q, %q, want %q, %q, %q", got.SandboxState, lost.SandboxState, uid, wantChanged, wantMissing, wantUID)
		}
	}
	check(store.SandboxAwake, store.SandboxAsleep, orphan.UID)
	d.look(ctx)
	check(store.SandboxAsleep, store.SandboxLost, "")
}

func TestDispatchDuringSandboxSleep(t *testing.T) {
	i, sleeping, session := runningSandbox(t)
	other := i.driverWithLog(i.log)
	var turn store.Turn
	// Another Supervisor accepts a message after the sleep reservation
	// but before Substrate has even seen the suspension request.
	sleeping.sandboxes = afterSandboxRead{i.service, func() {
		turn = i.send(other, &session, "continue")
		other.dispatch(t.Context())
		if got := i.turn(turn.ID); got.State != store.TurnQueued {
			t.Fatalf("turn dispatched during sleep: %s", got.State)
		}
	}}
	if err := sleeping.suspend(ctx, session.ID, session.Sandbox, session.SandboxUID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-sleeping.wake:
	default:
		t.Fatal("releasing sleep did not wake dispatch for the queued turn")
	}
	other.dispatch(t.Context())
	given := i.service.TurnWith(t, turn.ID.String())
	given.Tell("started", started)
	given.Tell("finished", finished)
	if ended := i.ended(turn.ID); ended.State != store.TurnCompleted || i.service.Activations() != 1 {
		t.Fatalf("ended as %s with %d activations", ended.State, i.service.Activations())
	}
	i.left(other, turn.ID)
}
