package store

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"aviary/supervisor/internal/store/internal/db"
	"aviary/supervisor/internal/turnrecord"
)

// StartTurnRecord commits the first started event and its prefix. On a
// lost reply, ReadTurnCheckpoint returns both readiness and the position.
func (s *Store) StartTurnRecord(ctx context.Context, writer uuid.UUID, from TurnCheckpoint, progress TurnProgress, remembered *Remembered) (TurnCheckpoint, time.Duration, error) {
	next, items, err := from.prepare(writer, &progress)
	if err != nil {
		return TurnCheckpoint{}, 0, err
	}
	turn, err := s.startTurn(ctx, db.StartTurnParams{
		TurnID: from.turnID, Writer: writer, Revision: &from.revision, PreviousSeq: int64(from.RecordedSeq),
		Through: int64(next.RecordedSeq), LastOutput: int64(next.LastOutputSeq), Digest: next.Digest[:],
	}, items, remembered)
	if err != nil {
		return TurnCheckpoint{}, 0, err
	}
	next.revision = turn.RecordRevision
	return next, seconds(turn.Startup), nil
}

func (s *Store) startTurn(ctx context.Context, params db.StartTurnParams, items db.UpsertTurnItemsParams, remembered *Remembered) (db.StartTurnRow, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return db.StartTurnRow{}, err
	}
	defer tx.Rollback(ctx)
	q := s.queries.WithTx(tx)
	turn, err := q.StartTurn(ctx, params)
	if errors.Is(err, pgx.ErrNoRows) {
		return db.StartTurnRow{}, ErrChanged
	}
	if err != nil {
		return db.StartTurnRow{}, err
	}
	if len(items.Seqs) != 0 {
		if err := q.UpsertTurnItems(ctx, items); err != nil {
			return db.StartTurnRow{}, err
		}
	}
	if err := forget(ctx, q, turn, remembered); err != nil {
		return db.StartTurnRow{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return db.StartTurnRow{}, err
	}
	return turn, nil
}

// TurnResolution is a runner confirmation or cancellation in the final batch.
type TurnResolution struct {
	Seq     uint64
	Request turnrecord.Request
}

// FinishTurnRecord commits the remaining changes and the outcome together.
// Pass nil progress to end at the last checkpoint, e.g. after losing a
// runner. Unconfirmed answers remain unconfirmed and cannot be delivered.
func (s *Store) FinishTurnRecord(ctx context.Context, writer uuid.UUID, from TurnCheckpoint, progress *TurnProgress, outcome Outcome, resolutions ...TurnResolution) (Turn, error) {
	next, items, err := from.prepare(writer, progress)
	if err != nil {
		return Turn{}, err
	}
	params := endParams(from.turnID, writer, outcome)
	params.Revision, params.PreviousSeq = &from.revision, int64(from.RecordedSeq)
	params.Through, params.LastOutput = int64(next.RecordedSeq), int64(next.LastOutputSeq)
	if next.RecordedSeq != 0 {
		params.Digest = next.Digest[:]
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Turn{}, err
	}
	defer tx.Rollback(ctx)
	q := s.queries.WithTx(tx)
	row, err := q.EndTurn(ctx, params)
	if errors.Is(err, pgx.ErrNoRows) {
		return Turn{}, ErrChanged
	}
	if err != nil {
		return Turn{}, err
	}
	if len(items.Seqs) != 0 {
		if err := q.UpsertTurnItems(ctx, items); err != nil {
			return Turn{}, err
		}
	}
	previous := from.RecordedSeq
	for _, r := range resolutions {
		if !r.Request.Resolved || r.Seq <= previous || r.Seq > next.LastOutputSeq {
			return Turn{}, errors.New("invalid final request resolution")
		}
		if err := saveRequest(ctx, q, next, r.Seq, r.Request); err != nil {
			return Turn{}, err
		}
		previous = r.Seq
	}
	if err := tx.Commit(ctx); err != nil {
		return Turn{}, err
	}
	return turnFrom(row), nil
}
