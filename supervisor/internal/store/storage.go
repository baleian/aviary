package store

import (
	"context"
	"errors"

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

func (s *Store) allocateTurn(ctx context.Context, q *db.Queries, sender Person, records int64, preview []byte, lockQueue bool) error {
	return storageResult(q.AllocateTurnStorage(ctx, db.AllocateTurnStorageParams{
		Issuer: sender.Issuer, Subject: sender.Subject, Records: records, MaxRecords: s.storage.RecordBytes,
		ActionRate: s.storage.ActionsPerMinute, ByteRate: s.storage.BytesPerMinute,
		Message: preview, LockQueue: lockQueue,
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
	return s.allocateTurn(ctx, s.queries, sender, turnOverhead, message, false)
}
