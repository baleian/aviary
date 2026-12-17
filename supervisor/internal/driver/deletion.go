package driver

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/objects"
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
	d.cleanSessions(ctx, nil)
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
		err := d.removeResource(request, item)
		cancel()
		if err != nil {
			slog.ErrorContext(ctx, "clean up a deleted session", "session", item.SessionID, "item", item.ID, "error", err)
			continue
		}
		done = append(done, item.ID)
	}
	if len(done) > 0 {
		ack, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := d.store.FinishSessionCleanup(ack, done); err != nil {
			slog.ErrorContext(ctx, "acknowledge cleanup of deleted sessions", "error", err)
		}
	}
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
		// keep may have tagged the sandbox just before deletion, without
		// recording the tag yet. It uses the sandbox's own name.
		if item.Snapshot == nil {
			return d.sandboxes.DeleteTag(ctx, *item.Sandbox)
		}
	}
	return d.sandboxes.DeleteTag(ctx, *item.Snapshot)
}
