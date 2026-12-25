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

// ReplayTarget records the last event a runner advertised and whether
// that event must end the turn. The zero value means no replay is pending.
type ReplayTarget struct {
	Through  uint64
	Finished bool
}

// TurnClock uses the original dispatch and cancellation times across writer
// changes. Waited counts closed intervals only. The open one starts at Waiting.
type TurnClock struct {
	Dispatched         time.Time
	Started            bool
	Waited             time.Duration
	Waiting, Cancelled *time.Time
	// Limit is the failure of a turn that a limit asked to stop, at Cancelled.
	Limit          *Failure
	Deadline       *time.Time
	StopControlSeq int64
	Replay         ReplayTarget
}

func clockOf(row db.Turn) TurnClock {
	c := TurnClock{Started: row.StartedAt != nil, Waited: seconds(row.Waited), Waiting: row.WaitingSince,
		Cancelled: row.CancelRequestedAt, Deadline: row.ControlDeadline,
		Replay: ReplayTarget{Through: uint64(row.ReplayThrough), Finished: row.ReplayFinished}}
	if row.DispatchedAt != nil {
		c.Dispatched = *row.DispatchedAt
	}
	if row.LimitReason != nil {
		c.Limit = &Failure{Reason: *row.LimitReason, Message: *row.LimitMessage}
	}
	if row.StopControlSeq != nil {
		c.StopControlSeq = *row.StopControlSeq
	}
	return c
}

func (s *Store) TurnClock(ctx context.Context, turnID, writer uuid.UUID) (TurnClock, error) {
	current, err := s.queries.GetTurn(ctx, turnID)
	if errors.Is(err, pgx.ErrNoRows) {
		return TurnClock{}, ErrNotFound
	}
	if err != nil {
		return TurnClock{}, err
	}
	row := current.Turn
	if row.EndedAt != nil || row.WriterID == nil || *row.WriterID != writer {
		return TurnClock{}, ErrChanged
	}
	return clockOf(row), nil
}

// BeginTurnReplay retains the advertised position across a disconnect or
// writer change. Only a paused execution needs a recovery deadline.
func (s *Store) BeginTurnReplay(ctx context.Context, from TurnCheckpoint, target ReplayTarget, deadline *time.Time) (TurnCheckpoint, error) {
	return from.advanced(s.queries.BeginTurnReplay(ctx, db.BeginTurnReplayParams{
		ID: from.turnID, Writer: from.WriterID, Revision: from.revision,
		Through: int64(target.Through), Finished: target.Finished, Deadline: deadline,
	}))
}

// CompleteTurnReplay releases the recovery deadline after verification,
// unless an answer or the Runner's shutdown still needs confirmation.
func (s *Store) CompleteTurnReplay(ctx context.Context, from TurnCheckpoint, runnerStopping bool) (TurnCheckpoint, *time.Time, error) {
	row, err := s.queries.CompleteTurnReplay(ctx, db.CompleteTurnReplayParams{
		ID: from.turnID, Writer: from.WriterID, Revision: from.revision, RunnerStopping: runnerStopping,
	})
	next, err := from.advanced(row.RecordRevision, err)
	return next, row.ControlDeadline, err
}

// SetRecoveryDeadline starts a bounded recovery or clears it after progress.
func (s *Store) SetRecoveryDeadline(ctx context.Context, from TurnCheckpoint, deadline *time.Time) (TurnCheckpoint, error) {
	return from.advanced(s.queries.SetRecoveryDeadline(ctx, db.SetRecoveryDeadlineParams{
		ID: from.turnID, Writer: from.WriterID, Revision: from.revision, Deadline: deadline,
	}))
}

// LimitTurn asks the turn to stop, as a person's cancellation does, and has
// it fail with the limit once it has stopped. It returns when it asked.
func (s *Store) LimitTurn(ctx context.Context, from TurnCheckpoint, limit Failure) (TurnCheckpoint, time.Time, error) {
	row, err := s.queries.LimitTurn(ctx, db.LimitTurnParams{
		ID: from.turnID, Writer: from.WriterID, Revision: from.revision,
		Reason: limit.Reason, Message: strings.ReplaceAll(limit.Message, "\x00", ""),
	})
	next, err := from.advanced(row.RecordRevision, err)
	if err != nil {
		return next, time.Time{}, err
	}
	return next, *row.CancelRequestedAt, nil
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

// FirstUnfinished returns the number of the session's first turn that has not
// ended, or of the one after its last. The turns before it stay ended.
func (s *Store) FirstUnfinished(ctx context.Context, session uuid.UUID) (int, error) {
	seq, err := s.queries.FirstUnfinished(ctx, session)
	return int(seq), err
}

func (s *Store) SessionStopping(ctx context.Context, session uuid.UUID) (bool, error) {
	return s.queries.SessionStopping(ctx, session)
}
