package driver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/objects"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

const (
	// recording is how long a fork waits for the record of a turn that has
	// just ended, and recorded how often it looks.
	recording = 5 * time.Second
	recorded  = 50 * time.Millisecond
)

// Fork opens a session that goes on from the last turn of the session with
// the ID: a session of the same agent, owned by owner where callers sign in,
// with copies of the session's turns, of the files that their messages named,
// and of its sandbox, with the agent's memory and the files there. The
// session's sandbox is put to sleep. Fork returns the errors of
// store.ForkPoint and store.ForkSession, ErrNoSandbox if the session has no
// sandbox, sandbox.ErrCrashed if its sandbox has crashed,
// sandbox.ErrOperating if its sandbox is busy with another operation or wakes
// up meanwhile, and sandbox.ErrNoWorker if no worker has room for the new
// sandbox.
func (d *Driver) Fork(ctx context.Context, id uuid.UUID, owner store.Person) (store.Session, error) {
	session, err := d.store.Session(ctx, id)
	if err != nil {
		return store.Session{}, err
	}
	seq, err := d.forkPoint(ctx, id)
	if err != nil {
		return store.Session{}, err
	}
	if session.Sandbox == "" || session.SandboxState == store.SandboxLost {
		return store.Session{}, ErrNoSandbox
	}
	seen, err := d.sandboxes.Sandbox(ctx, session.Sandbox)
	switch {
	case errors.Is(err, sandbox.ErrNotFound), err == nil && seen.State == sandbox.Lost:
		return store.Session{}, ErrNoSandbox
	case err != nil:
		return store.Session{}, err
	case seen.State == sandbox.Crashed:
		return store.Session{}, fmt.Errorf("sandbox %s: %w", session.Sandbox, sandbox.ErrCrashed)
	}
	agent, err := d.store.Agent(ctx, session.AgentID)
	if err != nil {
		return store.Session{}, err
	}
	fork := store.Fork{Seq: seq, Owner: owner, Files: map[uuid.UUID]uuid.UUID{}}
	if fork.ID, err = uuid.NewV7(); err != nil {
		return store.Session{}, err
	}
	request := sandbox.Request{Session: fork.ID, Atespace: sandbox.AtespaceOf(session.Sandbox), Harness: agent.Harness}
	fork.Sandbox = sandbox.ID(request.Atespace, fork.ID)

	// What a fork that fails has made goes, even if the request is cancelled.
	undo := context.WithoutCancel(ctx)
	if err := d.sandboxes.Suspend(ctx, session.Sandbox, true); err != nil {
		return store.Session{}, err
	}
	if err := d.store.SetSandboxState(ctx, id, session.Sandbox, store.SandboxAsleep); err != nil {
		return store.Session{}, err
	}
	tag, err := d.sandboxes.Tag(ctx, session.Sandbox, "fork-"+fork.ID.String())
	if err != nil {
		return store.Session{}, err
	}
	defer func() {
		if err := d.sandboxes.DeleteTag(undo, tag); err != nil {
			slog.ErrorContext(ctx, "delete the tag of a fork", "session", fork.ID, "tag", tag, "error", err)
		}
	}()
	var copied []string
	fail := func(err error) (store.Session, error) {
		if err := d.sandboxes.Delete(undo, fork.Sandbox, ""); err != nil {
			slog.ErrorContext(ctx, "delete the sandbox of a fork that failed", "session", fork.ID, "error", err)
		}
		for _, key := range copied {
			if err := d.config.Objects.Delete(undo, key); err != nil {
				slog.ErrorContext(ctx, "delete a file of a fork that failed", "session", fork.ID, "key", key, "error", err)
			}
		}
		return store.Session{}, err
	}
	if err := d.sandboxes.CreateFrom(ctx, request, tag); err != nil {
		return fail(err)
	}
	// Put to sleep once, the new sandbox has a snapshot of its own, and no
	// longer needs the tag.
	if err := d.rest(ctx, fork.Sandbox); err != nil {
		return fail(err)
	}
	files, err := d.store.SessionFiles(ctx, id)
	if err != nil {
		return fail(err)
	}
	for _, file := range files {
		to, err := uuid.NewV7()
		if err != nil {
			return fail(err)
		}
		key := fileKey(file.SpaceID, to)
		// A file whose bytes are gone stays so in the fork.
		if err := d.config.Objects.Copy(ctx, fileKey(file.SpaceID, file.ID), key); err != nil && !errors.Is(err, objects.ErrNotFound) {
			return fail(err)
		}
		fork.Files[file.ID] = to
		copied = append(copied, key)
	}
	forked, err := d.store.ForkSession(ctx, id, fork)
	if err != nil {
		return fail(err)
	}
	slog.InfoContext(ctx, "session forked", "session", forked.ID, "from", id, "sandbox", fork.Sandbox)
	return forked, nil
}

// forkPoint returns the session's last turn as store.ForkPoint does. A turn
// that has just ended may still be getting its record: forkPoint waits for it
// for a while, and then returns store.ErrSessionBusy.
func (d *Driver) forkPoint(ctx context.Context, id uuid.UUID) (int, error) {
	patience := time.After(recording)
	for {
		seq, err := d.store.ForkPoint(ctx, id)
		if !errors.Is(err, store.ErrUnrecorded) {
			return seq, err
		}
		select {
		case <-time.After(recorded):
		case <-patience:
			return 0, store.ErrSessionBusy
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
}

// rest wakes the sandbox and puts it to sleep, durably. Idle sandboxes are put
// to sleep to make room for it.
func (d *Driver) rest(ctx context.Context, id string) error {
	err := d.sandboxes.Resume(ctx, id)
	for errors.Is(err, sandbox.ErrNoWorker) && d.makeRoom(ctx) {
		err = d.sandboxes.Resume(ctx, id)
	}
	if err != nil {
		return err
	}
	return d.sandboxes.Suspend(ctx, id, true)
}
