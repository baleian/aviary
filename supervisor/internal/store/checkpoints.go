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
	"github.com/jackc/pgx/v5/pgconn"

	"aviary/supervisor/internal/store/internal/db"
	"aviary/supervisor/internal/turnrecord"
)

// TurnCheckpoint identifies a committed version of a turn's record.
// Both positions count runner events. Only some produce turn output.
type TurnCheckpoint struct {
	turnID   uuid.UUID
	revision int64
	count    int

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

// RestoreTurn rebuilds a writer from a single database snapshot. The record
// has what the writer needs to go on, and not the bodies that are saved.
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
	cp := checkpointOf(row, 0)
	var drawn []turnrecord.Item
	add := func(item turnrecord.Item) error {
		if err := builder.Append(item); err != nil {
			return fmt.Errorf("%w: restore item: %w", turnrecord.ErrConflict, err)
		}
		return nil
	}
	if err := readItems(ctx, tx, []uuid.UUID{turnID}, func(_ uuid.UUID, item turnrecord.Item) error {
		cp.count = item.Seq
		// A long drawing takes a read of its own, once these rows are read.
		if len(drawn) > 0 || item.IsSurface() && item.Bodies != nil {
			drawn = append(drawn, item)
			return nil
		}
		return add(item)
	}); err != nil {
		return TurnSnapshot{}, nil, err
	}
	for _, item := range drawn {
		if item.IsSurface() {
			if item, err = whole(ctx, tx, turnID, item); err != nil {
				return TurnSnapshot{}, nil, err
			}
		}
		if err := add(item); err != nil {
			return TurnSnapshot{}, nil, err
		}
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

func checkpointOf(row db.Turn, count int) TurnCheckpoint {
	c := TurnCheckpoint{
		turnID: row.ID, revision: row.RecordRevision, count: count,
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

func (from TurnCheckpoint) advanced(revision int64, err error) (TurnCheckpoint, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return TurnCheckpoint{}, ErrChanged
	}
	if err != nil {
		return TurnCheckpoint{}, saveError(err)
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

func writeCheckpoint(ctx context.Context, queries *db.Queries, from, next TurnCheckpoint, progress TurnProgress, items db.UpsertTurnItemsParams, resolving string) (TurnCheckpoint, error) {
	return next.advanced(queries.SaveTurnCheckpoint(ctx, db.SaveTurnCheckpointParams{
		ID: from.turnID, Writer: from.WriterID, Revision: from.revision, PreviousSeq: int64(from.RecordedSeq),
		Through: int64(next.RecordedSeq), GeneratedBytes: next.GeneratedBytes,
		LastOutput: int64(next.LastOutputSeq), Digest: next.Digest[:],
		RecoveryDeadline: progress.RecoveryDeadline, Resolving: resolving, RunnerStopping: progress.RunnerStopping,
		Seqs: items.Seqs, Items: items.Items, MessageIds: items.MessageIds, Fields: items.Fields, Patches: items.Patches,
		Names: items.Names, Offsets: items.Offsets, Bodies: items.Bodies, Digests: items.Digests,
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
	// Bodies are the pieces that the runner sent. An item of this progress or
	// of a later one names them.
	Bodies []turnrecord.Body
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
	items.TurnID = from.turnID
	var added segments
	added.add(progress.Bodies...)
	// Edits can skip old positions. New items must extend the record without gaps.
	var previous int
	for _, change := range progress.Items {
		if change.Seq <= previous || change.Seq > max(from.count, previous)+1 || change.Seq > math.MaxInt32 {
			return TurnCheckpoint{}, items, fmt.Errorf("invalid turn item position %d", change.Seq)
		}
		previous = change.Seq
		if err := addItem(&items, change); err != nil {
			return TurnCheckpoint{}, items, err
		}
		added.add(change.Bodies...)
	}
	added.to(&items)
	from.count = max(from.count, previous)
	from.GeneratedBytes = progress.GeneratedBytes
	from.RecordedSeq, from.LastOutputSeq, from.Digest = through, lastOutput, progress.Digest
	return from, items, nil
}

func addItem(items *db.UpsertTurnItemsParams, change turnrecord.Change) error {
	fields, err := json.Marshal(change.Fields)
	if err != nil {
		return fmt.Errorf("turn fields: %w", err)
	}
	if change.Partial {
		items.Patches = append(items.Patches, int32(change.Seq))
	}
	items.Seqs = append(items.Seqs, int32(change.Seq))
	items.Items = append(items.Items, change.Header)
	items.MessageIds = append(items.MessageIds, change.MessageID)
	items.Fields = append(items.Fields, fields)
	return nil
}

// saveError tells bodies that cannot belong to the turn, such as a piece that
// comes twice, from a failure of the database, after which a save can be
// repeated.
func saveError(err error) error {
	const wrong, repeated = "22000", "23505"
	var failure *pgconn.PgError
	if errors.As(err, &failure) && (failure.Code == wrong || failure.Code == repeated && failure.TableName == "turn_bodies") {
		return fmt.Errorf("%w: %w", turnrecord.ErrConflict, err)
	}
	return err
}

func (s segments) to(items *db.UpsertTurnItemsParams) {
	items.Names, items.Offsets, items.Bodies, items.Digests = s.names, s.offsets, s.bodies, s.digests
}

// readItems reads the items of the turns in the order in which they began.
func readItems(ctx context.Context, conn db.DBTX, ids []uuid.UUID, consume func(turn uuid.UUID, item turnrecord.Item) error) error {
	rows, err := conn.Query(ctx, `select turn_id, seq, message_id, item, fields from turn_items
		where turn_id = any($1::uuid[]) order by turn_id, seq`, ids)
	if err != nil {
		return err
	}
	var turn, last uuid.UUID
	var seq, previous int
	var messageID string
	var header, fields []byte
	_, err = pgx.ForEachRow(rows, []any{&turn, &seq, &messageID, &header, &fields}, func() error {
		if turn != last {
			last, previous = turn, 0
		}
		if previous++; seq != previous {
			return turnrecord.ErrConflict
		}
		item, err := itemFrom(seq, messageID, header, fields)
		if err != nil {
			return err
		}
		return consume(turn, item)
	})
	return err
}

func itemFrom(seq int, messageID string, header, fields []byte) (turnrecord.Item, error) {
	var values map[string]turnrecord.Value
	if err := json.Unmarshal(fields, &values); err != nil {
		return turnrecord.Item{}, fmt.Errorf("%w: %w", turnrecord.ErrConflict, err)
	}
	return turnrecord.Assemble(seq, messageID, header, values)
}

// whole returns the item with all of its values, which take the place of the
// bodies.
func whole(ctx context.Context, conn db.DBTX, turn uuid.UUID, item turnrecord.Item) (turnrecord.Item, error) {
	return item.Whole(func(id string, end int64) ([]byte, error) {
		return turnBodies.read(ctx, conn, id, 0, end, turn)
	})
}
