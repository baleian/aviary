package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/store/internal/db"
	"aviary/supervisor/internal/turnrecord"
)

// TurnCheckpoint identifies a committed version of a turn's record.
// Both positions count runner events. Only some produce turn output.
type TurnCheckpoint struct {
	turnID   uuid.UUID
	revision int64
	count    int
	prefix   prefix

	WriterID       uuid.UUID
	RecordedSeq    uint64
	GeneratedBytes int64
	LastOutputSeq  uint64
	Digest         [32]byte
}

// TurnSnapshot holds the outcome, position and requests at one checkpoint.
type TurnSnapshot struct {
	Clock      TurnClock
	Turn       Turn
	Checkpoint TurnCheckpoint
	Requests   []turnrecord.Request
}

// RestoreTurn rebuilds a writer from a single verified database snapshot.
func (s *Store) RestoreTurn(ctx context.Context, turnID uuid.UUID) (TurnSnapshot, *turnrecord.Record, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return TurnSnapshot{}, nil, err
	}
	defer tx.Rollback(ctx)
	queries := s.queries.WithTx(tx)
	current, err := queries.GetTurn(ctx, turnID)
	if errors.Is(err, pgx.ErrNoRows) {
		return TurnSnapshot{}, nil, ErrNotFound
	}
	if err != nil {
		return TurnSnapshot{}, nil, err
	}
	row := current.Turn
	builder := turnrecord.NewRestorer()
	cp := checkpointOf(row, 0, prefix{})
	err = readItems(ctx, tx, []uuid.UUID{turnID}, 0, func(saved storedItem) error {
		cp.count, cp.prefix = saved.seq, saved.prefix
		if err := builder.AppendFields(saved.seq, saved.messageID, saved.header, saved.fields); err != nil {
			return fmt.Errorf("%w: restore item: %w", turnrecord.ErrConflict, err)
		}
		return nil
	})
	if err != nil {
		return TurnSnapshot{}, nil, err
	}
	requests, err := queries.ListCheckpointRequests(ctx, turnID)
	if err != nil {
		return TurnSnapshot{}, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return TurnSnapshot{}, nil, err
	}
	asked, err := requestsFrom(requests)
	if err != nil {
		return TurnSnapshot{}, nil, err
	}
	record, err := builder.Finish(asked)
	if err != nil {
		return TurnSnapshot{}, nil, fmt.Errorf("%w: restore turn: %w", turnrecord.ErrConflict, err)
	}
	snapshot := TurnSnapshot{Clock: clockOf(row), Turn: turnFromAt(row, current.ObservedAt), Checkpoint: cp, Requests: asked}
	return snapshot, record, nil
}

func checkpointOf(row db.Turn, count int, p prefix) TurnCheckpoint {
	c := TurnCheckpoint{
		turnID: row.ID, revision: row.RecordRevision, count: count, prefix: p,
		RecordedSeq: uint64(row.RecordedSeq), GeneratedBytes: row.GeneratedBytes, LastOutputSeq: uint64(row.LastOutputSeq),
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
	return writeCheckpoint(ctx, queries, from, next, progress, items, resolving)
}

// ToolPatch projects the fields changed by one checkpoint.
type ToolPatch struct {
	Data     json.RawMessage
	Excerpts []v1.Excerpt
}

// SaveToolCheckpoint returns only the requested patches, from the same
// manifests that pin their generations. Identical reports have no patch.
func (s *Store) SaveToolCheckpoint(ctx context.Context, writer uuid.UUID, from TurnCheckpoint, progress TurnProgress, wanted []int) (TurnCheckpoint, []ToolPatch, error) {
	next, items, err := from.prepare(writer, &progress)
	if err != nil {
		return TurnCheckpoint{}, nil, err
	}
	patches := make([]ToolPatch, len(wanted))
	for n, item := range wanted {
		i, ok := slices.BinarySearch(items.Seqs, int32(item))
		if !ok {
			continue
		}
		var card Card
		card.ID = from.turnID
		if err := card.append(item, "", items.Items[i], items.Manifests[i]); err != nil {
			return TurnCheckpoint{}, nil, err
		}
		patches[n] = ToolPatch{Data: card.Items[0].Item, Excerpts: card.Excerpts}
	}
	saved, err := writeCheckpoint(ctx, s.queries, from, next, progress, items, "")
	if err != nil {
		return TurnCheckpoint{}, nil, err
	}
	return saved, patches, nil
}

func writeCheckpoint(ctx context.Context, queries *db.Queries, from, next TurnCheckpoint, progress TurnProgress, items db.UpsertTurnItemsParams, resolving string) (TurnCheckpoint, error) {
	return next.advanced(queries.SaveTurnCheckpoint(ctx, db.SaveTurnCheckpointParams{
		ID: from.turnID, Writer: from.WriterID, Revision: from.revision, PreviousSeq: int64(from.RecordedSeq),
		Through: int64(next.RecordedSeq), GeneratedBytes: next.GeneratedBytes,
		LastOutput: int64(next.LastOutputSeq), Digest: next.Digest[:],
		RecoveryDeadline: progress.RecoveryDeadline, Resolving: resolving, RunnerStopping: progress.RunnerStopping,
		Seqs: items.Seqs, Items: items.Items, MessageIds: items.MessageIds,
		Manifests: items.Manifests, Patches: items.Patches,
		Owners: items.Owners, Names: items.Names, Generations: items.Generations,
		Offsets: items.Offsets, Bodies: items.Bodies, Digests: items.Digests,
	}))
}

// TurnProgress covers the runner events after a checkpoint, including
// edits to earlier items. Digest and GeneratedBytes are cumulative and
// include events that leave LastOutput unchanged.
type TurnProgress struct {
	SessionStream       *SessionPosition
	Through, LastOutput uint64
	GeneratedBytes      int64
	Digest              [32]byte
	Items               []turnrecord.Change
	// RecoveryDeadline bounds session catch-up at startup or outstanding work when a wait opens.
	RecoveryDeadline *time.Time
	RunnerStopping   bool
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
	if through <= from.RecordedSeq || through > math.MaxInt64 || progress.GeneratedBytes <= from.GeneratedBytes ||
		lastOutput > through || (lastOutput != from.LastOutputSeq && lastOutput <= from.RecordedSeq) {
		return TurnCheckpoint{}, items, errors.New("invalid turn checkpoint position")
	}
	n := len(progress.Items)
	items = db.UpsertTurnItemsParams{
		TurnID: from.turnID, Seqs: make([]int32, 0, n), Items: make([][]byte, 0, n), MessageIds: make([]string, 0, n),
	}
	// Edits can skip old positions. New items must extend the record without gaps.
	var previous int
	for _, change := range progress.Items {
		if change.Seq <= previous || change.Seq > from.count+1 || change.Seq > math.MaxInt32 {
			return TurnCheckpoint{}, items, fmt.Errorf("invalid turn item position %d", change.Seq)
		}
		previous = change.Seq
		if err := from.addItem(&items, change); err != nil {
			return TurnCheckpoint{}, items, err
		}
	}
	from.GeneratedBytes = progress.GeneratedBytes
	from.RecordedSeq, from.LastOutputSeq, from.Digest = through, lastOutput, progress.Digest
	return from, items, nil
}
