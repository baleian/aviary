package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"aviary/supervisor/internal/store/internal/db"
)

// TurnItem is one item at its original, one-based position in the turn.
type TurnItem struct {
	Seq  int
	Item json.RawMessage
	// MessageID is the runner's JSON message_id, empty when omitted.
	// It determines whether a later delta continues this item.
	MessageID string
}

// TurnCheckpoint identifies a committed version of a turn's record.
// Both positions count runner events. Only some produce turn output.
type TurnCheckpoint struct {
	turnID   uuid.UUID
	revision int64
	count    int

	WriterID      uuid.UUID
	RecordedSeq   uint64
	LastOutputSeq uint64
}

// TurnRecord holds the items and requests at one checkpoint.
type TurnRecord struct {
	Checkpoint TurnCheckpoint
	Items      []TurnItem
	Requests   []TurnRequest
}

// ReadTurnCheckpoint reads the position, items and requests from the same snapshot.
func (s *Store) ReadTurnCheckpoint(ctx context.Context, turnID uuid.UUID) (TurnRecord, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return TurnRecord{}, err
	}
	defer tx.Rollback(ctx)
	queries := s.queries.WithTx(tx)
	row, err := queries.GetTurnCheckpoint(ctx, turnID)
	if errors.Is(err, pgx.ErrNoRows) {
		return TurnRecord{}, ErrNotFound
	}
	if err != nil {
		return TurnRecord{}, err
	}
	rows, err := queries.ListCheckpointItems(ctx, turnID)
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
	checkpoint := TurnCheckpoint{
		turnID: turnID, revision: row.RecordRevision, count: len(rows),
		RecordedSeq: uint64(row.RecordedSeq), LastOutputSeq: uint64(row.LastOutputSeq),
	}
	if row.WriterID != nil {
		checkpoint.WriterID = *row.WriterID
	}
	items := make([]TurnItem, len(rows))
	for i, row := range rows {
		items[i] = TurnItem{Seq: int(row.Seq), Item: row.Item, MessageID: row.MessageID}
	}
	asked, err := requestsFrom(requests)
	if err != nil {
		return TurnRecord{}, err
	}
	return TurnRecord{Checkpoint: checkpoint, Items: items, Requests: asked}, nil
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

// RequestStop closes the execution's access to credentials while retaining
// its place in the session until the target is confirmed stopped.
func (s *Store) RequestStop(ctx context.Context, from TurnCheckpoint, failure Failure) (TurnCheckpoint, error) {
	return from.advanced(s.queries.RequestStop(ctx, db.RequestStopParams{
		ID: from.turnID, Writer: from.WriterID, Revision: from.revision, Reason: failure.Reason, Message: failure.Message,
	}))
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
func (s *Store) SaveTurnCheckpoint(ctx context.Context, writer uuid.UUID, from TurnCheckpoint, through, lastOutput uint64, changes []TurnItem) (TurnCheckpoint, error) {
	return saveTurnCheckpoint(ctx, s.queries, writer, from, through, lastOutput, changes)
}

func saveTurnCheckpoint(ctx context.Context, queries *db.Queries, writer uuid.UUID, from TurnCheckpoint, through, lastOutput uint64, changes []TurnItem) (TurnCheckpoint, error) {
	if writer == uuid.Nil || writer != from.WriterID {
		return TurnCheckpoint{}, ErrChanged
	}
	if through <= from.RecordedSeq || through > math.MaxInt64 || lastOutput > through ||
		(lastOutput != from.LastOutputSeq && lastOutput <= from.RecordedSeq) {
		return TurnCheckpoint{}, errors.New("invalid turn checkpoint position")
	}
	params := db.SaveTurnCheckpointParams{
		ID: from.turnID, Writer: writer, Revision: from.revision, PreviousSeq: int64(from.RecordedSeq),
		Through: int64(through), LastOutput: int64(lastOutput),
		Seqs: make([]int32, len(changes)), Items: make([][]byte, len(changes)), MessageIds: make([]string, len(changes)),
	}
	// Edits can skip old positions. New items must extend the record without gaps.
	var previous int
	for i, change := range changes {
		if change.Seq <= previous || change.Seq > from.count+1 || change.Seq > math.MaxInt32 {
			return TurnCheckpoint{}, fmt.Errorf("invalid turn item position %d", change.Seq)
		}
		previous = change.Seq
		from.count = max(from.count, change.Seq)
		params.Seqs[i], params.Items[i], params.MessageIds[i] = int32(change.Seq), change.Item, change.MessageID
	}
	from.RecordedSeq, from.LastOutputSeq = through, lastOutput
	return from.advanced(queries.SaveTurnCheckpoint(ctx, params))
}
