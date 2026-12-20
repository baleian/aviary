package store

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"aviary/supervisor/internal/store/internal/db"
	"aviary/supervisor/internal/turnrecord"
)

// TurnCheckpoint identifies a committed version of a turn's record.
// Both positions count runner events. Only some produce turn output.
type TurnCheckpoint struct {
	turnID   uuid.UUID
	revision int64
	count    int
	tail     turnrecord.Tail

	WriterID      uuid.UUID
	RecordedSeq   uint64
	LastOutputSeq uint64
	Digest        [32]byte
}

// TurnSnapshot holds the outcome, position and requests at one checkpoint.
type TurnSnapshot struct {
	Clock      TurnClock
	Turn       Turn
	Checkpoint TurnCheckpoint
	Requests   []turnrecord.Request
}

type TurnRecord struct {
	TurnSnapshot
	Items []turnrecord.Item
}

// ReadTurnCheckpoint reads a consistent snapshot including the public items.
func (s *Store) ReadTurnCheckpoint(ctx context.Context, turnID uuid.UUID) (TurnRecord, error) {
	return s.readCheckpoint(ctx, turnID, nil)
}

// RestoreTurn rebuilds a writer directly from the same rows, without
// encoding full messages only to decode them again.
func (s *Store) RestoreTurn(ctx context.Context, turnID uuid.UUID) (TurnSnapshot, *turnrecord.Record, error) {
	builder := turnrecord.NewRestorer()
	saved, err := s.readCheckpoint(ctx, turnID, builder)
	if err != nil {
		return TurnSnapshot{}, nil, err
	}
	record, err := builder.Finish(saved.Requests)
	if err != nil {
		return TurnSnapshot{}, nil, fmt.Errorf("%w: restore turn: %w", turnrecord.ErrConflict, err)
	}
	return saved.TurnSnapshot, record, nil
}

func (s *Store) readCheckpoint(ctx context.Context, turnID uuid.UUID, builder *turnrecord.Restorer) (TurnRecord, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return TurnRecord{}, err
	}
	defer tx.Rollback(ctx)
	queries := s.queries.WithTx(tx)
	current, err := queries.GetTurn(ctx, turnID)
	if errors.Is(err, pgx.ErrNoRows) {
		return TurnRecord{}, ErrNotFound
	}
	if err != nil {
		return TurnRecord{}, err
	}
	row := current.Turn
	if builder != nil && row.EndedAt != nil {
		return TurnRecord{}, ErrTurnEnded
	}
	var items []turnrecord.Item
	count := 0
	var last turnrecord.Item
	err = readItems(ctx, tx, []uuid.UUID{turnID}, func(_ uuid.UUID, parts []turnrecord.Item) error {
		count++
		if builder != nil {
			if err := builder.Append(parts); err != nil {
				return fmt.Errorf("%w: restore item: %w", turnrecord.ErrConflict, err)
			}
			return nil
		}
		last = parts[len(parts)-1]
		item, err := turnrecord.Join(parts)
		if err != nil {
			return err
		}
		items = append(items, item)
		return nil
	})
	if err != nil {
		return TurnRecord{}, err
	}
	requests, err := queries.ListCheckpointRequests(ctx, turnID)
	if err != nil {
		return TurnRecord{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return TurnRecord{}, err
	}
	var tail turnrecord.Tail
	if builder != nil {
		tail = builder.Tail()
	} else if count > 0 {
		tail, err = turnrecord.TailOf(last)
		if err != nil {
			return TurnRecord{}, fmt.Errorf("%w: invalid last item: %w", turnrecord.ErrConflict, err)
		}
	}
	asked, err := requestsFrom(requests)
	if err != nil {
		return TurnRecord{}, err
	}
	cp := checkpointOf(row, count, tail)
	snapshot := TurnSnapshot{Clock: clockOf(row), Turn: turnFromAt(row, current.ObservedAt), Checkpoint: cp, Requests: asked}
	return TurnRecord{TurnSnapshot: snapshot, Items: items}, nil
}

func checkpointOf(row db.Turn, count int, tail turnrecord.Tail) TurnCheckpoint {
	c := TurnCheckpoint{
		turnID: row.ID, revision: row.RecordRevision, count: count, tail: tail,
		RecordedSeq: uint64(row.RecordedSeq), LastOutputSeq: uint64(row.LastOutputSeq),
	}
	copy(c.Digest[:], row.RecordDigest)
	if row.WriterID != nil {
		c.WriterID = *row.WriterID
	}
	return c
}

func optionalWriter(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}

// ClaimTurnWriter binds the turn to a follower's lease ID. The follower
// must renew its lease after reading the checkpoint, also on each retry.
func (s *Store) ClaimTurnWriter(ctx context.Context, from TurnCheckpoint, writer uuid.UUID) (TurnCheckpoint, error) {
	if writer == uuid.Nil {
		return TurnCheckpoint{}, errors.New("missing turn writer")
	}
	params := db.ClaimTurnWriterParams{
		ID: from.turnID, Revision: from.revision, Writer: writer, PreviousWriter: optionalWriter(from.WriterID),
	}
	from.WriterID = writer
	return from.advanced(s.queries.ClaimTurnWriter(ctx, params))
}

// Revision is the Runner's control sequence when captured at writer claim.
func (c TurnCheckpoint) Revision() int64 { return c.revision }

// Grant names the reservation and the actor on which it was prepared.
type Grant struct {
	SessionID, ExecutionID uuid.UUID
	Sandbox, SandboxUID    string
}

func (s *Store) GrantTurn(ctx context.Context, writer uuid.UUID, from TurnCheckpoint, grant Grant, limit time.Duration) (TurnCheckpoint, error) {
	if writer == uuid.Nil || writer != from.WriterID || grant.ExecutionID == uuid.Nil || from.RecordedSeq != 0 {
		return TurnCheckpoint{}, ErrChanged
	}
	return from.advanced(s.queries.GrantTurn(ctx, db.GrantTurnParams{
		ID: from.turnID, Writer: writer, Revision: from.revision, Seconds: limit.Seconds(),
		SessionID: grant.SessionID, Name: grant.Sandbox, Uid: grant.SandboxUID, Execution: grant.ExecutionID,
	}))
}

// CanActivate checks the exact successor of the pre-grant checkpoint. Only
// the caller that has yet to send Activate can use this after a lost reply.
func (s *Store) CanActivate(ctx context.Context, from TurnCheckpoint, grant Grant, limit time.Duration) (bool, error) {
	return s.queries.CanActivate(ctx, db.CanActivateParams{
		ID: from.turnID, Writer: from.WriterID, Revision: from.revision + 1, Seconds: limit.Seconds(),
		SessionID: grant.SessionID, Name: grant.Sandbox, Uid: grant.SandboxUID, Execution: grant.ExecutionID,
	})
}

func (s *Store) EndedExecution(ctx context.Context, session, turn uuid.UUID, seq int32, execution uuid.UUID, prepared bool) (bool, error) {
	return s.queries.EndedExecution(ctx, db.EndedExecutionParams{ID: turn, SessionID: session, Seq: seq, Execution: execution, Prepared: prepared})
}

func (from TurnCheckpoint) advanced(revision int64, err error) (TurnCheckpoint, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return TurnCheckpoint{}, ErrChanged
	}
	if err != nil {
		return TurnCheckpoint{}, err
	}
	from.revision = revision
	return from, nil
}

// SaveTurnCheckpoint commits the changes through a runner event. ErrChanged
// means the writer no longer owns this version of the running turn.
func (s *Store) SaveTurnCheckpoint(ctx context.Context, writer uuid.UUID, from TurnCheckpoint, progress TurnProgress) (TurnCheckpoint, error) {
	return saveTurnCheckpoint(ctx, s.queries, writer, from, progress, "")
}

func saveTurnCheckpoint(ctx context.Context, queries *db.Queries, writer uuid.UUID, from TurnCheckpoint, progress TurnProgress, resolving string) (TurnCheckpoint, error) {
	next, items, err := from.prepare(writer, &progress)
	if err != nil {
		return TurnCheckpoint{}, err
	}
	return next.advanced(queries.SaveTurnCheckpoint(ctx, db.SaveTurnCheckpointParams{
		ID: from.turnID, Writer: writer, Revision: from.revision, PreviousSeq: int64(from.RecordedSeq),
		Through: int64(next.RecordedSeq), LastOutput: int64(next.LastOutputSeq), Digest: next.Digest[:],
		RecoveryDeadline: progress.RecoveryDeadline, Resolving: resolving,
		Seqs: items.Seqs, Items: items.Items, MessageIds: items.MessageIds,
		PartSeq: items.PartSeq, StartAt: items.StartAt, Body: items.Body,
	}))
}

// TurnProgress covers the runner events after a checkpoint, including
// edits to earlier items. Digest covers all runner events up to this position,
// including session-only events that leave LastOutput unchanged.
type TurnProgress struct {
	Through, LastOutput uint64
	Digest              [32]byte
	Items               []turnrecord.Item
	// RecoveryDeadline bounds outstanding replay or delivery when a wait opens.
	RecoveryDeadline *time.Time
}

func (from TurnCheckpoint) prepare(writer uuid.UUID, progress *TurnProgress) (TurnCheckpoint, db.UpsertTurnItemsParams, error) {
	var items db.UpsertTurnItemsParams
	if writer == uuid.Nil || writer != from.WriterID {
		return TurnCheckpoint{}, items, ErrChanged
	}
	if progress == nil {
		return from, items, nil
	}
	through, lastOutput := progress.Through, progress.LastOutput
	if through <= from.RecordedSeq || through > math.MaxInt64 || lastOutput > through ||
		(lastOutput != from.LastOutputSeq && lastOutput <= from.RecordedSeq) {
		return TurnCheckpoint{}, items, errors.New("invalid turn checkpoint position")
	}
	n := len(progress.Items)
	items = db.UpsertTurnItemsParams{
		TurnID: from.turnID, Seqs: make([]int32, 0, n), Items: make([][]byte, 0, n), MessageIds: make([]string, 0, n),
	}
	// Edits can skip old positions. New items must extend the record without gaps.
	var previous int
	for i, change := range progress.Items {
		if change.Seq <= previous || change.Seq > from.count+1 || change.Seq > math.MaxInt32 {
			return TurnCheckpoint{}, items, fmt.Errorf("invalid turn item position %d", change.Seq)
		}
		previous = change.Seq
		var err error
		if change.StartAt != 0 {
			if change.Seq != from.count {
				return TurnCheckpoint{}, items, fmt.Errorf("invalid continuation at item %d", change.Seq)
			}
			change, from.tail, err = from.tail.Append(change)
		} else if i == n-1 && change.Seq >= from.count {
			from.tail, err = turnrecord.TailOf(change)
		}
		if err != nil {
			return TurnCheckpoint{}, items, err
		}
		if change.StartAt != 0 {
			items.PartSeq, items.StartAt, items.Body = int32(change.Seq), change.StartAt, change.Item
			continue
		}
		from.count = max(from.count, change.Seq)
		items.Seqs = append(items.Seqs, int32(change.Seq))
		items.Items = append(items.Items, change.Item)
		items.MessageIds = append(items.MessageIds, change.MessageID)
	}
	from.RecordedSeq, from.LastOutputSeq, from.Digest = through, lastOutput, progress.Digest
	return from, items, nil
}
