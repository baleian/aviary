package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"aviary/supervisor/internal/store/internal/db"
)

// TurnClock uses the original dispatch and cancellation times across writer
// changes. Waited counts closed intervals only. The open one starts at Waiting.
type TurnClock struct {
	Dispatched         time.Time
	Started            bool
	Waited             time.Duration
	Waiting, Cancelled *time.Time
	Deadline           *time.Time
	StopControlSeq     int64
}

func clockOf(row db.Turn) TurnClock {
	c := TurnClock{Started: row.StartedAt != nil, Waited: seconds(row.Waited), Waiting: row.WaitingSince,
		Cancelled: row.CancelRequestedAt, Deadline: row.ControlDeadline}
	if row.DispatchedAt != nil {
		c.Dispatched = *row.DispatchedAt
	}
	if row.StopControlSeq != nil {
		c.StopControlSeq = *row.StopControlSeq
	}
	return c
}

func (s *Store) TurnClock(ctx context.Context, turnID, writer uuid.UUID) (TurnClock, error) {
	row, err := s.queries.GetTurn(ctx, turnID)
	if errors.Is(err, pgx.ErrNoRows) {
		return TurnClock{}, ErrNotFound
	}
	if err != nil {
		return TurnClock{}, err
	}
	if row.EndedAt != nil || row.WriterID == nil || *row.WriterID != writer {
		return TurnClock{}, ErrChanged
	}
	return clockOf(row), nil
}

// SetRecoveryDeadline starts a bounded recovery or clears it after progress.
func (s *Store) SetRecoveryDeadline(ctx context.Context, from TurnCheckpoint, deadline *time.Time) (TurnCheckpoint, error) {
	return from.advanced(s.queries.SetRecoveryDeadline(ctx, db.SetRecoveryDeadlineParams{
		ID: from.turnID, Writer: from.WriterID, Revision: from.revision, Deadline: deadline,
	}))
}

type StopDecision struct {
	Failure    Failure
	Deadline   time.Time
	ControlSeq int64
}

// RequestStop blocks access to credentials and retains the session slot.
// The target remains available for inspection after confirmation times out.
func (s *Store) RequestStop(ctx context.Context, from TurnCheckpoint, stop StopDecision) (TurnCheckpoint, error) {
	return from.advanced(s.queries.RequestStop(ctx, db.RequestStopParams{
		ID: from.turnID, Writer: from.WriterID, Revision: from.revision,
		Reason: stop.Failure.Reason, Message: strings.ReplaceAll(stop.Failure.Message, "\x00", ""), Data: withoutNUL(stop.Failure.Data),
		ControlSeq: stop.ControlSeq, Deadline: stop.Deadline,
	}))
}

func (s *Store) QuarantineTurn(ctx context.Context, from TurnCheckpoint) error {
	n, err := s.queries.QuarantineTurn(ctx, db.QuarantineTurnParams{ID: from.turnID, Writer: from.WriterID, Revision: from.revision})
	if err == nil && n == 0 {
		return ErrChanged
	}
	return err
}

func (s *Store) SessionStopping(ctx context.Context, session uuid.UUID) (bool, error) {
	return s.queries.SessionStopping(ctx, session)
}
