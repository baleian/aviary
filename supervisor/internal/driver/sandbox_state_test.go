package driver

import (
	"context"
	"errors"
	"testing"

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
	i := install(t)
	d := i.driverWithLog(i.log)
	session := i.idle()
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
				ws, err := driver.Workspace(ctx, session.ID)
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
	ws, err := other.Workspace(ctx, session.ID)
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
	if err := d.halt(ctx, session.ID, session.Sandbox, session.SandboxUID); err != nil {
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
	if err := d.halt(ctx, session.ID, name, session.SandboxUID); err != nil {
		t.Fatal(err)
	}
	ws, err := d.Workspace(ctx, session.ID)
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
	ws, err := d.Workspace(ctx, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	ws.Close()
	if got := i.sessionOf(session.ID); got.SandboxState != store.SandboxAwake {
		t.Fatalf("unsuccessful suspend: %+v", got)
	}
}
