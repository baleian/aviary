package store

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ActivityID always refers to the original stream, even after replacement.
type ActivityID struct {
	Session, Stream uuid.UUID
	Seq             int64
}

var (
	ErrCancelUnsupported = errors.New("work does not support cancellation")
	// ErrNoOption means that an answer names none of the request's options.
	ErrNoOption = errors.New("no such option")
)

// CancelWork records who asked and until when the harness may confirm it.
// Asking again before then changes nothing. The work can still finish
// normally before its harness acts on the request.
func (s *Store) CancelWork(ctx context.Context, id ActivityID, by Person, operator bool, grace time.Duration) error {
	var accepted bool
	err := s.pool.QueryRow(ctx, `with target as (
			select w.session_id, w.stream_id, w.start_seq, w.cancellable, coalesce(w.confirm_by > now(), false) as asked
			from session_work w join sessions s on s.id = w.session_id
			where w.session_id = $1 and w.stream_id = $2 and w.start_seq = $3 and w.ended_at is null and s.ended_at is null
			and ($6 or (coalesce(s.owner_issuer, '') = $4 and coalesce(s.owner_subject, '') = $5))
			for no key update of w
		), asked as (
			update session_work w set cancel_at = now(), cancel_issuer = $4, cancel_subject = $5,
				confirm_by = now() + make_interval(secs => $7)
			from target t where w.session_id = t.session_id and w.stream_id = t.stream_id and w.start_seq = t.start_seq
			and t.cancellable and not t.asked
		)
		select cancellable or asked from target`,
		id.Session, id.Stream, id.Seq, by.Issuer, by.Subject, operator, grace.Seconds()).Scan(&accepted)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err == nil && !accepted {
		return ErrCancelUnsupported
	}
	return err
}

// AnswerActivity records the owner's choice for a request that is still
// open. The same choice can be sent again once its confirmation is overdue.
// No choice is taken for work while the harness has time to stop it.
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
	if option == "" || !slices.ContainsFunc(q.Data.Options, func(o struct{ ID string }) bool { return o.ID == option }) {
		return ErrNoOption
	}
	tag, err := s.pool.Exec(ctx, `update session_questions q set option_id = $4,
		answered_at = case when confirm_by > now() then answered_at else now() end,
		confirm_by = case when confirm_by > now() then confirm_by else now() + make_interval(secs => $5) end
		where session_id = $1 and stream_id = $2 and request_seq = $3 and outcome is null and (option_id is null or option_id = $4)
		and not exists (select from session_work w where w.session_id = q.session_id and w.stream_id = q.stream_id
		and w.start_seq = q.work and w.confirm_by > now())`, id.Session, id.Stream, id.Seq, option, grace.Seconds())
	if err == nil && tag.RowsAffected() == 0 {
		return ErrChanged
	}
	return err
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
		and w.start_seq = q.work and w.confirm_by > now())`, r.Session, r.ID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[ActivityCommand])
}
