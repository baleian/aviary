package driver

import (
	"context"
	"errors"
	"log/slog"

	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

// keep puts the ended session's sandbox to sleep, durably, copies its
// snapshot into a tag, and records the tag in the session for
// SnapshotRetention. A deleted agent's session keeps nothing, since it can no
// longer be forked. A sandbox that is gone has no snapshot to keep, and one
// that has crashed keeps the last that it took. Another operation on the
// sandbox is waited for, as patiently does.
func (d *Driver) keep(ctx context.Context, session store.Session) error {
	agent, err := d.store.Agent(ctx, session.AgentID)
	if err != nil || agent.DeletedAt != nil {
		return err
	}
	tag, err := d.tagSandbox(ctx, session, sandbox.Name(session.ID))
	if errors.Is(err, sandbox.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return d.store.KeepSnapshot(ctx, session.ID, tag, d.config.SnapshotRetention)
}

// Fork and retention both need a durable suspension of this actor. Only
// an ended session may fall back to its last snapshot after a crash.
func (d *Driver) tagSandbox(ctx context.Context, session store.Session, name string) (string, error) {
	err := d.patiently(ctx, func() error {
		seen, err := d.lookupActor(ctx, session.Sandbox, session.SandboxUID)
		if err != nil {
			return err
		}
		switch seen.State {
		case sandbox.Lost:
			return sandbox.ErrNotFound
		case sandbox.Crashed:
			if session.EndedAt == nil {
				return sandbox.ErrCrashed
			}
			return d.halt(ctx, session.ID, session.Sandbox, session.SandboxUID)
		}
		asleep, err := d.sandboxes.Suspend(ctx, session.Sandbox, true)
		if err != nil {
			return err
		}
		return d.recordSandbox(ctx, session.ID, session.SandboxUID, asleep)
	})
	if err != nil {
		return "", err
	}
	var tag string
	err = d.patiently(ctx, func() (err error) {
		if _, err := d.lookupActor(ctx, session.Sandbox, session.SandboxUID); err != nil {
			return err
		}
		tag, err = d.sandboxes.Tag(ctx, session.Sandbox, name)
		return err
	})
	return tag, err
}

// drop deletes the snapshots of ended sessions that are no longer kept.
func (d *Driver) drop(ctx context.Context) {
	expired, err := d.store.ExpiredSnapshots(ctx, dropped)
	if err != nil {
		slog.ErrorContext(ctx, "list the snapshots that are no longer kept", "error", err)
		return
	}
	for _, kept := range expired {
		if err := d.sandboxes.DeleteTag(ctx, kept.Snapshot); err != nil {
			slog.ErrorContext(ctx, "delete the snapshot of an ended session", "session", kept.SessionID, "snapshot", kept.Snapshot, "error", err)
			continue
		}
		if err := d.store.ForgetSnapshot(ctx, kept); err != nil {
			slog.ErrorContext(ctx, "forget the snapshot of an ended session", "session", kept.SessionID, "error", err)
			continue
		}
		slog.InfoContext(ctx, "snapshot of ended session deleted", "session", kept.SessionID, "snapshot", kept.Snapshot)
	}
}
