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
	seq, err := d.store.ForkPoint(ctx, id)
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
	tag, err := forkSnapshot(session)
	if err != nil {
		return store.Session{}, err
	}
	fork := store.Fork{Seq: seq, Owner: owner, Title: title, Files: map[uuid.UUID]uuid.UUID{}}
	if fork.ID, err = uuid.NewV7(); err != nil {
		return store.Session{}, err
	}
	files, err := d.store.SessionFiles(ctx, id)
	if err != nil {
		return store.Session{}, err
	}
	for _, file := range files {
		to, err := uuid.NewV7()
		if err != nil {
			return store.Session{}, err
		}
		fork.Files[file.ID] = to
	}
	lease := max(storeTimeout, d.lease())
	until := time.Now().Add(lease)
	if err := d.store.ReserveFork(ctx, id, &fork, lease); err != nil {
		return store.Session{}, err
	}
	parent := ctx
	p := keepReservation(ctx, fork.ID, lease, until, d.store.RenewFork)
	ctx = p.ctx
	left := store.ForkCleanup{SessionID: fork.ID, SpaceID: agent.Space}
	defer func() {
		p.close()
		d.cleanFork(parent, id, left)
	}()
	if tag == "" {
		tag, err = d.tagSandbox(ctx, session, "fork-"+fork.ID.String())
		if errors.Is(err, sandbox.ErrNotFound) || errors.Is(err, errActorChanged) {
			return store.Session{}, ErrNoSandbox
		}
		if err != nil {
			return store.Session{}, err
		}
		left.Tag = tag
	}

	request := sandbox.Request{Session: fork.ID, Atespace: sandbox.AtespaceOf(tag), Harness: agent.Harness}
	fork.Sandbox = sandbox.ID(request.Atespace, fork.ID)
	fork.SandboxUID, err = d.sandboxes.CreateFrom(ctx, request, tag)
	if fork.SandboxUID == "" {
		if !errors.Is(err, sandbox.ErrActorExists) {
			left.SourceTag = tag
		}
		return store.Session{}, fmt.Errorf("create fork sandbox: %w", err)
	}
	left.Sandbox, left.SandboxUID = fork.Sandbox, fork.SandboxUID
	if err != nil {
		return store.Session{}, err
	}
	// Put to sleep once, the new sandbox has a snapshot of its own, and no
	// longer needs the tag.
	if err := d.rest(ctx, id, fork); err != nil {
		return store.Session{}, err
	}
	for _, file := range files {
		to := fork.Files[file.ID]
		key := fileKey(file.SpaceID, to)
		// A file whose bytes are gone stays so in the fork.
		if err := d.config.Objects.Copy(ctx, fileKey(file.SpaceID, file.ID), key); err != nil && !errors.Is(err, objects.ErrNotFound) {
			return store.Session{}, err
		}
	}
	// Adoption locks the reservation until commit. A concurrent renewal
	// could time out on that lock during a large history copy.
	p.close()
	forked, err := d.store.ForkSession(parent, id, fork)
	if err != nil {
		return store.Session{}, err
	}
	left.Sandbox, left.SandboxUID = "", ""
	slog.InfoContext(parent, "session forked", "session", forked.ID, "from", id, "sandbox", fork.Sandbox)
	return forked, nil
}

// Record the whole cleanup before the first external delete. The immediate
// attempt gets one budget regardless of the number of copied files.
func (d *Driver) cleanFork(ctx context.Context, source uuid.UUID, left store.ForkCleanup) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
	defer cancel()
	// The reservation owns all possible target keys, even on a lost
	// copy reply. A committed fork no longer has a reservation.
	if err := d.store.AbandonFork(cleanup, left.SessionID); err != nil {
		slog.ErrorContext(ctx, "release fork storage", "session", left.SessionID, "error", err)
	}
	batch, err := d.store.QueueForkCleanup(cleanup, source, left, storeTimeout)
	if err != nil {
		slog.ErrorContext(ctx, "queue fork cleanup", "session", left.SessionID, "sandbox", left.Sandbox, "tag", left.Tag, "error", err)
		return
	}
	// With a lost response the actor can still be appearing. Leave
	// the lookup to the first scheduled retry.
	if left.SourceTag == "" {
		d.removeResources(cleanup, batch)
		d.cleanSessions(cleanup, &left.SessionID)
	}
}

// Reject an unavailable source before reserving storage or target keys.
// An empty tag means the open sandbox needs a snapshot after reservation.
func forkSnapshot(session store.Session) (string, error) {
	if session.EndedAt != nil {
		switch {
		case session.Snapshot != "":
			return session.Snapshot, nil
		case session.Sandbox != "":
			// The snapshot of its sandbox is still being kept.
			return "", fmt.Errorf("sandbox %s: %w", session.Sandbox, sandbox.ErrOperating)
		}
		return "", ErrNoSnapshot
	}
	if session.Sandbox == "" || session.SandboxState == store.SandboxLost {
		return "", ErrNoSandbox
	}
	return "", nil
}

// rest wakes the sandbox and puts it to sleep, durably. Idle sandboxes are put
// to sleep to make room for it, and rest waits for room as rise does.
func (d *Driver) rest(ctx context.Context, parent uuid.UUID, fork store.Fork) error {
	ctx, free, err := d.usePlace(ctx, fork.Owner, fork.ID, "", false)
	if err != nil {
		return err
	}
	defer free()
	id := fork.Sandbox
	resume := func() error {
		if _, err := d.lookupActor(ctx, id, fork.SandboxUID); err != nil {
			return err
		}
		_, err := d.sandboxes.Resume(ctx, id)
		return err
	}
	err = d.patiently(ctx, func() error {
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
		_, err := d.sandboxes.Suspend(ctx, id, true)
		return err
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
