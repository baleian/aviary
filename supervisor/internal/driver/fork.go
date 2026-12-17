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

// ErrNoSnapshot means that an ended session's snapshot is no longer kept.
var ErrNoSnapshot = errors.New("the session's snapshot is not kept")

// Fork opens a session that goes on from the last turn of the session with
// the ID: a session of the same agent, owned by owner where callers sign in,
// with title or the session's title, with copies of the session's turns, of the files that their messages named,
// and of its sandbox, with the agent's memory and the files there. An open
// session's sandbox is put to sleep, and an ended session's kept snapshot is
// copied. Fork returns the errors of store.ForkPoint and store.ForkSession,
// store.ErrAgentDeleted if the session's agent is deleted, ErrNoSandbox if
// an open session has no sandbox, ErrNoSnapshot if an ended session's
// snapshot is not kept, sandbox.ErrCrashed if the sandbox has crashed,
// sandbox.ErrOperating if another operation on it does not end in time, or
// the snapshot of its ended session is still being kept, and
// sandbox.ErrNoWorker if no worker has room for the new sandbox in time.
func (d *Driver) Fork(ctx context.Context, id uuid.UUID, owner store.Person, title *string) (store.Session, error) {
	session, err := d.store.Session(ctx, id)
	if err != nil {
		return store.Session{}, err
	}
	seq, err := d.forkPoint(ctx, id)
	if err != nil {
		return store.Session{}, err
	}
	agent, err := d.store.Agent(ctx, session.AgentID)
	if err != nil {
		return store.Session{}, err
	}
	if agent.DeletedAt != nil {
		return store.Session{}, store.ErrAgentDeleted
	}
	fork := store.Fork{Seq: seq, Owner: owner, Title: title, Files: map[uuid.UUID]uuid.UUID{}}
	if fork.ID, err = uuid.NewV7(); err != nil {
		return store.Session{}, err
	}
	// What a fork that fails has made goes, even if the request is cancelled.
	undo := context.WithoutCancel(ctx)
	tag, made, err := d.snapshotOf(ctx, session, fork.ID)
	if err != nil {
		return store.Session{}, err
	}
	if made {
		defer func() {
			if err := d.sandboxes.DeleteTag(undo, tag); err != nil {
				slog.ErrorContext(ctx, "delete the tag of a fork", "session", fork.ID, "tag", tag, "error", err)
			}
		}()
	}
	request := sandbox.Request{Session: fork.ID, Atespace: sandbox.AtespaceOf(tag), Harness: agent.Harness}
	fork.Sandbox = sandbox.ID(request.Atespace, fork.ID)
	var copied []string
	fail := func(err error) (store.Session, error) {
		if err := d.sandboxes.Delete(undo, fork.Sandbox, fork.SandboxUID); err != nil {
			slog.ErrorContext(ctx, "delete the sandbox of a fork that failed", "session", fork.ID, "error", err)
		}
		for _, key := range copied {
			if err := d.config.Objects.Delete(undo, key); err != nil {
				slog.ErrorContext(ctx, "delete a file of a fork that failed", "session", fork.ID, "key", key, "error", err)
			}
		}
		return store.Session{}, err
	}
	fork.SandboxUID, err = d.sandboxes.CreateFrom(ctx, request, tag)
	if fork.SandboxUID == "" {
		return store.Session{}, fmt.Errorf("create fork sandbox: %w", err)
	}
	if err != nil {
		return fail(err)
	}
	// Put to sleep once, the new sandbox has a snapshot of its own, and no
	// longer needs the tag.
	if err := d.rest(ctx, id, fork); err != nil {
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

// snapshotOf returns the tag of the snapshot from which to fork the session,
// and whether it made the tag for the fork. An ended session has the tag that
// keeps its snapshot. An open session's sandbox is put to sleep, and its
// snapshot is copied into a new tag.
func (d *Driver) snapshotOf(ctx context.Context, session store.Session, fork uuid.UUID) (string, bool, error) {
	if session.EndedAt != nil {
		switch {
		case session.Snapshot != "":
			return session.Snapshot, false, nil
		case session.Sandbox != "":
			// The snapshot of its sandbox is being kept.
			return "", false, fmt.Errorf("sandbox %s: %w", session.Sandbox, sandbox.ErrOperating)
		}
		return "", false, ErrNoSnapshot
	}
	if session.Sandbox == "" || session.SandboxState == store.SandboxLost {
		return "", false, ErrNoSandbox
	}
	seen, err := d.sandboxes.Sandbox(ctx, session.Sandbox)
	switch {
	case errors.Is(err, sandbox.ErrNotFound), err == nil && seen.State == sandbox.Lost:
		return "", false, ErrNoSandbox
	case err != nil:
		return "", false, err
	case seen.UID != session.SandboxUID:
		return "", false, ErrNoSandbox
	case seen.State == sandbox.Crashed:
		return "", false, fmt.Errorf("sandbox %s: %w", session.Sandbox, sandbox.ErrCrashed)
	}
	err = d.patiently(ctx, func() error { return d.sandboxes.Suspend(ctx, session.Sandbox, true) })
	if err != nil {
		return "", false, err
	}
	if err := d.store.SetSandboxState(ctx, session.ID, session.SandboxUID, store.SandboxAsleep); err != nil {
		return "", false, err
	}
	var tag string
	err = d.patiently(ctx, func() (err error) {
		tag, err = d.sandboxes.Tag(ctx, session.Sandbox, "fork-"+fork.String())
		return err
	})
	return tag, err == nil, err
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
// to sleep to make room for it, and rest waits for room as rise does.
func (d *Driver) rest(ctx context.Context, parent uuid.UUID, fork store.Fork) error {
	id := fork.Sandbox
	resume := func() error {
		if _, err := d.lookupActor(ctx, id, fork.SandboxUID); err != nil {
			return err
		}
		return d.sandboxes.Resume(ctx, id)
	}
	err := d.patiently(ctx, func() error {
		err := resume()
		for errors.Is(err, sandbox.ErrNoWorker) && d.makeRoom(ctx) {
			err = resume()
		}
		return err
	}, sandbox.ErrNoWorker)
	if err != nil {
		return err
	}
	// The source is checked against the store before copying and again by
	// ForkSession under lock. Bind only the unpublished child we created.
	seen, err := d.sandboxes.Sandbox(ctx, id)
	if err != nil {
		return err
	}
	if seen.UID != fork.SandboxUID || seen.Session != fork.ID.String() || seen.State != sandbox.Running {
		return ErrNoSandbox
	}
	if err := d.sandboxes.Runner(id).BindFork(ctx, parent, fork.ID); err != nil {
		return err
	}
	if err := d.patiently(ctx, func() error {
		if _, err := d.lookupActor(ctx, id, fork.SandboxUID); err != nil {
			return err
		}
		return d.sandboxes.Suspend(ctx, id, true)
	}); err != nil {
		return err
	}
	seen, err = d.sandboxes.Sandbox(ctx, id)
	if err != nil {
		return err
	}
	if seen.UID != fork.SandboxUID || seen.State != sandbox.Asleep {
		return ErrNoSandbox
	}
	return nil
}
