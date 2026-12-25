package driver

import (
	"context"
	"errors"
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
	// Context ends with the request or the worker reservation.
	Context context.Context
	close   func()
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
func (d *Driver) Workspace(ctx context.Context, sessionID uuid.UUID, sender store.Person) (*Workspace, error) {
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
	// A single lease both counts the place and excludes suspension.
	var held context.Context
	var release func()
	if err := d.patiently(ctx, func() error {
		var err error
		held, release, err = d.usePlace(ctx, sender, sessionID, session.SandboxUID, false)
		return err
	}); err != nil {
		return nil, err
	}
	if err := d.rise(held, session); err != nil {
		release()
		if errors.Is(err, errActorChanged) {
			return nil, ErrNoSandbox
		}
		return nil, err
	}
	return &Workspace{Runner: d.sandboxes.Runner(id), Context: held, close: release}, nil
}

// rise wakes the session's sandbox up. Idle sandboxes are put to sleep to make
// room for it, as for a turn, and rise waits up to one Sweep interval for
// room, as while another Supervisor puts them to sleep, and for another
// operation on the sandbox to end.
func (d *Driver) rise(ctx context.Context, session store.Session) error {
	return d.patiently(ctx, func() error {
		for {
			err := d.awaken(ctx, session)
			if !errors.Is(err, sandbox.ErrNoWorker) || !d.makeRoom(ctx) {
				return err
			}
		}
	}, sandbox.ErrNoWorker)
}

// awaken wakes the session's sandbox, unless it is awake, for something other
// than its next turn.
func (d *Driver) awaken(ctx context.Context, session store.Session) error {
	seen, err := d.lookupActor(ctx, session.Sandbox, session.SandboxUID)
	if err != nil {
		return err
	}
	if seen.State != sandbox.Running {
		if seen, err = d.sandboxes.Resume(ctx, session.Sandbox); err != nil {
			return err
		}
	}
	if seen.State != sandbox.Running {
		return sandbox.ErrOperating
	}
	if err := d.recordSandbox(ctx, session.ID, session.SandboxUID, seen); err != nil {
		return err
	}
	return d.endEarlier(ctx, session.ID, session.Sandbox)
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
