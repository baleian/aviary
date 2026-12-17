package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"aviary/supervisor/internal/store/internal/db"
)

// NamedPerson is the identity and display name as they were when a person acted.
type NamedPerson struct {
	Issuer  string `json:"issuer"`
	Subject string `json:"subject"`
	Name    string `json:"name,omitempty"`
}

// TurnRequest is an approval or a call waiting on a surface. ItemSeq
// names the approval or the surface in the turn's record.
type TurnRequest struct {
	ID      string
	ItemSeq int
	Surface string
	Request json.RawMessage
	TurnAnswer
	AnswerMessageID string
	Resolved        bool
	Cancelled       bool
}

// TurnAnswer carries the option ID for an approval or the reply for a
// surface, together with the message as the person sent it.
type TurnAnswer struct {
	Answer  string
	Reply   json.RawMessage
	Message json.RawMessage
	By      *NamedPerson
}

// Answered reports whether a person has answered the request.
func (a TurnRequest) Answered() bool {
	return a.AnswerMessageID != "" || a.Answer != "" || a.Reply != nil
}

// ShowAnswer puts the person's message and identity on the public item.
func (a TurnAnswer) ShowAnswer(fields map[string]json.RawMessage) {
	if a.Message != nil {
		fields["answer"] = a.Message
	}
	if a.By != nil {
		fields["answered_by"], _ = json.Marshal(a.By)
	}
}

func requestsFrom(rows []db.TurnRequest) ([]TurnRequest, error) {
	requests := make([]TurnRequest, len(rows))
	for i, row := range rows {
		a := TurnRequest{
			ID: row.RequestID, ItemSeq: int(row.ItemSeq), Surface: row.SurfaceID, Request: row.Request,
			Resolved: row.ResolvedSeq != nil, Cancelled: row.Cancelled,
		}
		if row.OptionID != nil {
			a.Answer = *row.OptionID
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
func (s *Store) OpenTurnRequests(ctx context.Context, turnID uuid.UUID) ([]TurnRequest, error) {
	rows, err := s.queries.ListOpenTurnRequests(ctx, turnID)
	if err != nil {
		return nil, err
	}
	return requestsFrom(rows)
}

// SaveTurnRequest commits a runner request or its resolution at the same
// boundary as the items and the runner position.
func (s *Store) SaveTurnRequest(ctx context.Context, writer uuid.UUID, from TurnCheckpoint, seq uint64, changes []TurnItem, request TurnRequest) (TurnCheckpoint, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return TurnCheckpoint{}, err
	}
	defer tx.Rollback(ctx)
	q := s.queries.WithTx(tx)
	next, err := saveTurnCheckpoint(ctx, q, writer, from, seq, seq, changes)
	if err != nil {
		return TurnCheckpoint{}, err
	}
	if request.ID == "" || request.ItemSeq < 1 || request.ItemSeq > next.count {
		return TurnCheckpoint{}, errors.New("invalid turn request")
	}
	var changed int64
	if request.Resolved {
		changed, err = q.ResolveTurnRequest(ctx, db.ResolveTurnRequestParams{
			TurnID: from.turnID, RequestID: request.ID, SurfaceID: request.Surface, ItemSeq: int32(request.ItemSeq),
			ResolvedSeq: int64(seq), Cancelled: request.Cancelled,
		})
	} else {
		changed, err = q.CreateTurnRequest(ctx, db.CreateTurnRequestParams{
			TurnID: from.turnID, RequestID: request.ID, SurfaceID: request.Surface, ItemSeq: int32(request.ItemSeq),
			RequestSeq: int64(seq), Request: request.Request,
		})
	}
	if err != nil {
		return TurnCheckpoint{}, err
	}
	if changed == 0 {
		return TurnCheckpoint{}, ErrChanged
	}
	if err := q.UpdateRequestWait(ctx, from.turnID); err != nil {
		return TurnCheckpoint{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return TurnCheckpoint{}, err
	}
	return next, nil
}

// Identify retries by the original message and the sender's stable identity.
// A retry can arrive after the next request has become the oldest one.
func answerIdentity(message json.RawMessage, by *NamedPerson) (string, []byte, error) {
	var sent struct {
		ID string `json:"messageId"`
	}
	if err := json.Unmarshal(message, &sent); err != nil || sent.ID == "" {
		return "", nil, errors.New("missing answer message ID")
	}
	var sender [2]string
	if by != nil {
		sender = [2]string{by.Issuer, by.Subject}
	}
	prefix, _ := json.Marshal(sender)
	canonical, err := jsontext.AppendFormat(prefix, message, jsontext.ReorderRawObjects(true))
	if err != nil {
		return "", nil, err
	}
	digest := sha256.Sum256(canonical)
	return sent.ID, digest[:], nil
}

// AnsweredRequest returns the request this message already answered, or
// an empty ID. A reused message ID with a different sender or body conflicts.
func (s *Store) AnsweredRequest(ctx context.Context, turnID uuid.UUID, message json.RawMessage, by *NamedPerson) (string, error) {
	messageID, hash, err := answerIdentity(message, by)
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
// since selected another request. A conflicting answer returns ErrChanged.
func (s *Store) AnswerTurnRequest(ctx context.Context, turnID uuid.UUID, requestID string, answer TurnAnswer) (string, error) {
	messageID, hash, err := answerIdentity(answer.Message, answer.By)
	if err != nil {
		return "", err
	}
	if (answer.Answer == "") == (answer.Reply == nil) {
		return "", errors.New("expected an approval option or a surface reply")
	}
	params := db.AcceptTurnAnswerParams{
		TurnID: turnID, RequestID: requestID, MessageID: messageID, AnswerHash: hash,
		OptionID: answer.Answer, Reply: answer.Reply, Message: answer.Message,
	}
	if answer.By != nil {
		params.AnsweredBy, _ = json.Marshal(answer.By)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	q := s.queries.WithTx(tx)
	if _, err := q.LockTurnForAnswer(ctx, turnID); errors.Is(err, pgx.ErrNoRows) {
		return "", ErrChanged
	} else if err != nil {
		return "", err
	}
	accepted, err := q.AcceptTurnAnswer(ctx, params)
	if errors.Is(err, pgx.ErrNoRows) {
		prior, err := answeredRequest(ctx, q, turnID, messageID, hash)
		if err == nil && prior == "" {
			return "", ErrChanged
		}
		return prior, err
	}
	if err != nil {
		return "", err
	}
	if answer.Answer != "" {
		if err := answerApproval(ctx, q, turnID, accepted, answer); err != nil {
			return "", err
		}
	}
	if err := q.UpdateRequestWait(ctx, turnID); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return requestID, nil
}

func answerApproval(ctx context.Context, q *db.Queries, turnID uuid.UUID, accepted db.AcceptTurnAnswerRow, answer TurnAnswer) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(accepted.Item, &fields); err != nil {
		return err
	}
	if string(fields["type"]) != `"approval"` {
		return errors.New("missing approval item")
	}
	answer.ShowAnswer(fields)
	encoded, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	return q.UpdateApprovalItem(ctx, db.UpdateApprovalItemParams{TurnID: turnID, Seq: accepted.ItemSeq, Item: encoded})
}
