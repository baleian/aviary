package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ActivityID always refers to the original stream, even after replacement.
type ActivityID struct {
	Session, Stream uuid.UUID
	Seq             int64
}

var ErrCancelUnsupported = errors.New("work does not support cancellation")

// CancelWork records the first caller and deadline. The child can still
// finish normally before its harness acts on the request.
func (s *Store) CancelWork(ctx context.Context, id ActivityID, by Person, operator bool, grace time.Duration) error {
	var supported bool
	err := s.pool.QueryRow(ctx, `update session_work w set
		cancel_at = case when cancellable then coalesce(cancel_at, now()) end,
		cancel_issuer = case when cancellable and cancel_at is null then $4 else cancel_issuer end,
		cancel_subject = case when cancellable and cancel_at is null then $5 else cancel_subject end,
		confirm_by = case when cancellable then coalesce(confirm_by, now()+make_interval(secs => $7)) end
		from sessions s where s.id = w.session_id and s.ended_at is null and w.session_id = $1
		and w.stream_id = $2 and w.start_seq = $3 and w.ended_at is null
		and ($6 or (coalesce(s.owner_issuer, '') = $4 and coalesce(s.owner_subject, '') = $5))
		returning cancellable`, id.Session, id.Stream, id.Seq, by.Issuer, by.Subject, operator, grace.Seconds()).Scan(&supported)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err == nil && !supported {
		return ErrCancelUnsupported
	}
	return err
}

func (s *Store) AnswerActivity(ctx context.Context, id ActivityID, by Person, option string, grace time.Duration) error {
	var body []byte
	err := s.pool.QueryRow(ctx, `select e.body from session_events e join sessions s on s.id = e.session_id
		where e.session_id = $1 and e.stream_id = $2 and e.seq = $3 and e.name = 'approval.requested'
		and s.ended_at is null and coalesce(s.owner_issuer, '') = $4 and coalesce(s.owner_subject, '') = $5`,
		id.Session, id.Stream, id.Seq, by.Issuer, by.Subject).Scan(&body)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	var q struct {
		Data struct{ Options []struct{ ID string } }
	}
	if err = json.Unmarshal(body, &q); err != nil {
		return err
	}
	for _, choice := range q.Data.Options {
		if option == "" || option != choice.ID {
			continue
		}
		tag, err := s.pool.Exec(ctx, `update session_questions q set option_id = $4, answered_at = coalesce(answered_at, now()),
		confirm_by = coalesce(confirm_by, now()+make_interval(secs => $5))
		where session_id = $1 and stream_id = $2 and request_seq = $3 and outcome is null and (option_id is null or option_id = $4)
		and not exists (select from session_work w where w.session_id = q.session_id and w.stream_id = q.stream_id
		and w.start_seq = q.work and w.cancel_at is not null)`, id.Session, id.Stream, id.Seq, option, grace.Seconds())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 1 {
			return nil
		}
		break
	}
	return ErrChanged
}

type ActivityCommand struct {
	Seq    int64
	Option string
	Until  time.Time
}

// A missed confirmation stops retransmission. Only a later harness event
// can settle the work. An individual timeout cannot kill its siblings.
func (s *Store) ActivityCommands(ctx context.Context, r Receiver) ([]ActivityCommand, error) {
	rows, err := s.pool.Query(ctx, `select start_seq, '' as option, confirm_by from session_work
		where session_id = $1 and stream_id = $2 and ended_at is null and cancellable and confirm_by > now()
		union all
		select request_seq, option_id, confirm_by from session_questions q
		where session_id = $1 and stream_id = $2 and outcome is null and confirm_by > now()
		and not exists (select from session_work w where w.session_id = q.session_id and w.stream_id = q.stream_id
		and w.start_seq = q.work and w.cancel_at is not null)`, r.Session, r.ID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[ActivityCommand])
}

// ActivityRange reads immutable event bytes. A page of previews never
// needs to assemble a transcript or read its full media.
func (s *Store) ActivityRange(ctx context.Context, id ActivityID, start, length int) ([]byte, int, error) {
	if start < 0 || start >= 1<<30 || length <= 0 || length > 64<<10 {
		return nil, 0, ErrChanged
	}
	var data []byte
	var size int
	err := s.pool.QueryRow(ctx, `select substring(body from $4 for $5), octet_length(body) from session_events
		where session_id = $1 and stream_id = $2 and seq = $3`, id.Session, id.Stream, id.Seq, start+1, length).Scan(&data, &size)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, 0, ErrNotFound
	}
	return data, size, err
}
