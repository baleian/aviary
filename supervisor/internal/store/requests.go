package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"aviary/supervisor/internal/store/internal/db"
	"aviary/supervisor/internal/turnrecord"
)

func requestsFrom(rows []db.TurnRequest) ([]turnrecord.Request, error) {
	requests := make([]turnrecord.Request, len(rows))
	for i, row := range rows {
		a := turnrecord.Request{
			ID: row.RequestID, Seq: uint64(row.RequestSeq), ItemSeq: int(row.ItemSeq), Question: row.Request,
			Resolved: row.ResolvedSeq != nil, Cancelled: row.Cancelled,
		}
		if row.SurfaceID != nil {
			a.Surface = *row.SurfaceID
		}
		if row.OptionID != nil {
			a.OptionID = *row.OptionID
		}
		if row.AnswerMessageID != nil {
			a.AnswerMessageID = *row.AnswerMessageID
		}
		a.Message, a.Reply = row.Message, row.Reply
		if row.AnsweredBy != nil {
			if err := json.Unmarshal(row.AnsweredBy, &a.By); err != nil {
				return nil, err
			}
		}
		requests[i] = a
	}
	return requests, nil
}

// OpenTurnRequests returns requests in runner order, including answers
// awaiting delivery or confirmation. A stopped turn has none to deliver.
func (s *Store) OpenTurnRequests(ctx context.Context, turnID uuid.UUID) ([]turnrecord.Request, error) {
	rows, err := s.queries.ListOpenTurnRequests(ctx, turnID)
	if err != nil {
		return nil, err
	}
	return requestsFrom(rows)
}

// FirstWaitingRequest reads the visible question and its status time together.
// An answer can replace the question while a subscriber is catching up.
func (s *Store) FirstWaitingRequest(ctx context.Context, id uuid.UUID) (*turnrecord.Request, time.Time, error) {
	r, err := s.queries.FirstWaitingRequest(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, time.Time{}, nil
	}
	if err != nil {
		return nil, time.Time{}, err
	}
	return &turnrecord.Request{ID: r.RequestID, ItemSeq: int(r.ItemSeq), Surface: r.Surface, Question: r.Request}, r.StatusChangedAt, nil
}

type TurnInput struct {
	Clock      TurnClock
	Checkpoint TurnCheckpoint
	Requests   []turnrecord.Request
	// Answered is when the first of the answers was given that the runner has
	// not confirmed, or zero without any.
	Answered       time.Time
	SleepRemaining time.Duration
}

// ReadTurnInput reads the clock and open requests at one revision, without
// reading the history. Only the writer at the same event position can use it.
func (s *Store) ReadTurnInput(ctx context.Context, from TurnCheckpoint, execution uuid.UUID) (TurnInput, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return TurnInput{}, err
	}
	defer tx.Rollback(ctx)
	q := s.queries.WithTx(tx)
	current, err := q.GetTurnInput(ctx, from.turnID)
	if errors.Is(err, pgx.ErrNoRows) {
		return TurnInput{}, ErrChanged
	}
	if err != nil {
		return TurnInput{}, err
	}
	row := current.Turn
	if row.State != TurnRunning || row.EndedAt != nil || row.FailureReason != nil ||
		row.ExecutionID == nil || *row.ExecutionID != execution || from.WriterID == uuid.Nil ||
		row.RecordRevision < from.revision {
		return TurnInput{}, ErrChanged
	}
	from.revision = row.RecordRevision
	if checkpointOf(row, from.count) != from {
		return TurnInput{}, ErrChanged
	}
	rows, err := q.ListOpenTurnRequests(ctx, from.turnID)
	if err != nil {
		return TurnInput{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return TurnInput{}, err
	}
	input := TurnInput{Clock: clockOf(row), Checkpoint: from, SleepRemaining: seconds(current.SleepRemaining)}
	for _, asked := range rows {
		if at := asked.AnsweredAt; at != nil && (input.Answered.IsZero() || at.Before(input.Answered)) {
			input.Answered = *at
		}
	}
	input.Requests, err = requestsFrom(rows)
	return input, err
}

// SaveTurnRequest commits a runner request or its resolution at the same
// boundary as the items and the runner position. The duration is nonzero
// only if this transition closed a wait.
func (s *Store) SaveTurnRequest(ctx context.Context, writer uuid.UUID, from TurnCheckpoint, progress TurnProgress, request turnrecord.Request) (TurnCheckpoint, time.Duration, error) {
	if progress.LastOutput != progress.Through {
		return TurnCheckpoint{}, 0, errors.New("request is not the last output")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return TurnCheckpoint{}, 0, err
	}
	defer tx.Rollback(ctx)
	q := s.queries.WithTx(tx)
	next, err := saveTurnCheckpoint(ctx, q, writer, from, progress)
	if err != nil {
		return TurnCheckpoint{}, 0, err
	}
	if err := saveRequest(ctx, q, next, request); err != nil {
		return TurnCheckpoint{}, 0, err
	}
	waited, err := updateWait(ctx, q, from.turnID, request.ID)
	if err != nil {
		return TurnCheckpoint{}, 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return TurnCheckpoint{}, 0, err
	}
	return next, waited, nil
}

// Asked is what a session asks a person first, in short.
type Asked struct {
	// Surface reports that the agent waits for an answer on a surface. It
	// asks for leave to call a tool otherwise.
	Surface bool
	// ToolKind and Title are the harness's kind of the tool and title of the
	// call, and Description what the agent says that the call is for. Each is
	// cut to 200 characters. A harness need not tell them.
	ToolKind, Title, Description string
}

// asksFor returns what the request asks leave for.
func asksFor(request json.RawMessage) Asked {
	var asks struct {
		ToolCall struct {
			Kind, Title string
			Input       struct{ Description string }
		} `json:"tool_call"`
	}
	// The input is any value, and what can be read of the rest is read.
	_ = json.Unmarshal(withoutNUL(request), &asks)
	call := asks.ToolCall
	return Asked{ToolKind: call.Kind, Title: call.Title, Description: call.Input.Description}
}

// Only the transaction closing the last open question reports a wait.
func updateWait(ctx context.Context, q *db.Queries, id uuid.UUID, requestID string) (time.Duration, error) {
	duration, err := q.UpdateRequestWait(ctx, db.UpdateRequestWaitParams{TurnID: id, RequestID: requestID})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return seconds(duration), err
}

func saveRequest(ctx context.Context, q *db.Queries, next TurnCheckpoint, request turnrecord.Request) error {
	if request.ID == "" || request.ItemSeq < 1 || request.ItemSeq > next.count {
		return errors.New("invalid turn request")
	}
	var changed int64
	var err error
	if request.Resolved {
		changed, err = q.ResolveTurnRequest(ctx, db.ResolveTurnRequestParams{
			TurnID: next.turnID, RequestID: request.ID, SurfaceID: request.Surface, ItemSeq: int32(request.ItemSeq),
			ResolvedSeq: int64(next.RecordedSeq), Cancelled: request.Cancelled,
		})
	} else {
		asks := asksFor(request.Question)
		changed, err = q.CreateTurnRequest(ctx, db.CreateTurnRequestParams{
			TurnID: next.turnID, RequestID: request.ID, SurfaceID: request.Surface, ItemSeq: int32(request.ItemSeq),
			RequestSeq: int64(next.RecordedSeq), Request: request.Question,
			ToolKind: asks.ToolKind, Title: asks.Title, Description: asks.Description,
		})
	}
	if err != nil {
		return err
	}
	if changed == 0 {
		return ErrChanged
	}
	return nil
}

// AnsweredRequest returns the request this message already answered, or
// an empty ID. A reused message ID with a different sender or body conflicts.
func (s *Store) AnsweredRequest(ctx context.Context, turnID uuid.UUID, message json.RawMessage, by *turnrecord.Person) (string, error) {
	messageID, hash, err := turnrecord.AnswerIdentity(message, by)
	if err != nil {
		return "", err
	}
	return answeredRequest(ctx, s.queries, turnID, messageID, hash)
}

func answeredRequest(ctx context.Context, q *db.Queries, turnID uuid.UUID, messageID string, hash []byte) (string, error) {
	prior, err := q.GetTurnAnswer(ctx, db.GetTurnAnswerParams{TurnID: turnID, MessageID: messageID})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !bytes.Equal(prior.AnswerHash, hash) {
		return "", ErrChanged
	}
	return prior.RequestID, nil
}

// AnswerTurnRequest accepts a validated answer for exactly requestID.
// A retry returns the ID it originally answered, even if the caller has
// since selected another request. Only the acceptance that ends a wait
// returns its duration. A conflicting answer returns ErrChanged.
func (s *Store) AnswerTurnRequest(ctx context.Context, turnID uuid.UUID, requestID string, answer turnrecord.Answer) (string, time.Duration, error) {
	messageID, hash, err := turnrecord.AnswerIdentity(answer.Message, answer.By)
	if err != nil {
		return "", 0, err
	}
	if err := answer.Validate(); err != nil {
		return "", 0, err
	}
	params := db.AcceptTurnAnswerParams{
		TurnID: turnID, RequestID: requestID, MessageID: messageID, AnswerHash: hash,
		OptionID: answer.OptionID, Reply: answer.Reply, Message: answer.Message,
	}
	var author Person
	if by := answer.By; by != nil {
		author = Person{Issuer: by.Issuer, Subject: by.Subject}
		params.AnsweredBy, _ = json.Marshal(answer.By)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", 0, err
	}
	defer tx.Rollback(ctx)
	q := s.queries.WithTx(tx)
	locked, err := q.LockTurnForAnswer(ctx, turnID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", 0, ErrChanged
	} else if err != nil {
		return "", 0, err
	}
	if author != storedPerson(locked.OwnerIssuer, locked.OwnerSubject) {
		return "", 0, ErrNotOwner
	}
	accepted, err := q.AcceptTurnAnswer(ctx, params)
	if errors.Is(err, pgx.ErrNoRows) {
		prior, err := answeredRequest(ctx, q, turnID, messageID, hash)
		if err == nil && prior == "" {
			return "", 0, ErrChanged
		}
		return prior, 0, err
	}
	if err != nil {
		return "", 0, err
	}
	if answer.OptionID != "" {
		var header, fields []byte
		if err := tx.QueryRow(ctx, "select item, fields from turn_items where turn_id = $1 and seq = $2", turnID, accepted.ItemSeq).Scan(&header, &fields); err != nil {
			return "", 0, err
		}
		saved, err := itemFrom(int(accepted.ItemSeq), "", header, fields)
		if err != nil {
			return "", 0, err
		}
		change, err := answer.ApplyApproval(turnrecord.Request{ID: requestID, Seq: uint64(accepted.RequestSeq), Question: accepted.Request}, saved)
		if err != nil {
			return "", 0, err
		}
		params := db.UpsertTurnItemsParams{TurnID: turnID}
		if err := addItem(&params, change); err != nil {
			return "", 0, err
		}
		var added segments
		added.add(change.Bodies...)
		added.to(&params)
		if err := q.UpsertTurnItems(ctx, params); err != nil {
			return "", 0, err
		}
	}
	waited, err := updateWait(ctx, q, turnID, requestID)
	if err != nil {
		return "", 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", 0, err
	}
	return requestID, waited, nil
}
