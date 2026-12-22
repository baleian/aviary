package store

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"aviary/supervisor/internal/store/internal/db"
)

// ErrWorkerLimit means a different sandbox would take another sender's room.
var ErrWorkerLimit = errors.New("sender has no more worker places")

// ReserveWorkerPlace holds a sandbox's place during placement or restore.
// A queued turn must still be eligible and unclaimed.
// A zero token means another operation won that race.
func (s *Store) ReserveWorkerPlace(ctx context.Context, sender Person, session uuid.UUID, queued *QueuedTurn, limit int, lease time.Duration) (uuid.UUID, error) {
	return s.reservePlace(ctx, sender, session, queued, "", limit, lease)
}

// ReserveWorkspace protects this incarnation of the sandbox from sleep
// for one handle. Anonymous workspaces also need that protection.
func (s *Store) ReserveWorkspace(ctx context.Context, sender Person, session uuid.UUID, uid string, limit int, lease time.Duration) (uuid.UUID, error) {
	if uid == "" {
		return uuid.Nil, nil
	}
	return s.reservePlace(ctx, sender, session, nil, uid, limit, lease)
}

// HasWorkerRoom reports whether this sender can use a sandbox now.
// Placement rechecks under the sender lock before granting a reservation.
func (s *Store) HasWorkerRoom(ctx context.Context, sender Person, session uuid.UUID, limit int) (bool, error) {
	return hasWorkerRoom(ctx, s.queries, sender, session, limit)
}

func hasWorkerRoom(ctx context.Context, q *db.Queries, sender Person, session uuid.UUID, limit int) (bool, error) {
	return q.HasWorkerRoom(ctx, db.HasWorkerRoomParams{Issuer: sender.Issuer, Subject: sender.Subject, SessionID: session, Places: int32(limit)})
}

func (s *Store) reservePlace(ctx context.Context, sender Person, session uuid.UUID, queued *QueuedTurn, uid string, limit int, lease time.Duration) (uuid.UUID, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	defer tx.Rollback(ctx)
	q := s.queries.WithTx(tx)
	// Take the session lock before the sender lock, including on resume.
	row, err := q.LockSession(ctx, session)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, nil
	}
	if err != nil || row.EndedAt != nil {
		return uuid.Nil, err
	}
	if uid == "" && storedPerson(row.OwnerIssuer, row.OwnerSubject) != sender {
		return uuid.Nil, ErrNotOwner
	}
	// Count in a new statement after the previous holder commits. No
	// database lock or connection is held while waiting for a worker.
	if !sender.IsZero() {
		if err := q.LockWorkerPlaces(ctx, db.LockWorkerPlacesParams{Issuer: sender.Issuer, Subject: sender.Subject}); err != nil {
			return uuid.Nil, err
		}
		room, err := hasWorkerRoom(ctx, q, sender, session, limit)
		if err != nil {
			return uuid.Nil, err
		}
		if !room {
			return uuid.Nil, ErrWorkerLimit
		}
	}
	token := uuid.New()
	var n int64
	if uid != "" {
		n, err = q.ReserveWorkspace(ctx, db.ReserveWorkspaceParams{
			Token: token, Issuer: sender.Issuer, Subject: sender.Subject, SessionID: session, Uid: uid, Seconds: lease.Seconds(),
		})
	} else {
		params := db.ReserveWorkerPlaceParams{Token: token, Issuer: sender.Issuer, Subject: sender.Subject, SessionID: session, Seconds: lease.Seconds()}
		if queued != nil {
			params.TurnID, params.Uid, params.SandboxState = &queued.TurnID, queued.SandboxUID, queued.SandboxState
		}
		n, err = q.ReserveWorkerPlace(ctx, params)
	}
	if err != nil || n == 0 {
		return uuid.Nil, err
	}
	return token, tx.Commit(ctx)
}

func (s *Store) RenewWorkerPlace(ctx context.Context, token uuid.UUID, lease time.Duration) (bool, error) {
	n, err := s.queries.RenewWorkerPlace(ctx, db.RenewWorkerPlaceParams{Token: token, Seconds: lease.Seconds()})
	return n == 1, err
}

func (s *Store) ReleaseWorkerPlace(ctx context.Context, token uuid.UUID) error {
	return s.queries.ReleaseWorkerPlace(ctx, &token)
}

func (s *Store) DropExpiredPlaces(ctx context.Context) error {
	return s.queries.ReleaseWorkerPlace(ctx, nil)
}
