package store

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"aviary/supervisor/internal/store/internal/db"
)

// StartTurnRecord commits the first started event and its prefix. On a
// lost reply, RestoreTurn returns both readiness and the position.
func (s *Store) StartTurnRecord(ctx context.Context, writer uuid.UUID, from TurnCheckpoint, progress TurnProgress, remembered *Remembered) (TurnCheckpoint, time.Duration, error) {
	next, items, err := from.prepare(writer, &progress)
	if err != nil {
		return TurnCheckpoint{}, 0, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return TurnCheckpoint{}, 0, err
	}
	defer tx.Rollback(ctx)
	q := s.queries.WithTx(tx)
	turn, err := q.StartTurn(ctx, db.StartTurnParams{
		TurnID: from.turnID, Writer: writer, Revision: from.revision, PreviousSeq: int64(from.RecordedSeq),
		Through: int64(next.RecordedSeq), GeneratedBytes: next.GeneratedBytes,
		LastOutput: int64(next.LastOutputSeq), Digest: next.Digest[:],
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return TurnCheckpoint{}, 0, ErrChanged
	}
	if err != nil {
		return TurnCheckpoint{}, 0, err
	}
	if len(items.Seqs)+len(items.Names) != 0 {
		if err := q.UpsertTurnItems(ctx, items); err != nil {
			return TurnCheckpoint{}, 0, saveError(err)
		}
	}
	if progress.SessionStream != nil {
		if err := startReceiver(ctx, tx, turn.SessionID, from.turnID, *progress.SessionStream, progress.RecoveryDeadline); err != nil {
			return TurnCheckpoint{}, 0, err
		}
	}
	if err := forget(ctx, q, turn, remembered); err != nil {
		return TurnCheckpoint{}, 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return TurnCheckpoint{}, 0, err
	}
	next.revision = turn.RecordRevision
	return next, seconds(turn.Startup), nil
}

// FinishTurnRecord commits the terminal event and remaining items with the
// outcome. Without a terminal event, pass nil to end at the last checkpoint.
// Only SaveTurnRequest can confirm a pending answer.
func (s *Store) FinishTurnRecord(ctx context.Context, writer uuid.UUID, from TurnCheckpoint, progress *TurnProgress, outcome Outcome) (Turn, error) {
	next, items, err := from.prepare(writer, progress)
	if err != nil {
		return Turn{}, err
	}
	if progress != nil && progress.SessionStream != nil {
		if err := s.checkSessionPosition(ctx, from.turnID, *progress.SessionStream); err != nil {
			return Turn{}, err
		}
	}
	params := endParams(from.turnID, writer, outcome)
	params.Revision, params.PreviousSeq = from.revision, int64(from.RecordedSeq)
	params.GeneratedBytes = next.GeneratedBytes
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
	if len(items.Seqs)+len(items.Names) != 0 {
		if err := q.UpsertTurnItems(ctx, items); err != nil {
			return Turn{}, saveError(err)
		}
	}
	if row.Stopping && row.Turn.StatusChangedAt.Before(row.ControlDeadline.Truncate(time.Millisecond)) {
		at, err := q.FinishStopStatus(ctx, db.FinishStopStatusParams{ID: row.Turn.ID, Deadline: *row.ControlDeadline})
		if err == nil {
			row.Turn.StatusChangedAt = at
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return Turn{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return Turn{}, err
	}
	return turnFrom(row.Turn), nil
}
