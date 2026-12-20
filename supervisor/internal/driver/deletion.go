package driver

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/objects"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

// DeleteSession commits the deletion before touching external storage.
// Once the record is gone, the caller cannot retry through the API.
func (d *Driver) DeleteSession(ctx context.Context, id uuid.UUID) error {
	if err := d.store.DeleteSession(ctx, id); err != nil {
		return err
	}
	first, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	d.cleanSessions(first, &id)
	return nil
}

func (d *Driver) retrySessionCleanup(ctx context.Context) {
	if err := d.store.ExpireForks(ctx); err != nil {
		slog.ErrorContext(ctx, "reclaim expired forks", "error", err)
	}
	d.cleanSessions(ctx, nil)
}

// Placement can already have timed out. Only queue the work here so
// the next turn never waits for a Substrate delete.
func (d *Driver) queueLateSandbox(ctx context.Context, session uuid.UUID, name, uid string) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), placing)
	defer cancel()
	if err := d.store.QueueLateSandbox(cleanup, session, sandbox.AtespaceOf(name), name, uid); err != nil {
		slog.ErrorContext(ctx, "queue late sandbox cleanup", "session", session, "sandbox", name, "error", err)
	}
}

func (d *Driver) cleanSessions(ctx context.Context, session *uuid.UUID) {
	const limit = 100
	for ctx.Err() == nil {
		batch, err := d.store.ClaimSessionCleanup(ctx, session, limit, lookEvery*d.config.Sweep)
		if err != nil {
			slog.ErrorContext(ctx, "claim cleanup of deleted sessions", "error", err)
			return
		}
		d.removeResources(ctx, batch)
		if len(batch) < limit {
			return
		}
	}
}

// A crash between deleting a resource and acknowledging the batch can
// repeat a delete. None of these names are reused by another session.
func (d *Driver) removeResources(ctx context.Context, batch []store.SessionCleanup) {
	var done []int64
	for _, item := range batch {
		if ctx.Err() != nil {
			break
		}
		request, cancel := context.WithTimeout(ctx, 30*time.Second)
		var err error
		if item.ForkSource != nil {
			item, err = d.identifyFork(request, item)
		}
		if err == nil {
			err = d.removeResource(request, item)
		}
		cancel()
		if err != nil {
			slog.ErrorContext(ctx, "clean up session resource", "session", item.SessionID, "item", item.ID, "error", err)
			continue
		}
		done = append(done, item.ID)
	}
	if len(done) > 0 && ctx.Err() == nil {
		ack, cancel := context.WithTimeout(ctx, storeTimeout)
		defer cancel()
		if err := d.store.FinishSessionCleanup(ack, done); err != nil {
			slog.ErrorContext(ctx, "acknowledge session cleanup", "error", err)
		}
	}
}

// The child ID belongs to one fork attempt. Check its immutable origin
// and pin the UID before deletion. If the actor is gone or unrelated,
// only the temporary tag, if any, remains to be removed.
func (d *Driver) identifyFork(ctx context.Context, item store.SessionCleanup) (store.SessionCleanup, error) {
	tag := *item.ForkSource
	name := sandbox.ID(sandbox.AtespaceOf(tag), item.SessionID)
	seen, err := d.sandboxes.Sandbox(ctx, name)
	if errors.Is(err, sandbox.ErrNotFound) {
		return item, nil
	}
	if err != nil {
		return item, err
	}
	if seen.Name != name || seen.Session != item.SessionID.String() || seen.SourceTag != tag {
		return item, nil
	}
	if seen.UID == "" {
		return item, errActorChanged
	}
	identified, err := d.store.IdentifyForkSandbox(ctx, item.ID, name, seen.UID)
	if err != nil {
		return item, err
	}
	return identified, nil
}

func (d *Driver) removeResource(ctx context.Context, item store.SessionCleanup) error {
	if item.FileID != nil {
		err := d.config.Objects.Delete(ctx, fileKey(item.SpaceID, *item.FileID))
		if errors.Is(err, objects.ErrNotFound) {
			return nil
		}
		return err
	}
	if item.Sandbox != nil {
		if err := d.sandboxes.Delete(ctx, *item.Sandbox, *item.SandboxUid); err != nil {
			return err
		}
	}
	if item.Snapshot != nil {
		return d.sandboxes.DeleteTag(ctx, *item.Snapshot)
	}
	return nil
}
