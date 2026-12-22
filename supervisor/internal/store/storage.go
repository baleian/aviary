package store

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"aviary/supervisor/internal/store/internal/db"
)

var (
	ErrStorageFull = errors.New("storage limit reached")
	ErrStorageRate = errors.New("storage creation rate reached")
)

// StorageLimits apply to one sender across all Supervisors. Zero disables
// that check. Existing turns can always settle their actual output.
type StorageLimits struct {
	RecordBytes, FileBytes           int64
	ActionsPerMinute, BytesPerMinute int64
}

// WithStorageLimits shares the pool and its admission permits.
func (s *Store) WithStorageLimits(limits StorageLimits) *Store {
	if s == nil {
		return nil
	}
	view := *s
	view.storage = limits
	return &view
}

func (s *Store) allocate(ctx context.Context, q *db.Queries, sender Person, records, files int64, preview []byte, lockQueue bool) error {
	return storageResult(q.AllocateStorage(ctx, db.AllocateStorageParams{
		Issuer: sender.Issuer, Subject: sender.Subject, Records: records, Files: files,
		MaxRecords: s.storage.RecordBytes, MaxFiles: s.storage.FileBytes,
		ActionRate: s.storage.ActionsPerMinute, ByteRate: s.storage.BytesPerMinute,
		Preview: preview != nil, Message: preview, LockQueue: lockQueue,
	}))
}

func storageResult(reason string, err error) error {
	if err != nil {
		return err
	}
	switch reason {
	case "":
		return nil
	case "storage_full":
		return ErrStorageFull
	case "storage_rate":
		return ErrStorageRate
	default:
		return errors.New("unknown storage refusal")
	}
}

// Fixed allowances for the rows and indexes even on an empty turn or
// upload. Payloads are counted separately, without a compression discount.
const (
	turnOverhead = 4096
	fileOverhead = 1024
)

func (s *Store) previewTurn(ctx context.Context, sender Person, message []byte) error {
	if s.storage == (StorageLimits{}) || message == nil {
		return nil
	}
	return s.allocate(ctx, s.queries, sender, turnOverhead, 0, message, false)
}

func lockForkPoint(ctx context.Context, q *db.Queries, source uuid.UUID, seq int) error {
	if _, err := q.LockSession(ctx, source); errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	last, err := forkPoint(ctx, q, source)
	if err == nil && last != seq {
		return ErrSessionBusy
	}
	return err
}

func (f Fork) fileIDs() (from, to []uuid.UUID) {
	for id, copyID := range f.Files {
		from, to = append(from, id), append(to, copyID)
	}
	return from, to
}

// ReserveFork charges the caller for the entire copy before creating
// external resources. The source lock ends before any network transfer.
func (s *Store) ReserveFork(ctx context.Context, source uuid.UUID, f *Fork, lease time.Duration) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := s.queries.WithTx(tx)
	if err := lockForkPoint(ctx, q, source, f.Seq); err != nil {
		return err
	}
	if err := s.chargeFork(ctx, q, source, *f, lease); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	f.reserved = true
	return nil
}

func (s *Store) chargeFork(ctx context.Context, q *db.Queries, source uuid.UUID, f Fork, lease time.Duration) error {
	from, to := f.fileIDs()
	size, err := q.SizeFork(ctx, db.SizeForkParams{SessionID: source, Files: from})
	if err != nil {
		return err
	}
	if err := s.allocate(ctx, q, f.Owner, size.Records+size.Metadata, size.Objects, nil, false); err != nil {
		return err
	}
	if err := q.ReserveFork(ctx, db.ReserveForkParams{
		ID: f.ID, Issuer: f.Owner.Issuer, Subject: f.Owner.Subject, Bytes: size.Records, Seconds: lease.Seconds(),
	}); err != nil {
		return err
	}
	if len(from) == 0 {
		return nil
	}
	n, err := q.ReserveCopies(ctx, db.ReserveCopiesParams{
		ForkID: f.ID, SessionID: source, Issuer: f.Owner.Issuer, Subject: f.Owner.Subject, FromFiles: from, ToFiles: to,
	})
	if err == nil && int(n) != len(from) {
		return ErrSessionBusy
	}
	return err
}

func (s *Store) RenewFork(ctx context.Context, id uuid.UUID, lease time.Duration) (bool, error) {
	n, err := s.queries.RenewFork(ctx, db.RenewForkParams{ID: id, Seconds: lease.Seconds()})
	return n == 1, err
}

// AbandonFork is a no-op if the fork committed despite a lost reply.
func (s *Store) AbandonFork(ctx context.Context, id uuid.UUID) error {
	return s.queries.AbandonFork(ctx, db.AbandonForkParams{ID: id})
}

func (s *Store) ExpireForks(ctx context.Context) error {
	ids, err := s.queries.ExpiredForks(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.queries.AbandonFork(ctx, db.AbandonForkParams{ID: id, ExpiredOnly: true}); err != nil {
			return err
		}
	}
	return nil
}
