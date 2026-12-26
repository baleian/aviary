package store

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// SessionPosition is the session prefix observed at a prompt boundary.
// Its sequence is independent of the prompt's event numbers.
type SessionPosition struct {
	ID      uuid.UUID `json:"id"`
	Harness uuid.UUID `json:"harness_id"`
	Through int64     `json:"through"`
}

type Receiver struct {
	SessionPosition
	Session       uuid.UUID
	Control       int64
	Busy          bool
	CatchingUp    bool
	AwaitingModel bool
	Retirable     bool
	RecoverBy     *time.Time
}

var (
	ErrSessionBehind = errors.New("session output has not caught up with the prompt")
	ErrSessionLost   = errors.New("background work could not be reconciled on this sandbox")
)

// PrepareSession waits for any missing prefix before reusing the harness, and
// returns whether the turn can start. An unreconciled process cannot borrow a
// new prompt's authority: once its stream is lost, the turn needs a fresh
// harness, and only a loss after this one holds the turn back.
func (s *Store) PrepareSession(ctx context.Context, turn, writer uuid.UUID, uid string, setup []byte) (ready, fresh bool, err error) {
	err = s.pool.QueryRow(ctx, `insert into session_receivers as r(session_id, turn_id, setup, listening, sandbox_uid)
		select t.session_id, t.id, $3, false, $4 from turns t
		where t.id = $1 and t.writer_id = $2 and t.state = 'dispatching' and t.ended_at is null
		on conflict (session_id) do update set setup = $3, lost_at = null,
		stream_id = case when r.lost_at is null then r.stream_id end,
		harness_id = case when r.lost_at is null then r.harness_id end
		where (r.setup = $3 or (not r.busy and greatest(r.tail_until, r.model_until, '-infinity') <= now()))
		and (not r.listening or r.through >= r.required_through)
		returning stream_id is null`, turn, writer, setup, uid).Scan(&fresh)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false, nil
	}
	return err == nil, fresh, err
}

func startReceiver(ctx context.Context, tx pgx.Tx, session, turn uuid.UUID, pos SessionPosition, until *time.Time) error {
	if pos.ID == uuid.Nil || pos.Harness == uuid.Nil || pos.Through < 0 {
		return ErrChanged
	}
	// StartTurn already holds the session lock. A replacement process
	// cannot finish work accepted by its predecessor, and is not held back
	// by a loss of what that one told.
	var stream, harness uuid.UUID
	var through int64
	err := tx.QueryRow(ctx, `select stream_id, harness_id, through from session_receivers
		where session_id = $1 and stream_id is not null for update`, session).Scan(&stream, &harness, &through)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if stream != uuid.Nil && (stream != pos.ID || harness != pos.Harness) {
		if _, err = tx.Exec(ctx, `select aviary_lose_activity($1, null)`, session); err != nil {
			return err
		}
	}
	if stream != pos.ID {
		through = 0
	}
	if through >= pos.Through {
		until = nil
	} else if until == nil {
		return ErrChanged
	}
	tag, err := tx.Exec(ctx, `insert into session_receivers as r
		(session_id, stream_id, harness_id, turn_id, required_through, sandbox_uid, through, recover_by)
		select $1, $2, $3, $4, $5, sandbox_uid, $6, $7 from sessions where id = $1
		on conflict (session_id) do update set sandbox_uid = excluded.sandbox_uid,
		stream_id = $2, harness_id = $3, turn_id = $4, listening = true,
		through = excluded.through, required_through = $5,
		busy = r.harness_id = $3 and r.busy,
		tail_until = case when r.stream_id = $2 and r.harness_id = $3 then r.tail_until end,
		model_until = case when r.stream_id = $2 and r.harness_id = $3 then r.model_until end,
		lost_at = null, recover_by = least(excluded.recover_by, case when r.harness_id = $3 then r.recover_by end)
		where r.lost_at is null or r.harness_id <> $3`,
		session, pos.ID, pos.Harness, turn, pos.Through, through, until)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrSessionLost
	}
	return err
}

func (s *Store) checkSessionPosition(ctx context.Context, turn uuid.UUID, pos SessionPosition) error {
	var through int64
	var lost bool
	err := s.pool.QueryRow(ctx, `select through, lost_at is not null from session_receivers
		where turn_id = $1 and stream_id = $2 and harness_id = $3 and session_id = (select session_id from turns where id = $1)`, turn, pos.ID, pos.Harness).Scan(&through, &lost)
	if errors.Is(err, pgx.ErrNoRows) || pos.Through < 0 {
		return ErrChanged
	}
	if err != nil {
		return err
	}
	if !lost && through < pos.Through {
		return ErrSessionBehind
	}
	return nil
}

// A healthy connection can still be missing the prefix advertised by
// a terminal event. Neither partial progress nor takeover renews this wait.
func (s *Store) AwaitSession(ctx context.Context, writer uuid.UUID, from TurnCheckpoint, pos SessionPosition, until time.Time) error {
	_, err := s.pool.Exec(ctx, `update session_receivers r set required_through = $4, recover_by = least(recover_by, $5)
		from turns t where t.id = $1 and t.writer_id = $2 and t.record_revision = $6 and t.ended_at is null
		and r.session_id = t.session_id and r.turn_id = t.id and r.stream_id = $3 and r.listening
		and r.through < $4 and (r.required_through < $4 or r.recover_by is null)`, from.turnID, writer, pos.ID, pos.Through, until, from.revision)
	return err
}

// AwaitModel keeps the receiver open when a follow-up uses the provider
// before the harness reports parent.running. The first request sets a fixed
// deadline, until which it can be sent again. Retries and additional headers
// do not renew it.
func (s *Store) AwaitModel(ctx context.Context, session uuid.UUID) error {
	_, err := s.pool.Exec(ctx, `update session_receivers r set model_until = now() + interval '1 minute'
		where session_id = $1 and listening and tail_until > now()
		and (model_until is null or model_until <= now())
		and exists (select from turns t where t.id = r.turn_id and t.ended_at is not null)
		and not exists (select from session_work where session_id = $1 and parent is not null and ended_at is null)`, session)
	return err
}

// A sleeping session may still need its last generation grant settled.
// The receiver retires it before attempting to connect to the Runner.
func (s *Store) Receiving(ctx context.Context) ([]uuid.UUID, error) {
	rows, err := s.pool.Query(ctx, `select r.session_id from session_receivers r
		join sessions s on s.id = r.session_id
		where r.listening and (r.busy or r.through < r.required_through or r.model_until > now()
			or (s.sandbox_state is distinct from 'asleep'
				and (s.sandbox_sleep_lease_until is null or s.sandbox_sleep_lease_until <= now()))
			or (greatest(r.tail_until, r.model_until, '-infinity') <= now()
				and not exists (select from turns t where t.id = r.turn_id and t.ended_at is null)))`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

func (s *Store) Receiver(ctx context.Context, id uuid.UUID) (Receiver, error) {
	r := Receiver{Session: id}
	err := s.pool.QueryRow(ctx, `select stream_id, harness_id, through, control_seq, busy, recover_by, through < required_through, coalesce(model_until > now(), false),
		not busy and through >= required_through and greatest(tail_until, model_until, '-infinity') <= now()
		and exists (select from turns t where t.id = r.turn_id and t.ended_at is not null)
		from session_receivers r
		where session_id = $1 and listening`, id).Scan(&r.ID, &r.Harness, &r.Through, &r.Control, &r.Busy, &r.RecoverBy, &r.CatchingUp, &r.AwaitingModel, &r.Retirable)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return r, err
}

func (s *Store) ClaimReceiver(ctx context.Context, r Receiver) (Receiver, error) {
	err := s.pool.QueryRow(ctx, `update session_receivers set control_seq = control_seq+1
		where session_id = $1 and stream_id = $2 and control_seq = $3 and listening
		returning control_seq, through, harness_id, busy, recover_by, through < required_through, coalesce(model_until > now(), false)`,
		r.Session, r.ID, r.Control).Scan(&r.Control, &r.Through, &r.Harness, &r.Busy, &r.RecoverBy, &r.CatchingUp, &r.AwaitingModel)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrChanged
	}
	return r, err
}

func (s *Store) Recovered(ctx context.Context, r Receiver) error {
	_, err := s.pool.Exec(ctx, `update session_receivers set recover_by = null where session_id = $1 and stream_id = $2 and control_seq = $3 and listening and through >= required_through`, r.Session, r.ID, r.Control)
	return err
}

// Bound the whole interruption, including changes of Supervisor.
func (s *Store) InterruptReceiver(ctx context.Context, r Receiver, until time.Time) error {
	// Suspend can close the stream before its reply reaches the Supervisor.
	// Serialize with the sleep reservation, including one held by a peer.
	tag, err := s.pool.Exec(ctx, `with actor as (
			select id, sandbox_state, sandbox_sleep_lease_until from sessions where id = $1 for share
		)
		update session_receivers r set recover_by = least(recover_by, $4)
		from actor s where r.session_id = s.id and r.stream_id = $2 and r.harness_id = $5 and r.control_seq = $3 and r.listening
		and (r.busy or r.through < r.required_through or
			(s.sandbox_state is distinct from 'asleep' and
			(s.sandbox_sleep_lease_until is null or s.sandbox_sleep_lease_until <= clock_timestamp())))`, r.Session, r.ID, r.Control, until, r.Harness)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrChanged
	}
	return err
}

func (s *Store) LoseReceiver(ctx context.Context, r Receiver) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `update session_receivers set listening = false, busy = false, tail_until = null, model_until = null,
		recover_by = null, lost_at = now() where session_id = $1 and stream_id = $2 and control_seq = $3 and listening and through = $4 and harness_id = $5`, r.Session, r.ID, r.Control, r.Through, r.Harness)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrChanged
	}
	if _, err = tx.Exec(ctx, `select aviary_lose_activity($1, null)`, r.Session); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// LoseActivity gives up what the sandbox does between turns, before the
// sandbox goes back to a snapshot: its processes then repeat a part of the
// stream or have never had it. The work keeps the reason, if there is one.
func (s *Store) LoseActivity(ctx context.Context, session uuid.UUID, uid, reason string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `update session_receivers set listening = false, busy = false, tail_until = null, model_until = null,
		recover_by = null, lost_at = now() where session_id = $1 and sandbox_uid = $2 and stream_id is not null and lost_at is null`, session, uid)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	if _, err = tx.Exec(ctx, `select aviary_lose_activity($1, nullif($2, ''))`, session, reason); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// A prompt can time out before the first event announcing its child arrives.
// Recheck the prefix at retirement even if the receiver appeared idle.
func (s *Store) RetireReceiver(ctx context.Context, r Receiver) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `update session_receivers r set listening = false, tail_until = null, model_until = null, recover_by = null
		where session_id = $1 and stream_id = $2 and control_seq = $3 and listening and not busy
		and through >= required_through and greatest(tail_until, model_until, '-infinity') <= now()
		and exists (select from turns t where t.id = r.turn_id and t.ended_at is not null)`, r.Session, r.ID, r.Control)
	if err != nil || tag.RowsAffected() == 0 {
		return false, err
	}
	if _, err = tx.Exec(ctx, `select aviary_settle_generation($1, false)`, r.Session); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}
