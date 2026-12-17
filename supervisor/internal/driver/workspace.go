package driver

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

// A person's command in a session's sandbox, such as a terminal, wakes the
// sandbox as a turn does, and keeps it from being idle while it runs.

// ErrNoSandbox means that the session has no sandbox.
var ErrNoSandbox = errors.New("the session has no sandbox")

// Workspace is the runner of a session's sandbox, which is awake and counts
// as used until Close.
type Workspace struct {
	*sandbox.Runner
	close func()
}

// Close ends the use of the sandbox.
func (w *Workspace) Close() {
	w.close()
}

// Idle returns how long a session's sandbox may go unused before it sleeps,
// or zero if idle sandboxes stay awake.
func (d *Driver) Idle() time.Duration {
	return d.config.Idle
}

// Workspace wakes the session's sandbox for a person's command, and returns
// its runner, which the caller closes once the command is over. It returns
// store.ErrSessionEnded if the session has ended, ErrNoSandbox if it has no
// sandbox, sandbox.ErrNoWorker if no worker has room for the sandbox, and
// another error of waking it, such as sandbox.ErrCrashed or
// sandbox.ErrOperating if another operation on it does not end in time.
func (d *Driver) Workspace(ctx context.Context, sessionID uuid.UUID) (*Workspace, error) {
	session, err := d.store.Session(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if session.EndedAt != nil {
		return nil, store.ErrSessionEnded
	}
	id := session.Sandbox
	if id == "" || session.SandboxState == store.SandboxLost {
		return nil, ErrNoSandbox
	}
	if blocked, err := d.store.SessionStopping(ctx, sessionID); err != nil {
		return nil, err
	} else if blocked {
		return nil, store.ErrSessionBusy
	}
	// Held as it wakes, so that it is not put to sleep to make room.
	release := d.hold(ctx, sessionID, id)
	if err := d.rise(ctx, id, session.SandboxUID); err != nil {
		release()
		if errors.Is(err, errActorChanged) {
			return nil, ErrNoSandbox
		}
		return nil, err
	}
	if session.SandboxState != store.SandboxAwake {
		if err := d.store.SetSandboxState(ctx, sessionID, session.SandboxUID, store.SandboxAwake); err != nil {
			release()
			return nil, err
		}
	}
	return &Workspace{Runner: d.sandboxes.Runner(id), close: release}, nil
}

// rise wakes the sandbox up. Idle sandboxes are put to sleep to make room
// for it, as for a turn, and rise waits up to one Sweep interval for room, as
// while another Supervisor puts them to sleep, and for another operation on
// the sandbox to end.
func (d *Driver) rise(ctx context.Context, id, uid string) error {
	return d.patiently(ctx, func() error {
		err := d.wakeUp(ctx, id, uid)
		for errors.Is(err, sandbox.ErrNoWorker) && d.makeRoom(ctx) {
			err = d.wakeUp(ctx, id, uid)
		}
		return err
	}, sandbox.ErrNoWorker)
}

// patiently runs an operation on a sandbox again while another operation on
// the sandbox is in progress, as when it is put to sleep to make room, or
// while the operation fails with one of the errors of also, for up to one
// Sweep interval.
func (d *Driver) patiently(ctx context.Context, operation func() error, also ...error) error {
	patience := time.After(d.config.Sweep)
	for {
		err := operation()
		retry := errors.Is(err, sandbox.ErrOperating)
		for _, other := range also {
			retry = retry || errors.Is(err, other)
		}
		if !retry {
			return err
		}
		select {
		case <-time.After(d.again()):
		case <-patience:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// hold records that the session's sandbox is in use until the returned
// function lets go of it, and for up to a lease after that. Meanwhile the
// sandbox is not idle, and is not put to sleep to make room.
func (d *Driver) hold(ctx context.Context, sessionID uuid.UUID, id string) func() {
	// The use is recorded until it is let go of, even if the request is
	// cancelled first.
	ctx = context.WithoutCancel(ctx)
	use := func() {
		if err := d.store.UseSandbox(ctx, sessionID, id, d.lease()); err != nil {
			slog.ErrorContext(ctx, "record the use of a sandbox", "session", sessionID, "sandbox", id, "error", err)
		}
	}
	use()
	done := make(chan struct{})
	go func() {
		again := time.NewTicker(d.config.Sweep)
		defer again.Stop()
		for {
			select {
			case <-again.C:
				use()
			case <-done:
				return
			}
		}
	}()
	var once sync.Once
	return func() { once.Do(func() { close(done) }) }
}
