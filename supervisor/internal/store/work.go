package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// The kinds of a session's work.
const (
	WorkTerminal = "terminal"
	WorkSubagent = "subagent"
	WorkResponse = "response"
)

// Work is a command or a subagent that can outlive the turn that started it,
// or a response that the agent began without a message.
type Work struct {
	ActivityID
	ID   uuid.UUID
	Kind string
	// Title and Description are as the harness gave them, but shortened. The
	// events have the whole text.
	Title, Description string
	// Child is the harness's ID for a subagent, and Terminal for a command.
	Child, Terminal string
	// Turn is the turn that started the work, or uuid.Nil if it is not known.
	// For a response, it is the newest turn that had started before.
	Turn    uuid.UUID
	TurnSeq int
	// State is the harness's: "running", "requires_action", "idle", or
	// "unknown" if it withdrew the state or work was lost with its sandbox.
	State, StopReason string
	Cancellable       bool
	// OutputTruncated reports that later output of a command was not kept.
	OutputTruncated bool
	// Continues reports that a response goes on with its turn: the work that
	// ended right before it, which is what a harness wakes for, was started by
	// that turn or by a response to it. What ended before the last response is
	// what that one was about.
	Continues bool
	// Usage is what a response took, once it has ended.
	Usage     *Usage
	StartedAt time.Time
	EndedAt   *time.Time
	// CancelledBy asked last to stop the work, at CancelAt. The harness has
	// until ConfirmBy to end it.
	CancelledBy         Person
	CancelAt, ConfirmBy *time.Time
}

const selectWork = `select w.session_id, w.stream_id, w.start_seq, w.id,
	case when w.parent is not null then 'response' when w.child is not null then 'subagent' else 'terminal' end,
	left(coalesce(w.title, ''), 300), left(coalesce(w.description, ''), 300), coalesce(w.child, ''), coalesce(w.terminal_id, ''),
	coalesce(t.id, '00000000-0000-0000-0000-000000000000'), coalesce(t.seq, 0), w.state, coalesce(w.stop_reason, ''),
	w.cancellable, w.output_truncated, w.started_at, w.ended_at, coalesce(w.cancel_issuer, ''), coalesce(w.cancel_subject, ''), w.cancel_at, w.confirm_by,
	case when w.parent is not null then coalesce((select bool_and(e.charged_to = w.charged_to) from session_work e
		where e.session_id = w.session_id and e.parent is null and e.ended_at <= w.started_at
		and e.ended_at > greatest(w.started_at - interval '1 minute', (select p.started_at from session_work p
			where p.session_id = w.session_id and p.stream_id = w.stream_id and p.start_seq < w.start_seq and p.parent is not null
			order by p.start_seq desc limit 1))), false) else false end,
	case when w.parent is not null and w.ended_at is not null then (select case when e.name = 'parent.idle' then e.body end from session_events e
		where e.session_id = w.session_id and e.stream_id = w.stream_id and e.work = w.start_seq order by e.seq desc limit 1) end
	from session_work w
	left join turns t on t.id = case when w.parent is not null then w.charged_to else w.turn_id end
	where w.session_id = $1 and `

func scanWork(row pgx.CollectableRow) (Work, error) {
	var w Work
	var idle []byte
	err := row.Scan(&w.Session, &w.Stream, &w.Seq, &w.ID, &w.Kind, &w.Title, &w.Description, &w.Child, &w.Terminal, &w.Turn, &w.TurnSeq,
		&w.State, &w.StopReason, &w.Cancellable, &w.OutputTruncated, &w.StartedAt, &w.EndedAt, &w.CancelledBy.Issuer, &w.CancelledBy.Subject, &w.CancelAt, &w.ConfirmBy,
		&w.Continues, &idle)
	if err != nil || idle == nil {
		return w, err
	}
	var end struct{ Data struct{ Usage *Usage } }
	err = json.Unmarshal(idle, &end)
	w.Usage = end.Data.Usage
	return w, err
}

func (s *Store) work(ctx context.Context, which string, arguments ...any) ([]Work, error) {
	rows, err := s.pool.Query(ctx, selectWork+which, arguments...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanWork)
}

// Work returns the session's work with the ID, of any kind.
func (s *Store) Work(ctx context.Context, session, id uuid.UUID) (Work, error) {
	found, err := s.work(ctx, "w.id = $2", session, id)
	if err == nil && len(found) == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return Work{}, err
	}
	return found[0], nil
}

// OpenWork returns the session's work that has not ended, the oldest first.
func (s *Store) OpenWork(ctx context.Context, session uuid.UUID) ([]Work, error) {
	return s.work(ctx, "w.ended_at is null order by w.id", session)
}

// EndedWork returns a page of the session's commands and subagents that have
// ended, the last first: those that ended before the one with the ID.
func (s *Store) EndedWork(ctx context.Context, session, before uuid.UUID, limit int) ([]Work, error) {
	return s.work(ctx, `w.parent is null and w.ended_at is not null and (w.ended_at, w.id) <
		(select coalesce((select ended_at from session_work where session_id = $1 and id = $2), 'infinity'), $2::uuid)
		order by w.ended_at desc, w.id desc limit $3`, session, before, limit)
}

// EndedWorkCount returns how many of the session's commands and subagents
// have ended.
func (s *Store) EndedWorkCount(ctx context.Context, session uuid.UUID) (count int, err error) {
	err = s.pool.QueryRow(ctx, `select count(*) from session_work
		where session_id = $1 and parent is null and ended_at is not null`, session).Scan(&count)
	return count, err
}

// Responses returns, in order, the last responses before the one with the ID
// that the agent began by itself after each of the turns, up to limit each.
func (s *Store) Responses(ctx context.Context, session uuid.UUID, turns []uuid.UUID, before uuid.UUID, limit int) ([]Work, error) {
	return s.work(ctx, `w.id = any(array(
		select last.id from unnest($2::uuid[]) as listed(id) cross join lateral (
			select r.id from session_work r
			where r.session_id = $1 and r.parent is not null and r.charged_to = listed.id and r.id < $3
			order by r.id desc limit $4) last)) order by w.id`, session, turns, before, limit)
}

// LastResponse returns the last response that the agent began by itself after
// the turn that started last. There is none before it began one.
func (s *Store) LastResponse(ctx context.Context, session uuid.UUID) (Work, error) {
	found, err := s.work(ctx, `w.id = (select r.id from session_receivers c
		join session_work r on r.session_id = c.session_id and r.charged_to = c.turn_id and r.parent is not null
		where c.session_id = $1 order by r.id desc limit 1)`, session)
	if err == nil && len(found) == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return Work{}, err
	}
	return found[0], nil
}

// TracksWork reports whether the session's harness tells of the work that
// goes on between turns, or nil before a turn has started.
func (s *Store) TracksWork(ctx context.Context, session uuid.UUID) (*bool, error) {
	var tracks *bool
	err := s.pool.QueryRow(ctx, `select case when r.stream_id is not null then true when t.started_at is not null then false end
		from session_receivers r left join turns t on t.id = r.turn_id where r.session_id = $1`, session).Scan(&tracks)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return tracks, err
}

// Background counts what goes on in a session beside its turns.
type Background struct {
	// Running counts commands and subagents.
	Running int
	// Waiting counts the approval requests that have no answer, of which
	// Asked is the first.
	Waiting int
	Asked   Asked
	// Responding reports a response that the agent began by itself.
	Responding bool
}

// Background returns the counts of the sessions that have any.
func (s *Store) Background(ctx context.Context, sessions []uuid.UUID) (map[uuid.UUID]Background, error) {
	rows, err := s.pool.Query(ctx, `select listed.id, open.running, asked.waiting, asked.tool_kind, asked.title, asked.description, open.responding
		from unnest($1::uuid[]) as listed(id)
		cross join lateral (
			select count(*) filter (where parent is null) as running, coalesce(bool_or(parent is not null), false) as responding
			from session_work where session_id = listed.id and ended_at is null) open
		cross join lateral (
			select count(*) as waiting, coalesce((array_agg(tool_kind order by id))[1], '') as tool_kind,
				coalesce((array_agg(title order by id))[1], '') as title,
				coalesce((array_agg(description order by id))[1], '') as description
			from session_questions where session_id = listed.id and outcome is null and option_id is null) asked
		where open.running > 0 or open.responding or asked.waiting > 0`, sessions)
	if err != nil {
		return nil, err
	}
	found := map[uuid.UUID]Background{}
	var id uuid.UUID
	var b Background
	_, err = pgx.ForEachRow(rows, []any{&id, &b.Running, &b.Waiting, &b.Asked.ToolKind, &b.Asked.Title, &b.Asked.Description, &b.Responding}, func() error {
		found[id] = b
		return nil
	})
	return found, err
}

// WorkApproval is an approval request that no turn waits for.
type WorkApproval struct {
	ActivityID
	ID uuid.UUID
	// Work is the work that asks, or uuid.Nil if the harness did not say.
	Work    uuid.UUID
	AskedAt time.Time
	// Request has the tool call and the options.
	Request json.RawMessage
	// Option is the owner's answer. The harness has until ConfirmBy to take it.
	Option                string
	AnsweredAt, ConfirmBy *time.Time
	// Outcome is "selected" or "cancelled" once the request is closed, or
	// "unknown" if it was lost with its sandbox.
	Outcome string
}

func (s *Store) approvals(ctx context.Context, which string, arguments ...any) ([]WorkApproval, error) {
	rows, err := s.pool.Query(ctx, `select q.session_id, q.stream_id, q.request_seq, q.id,
		coalesce(w.id, '00000000-0000-0000-0000-000000000000'), e.received_at, e.body,
		coalesce(q.option_id, ''), q.answered_at, q.confirm_by, coalesce(q.outcome, '')
		from session_questions q
		join session_events e on e.session_id = q.session_id and e.stream_id = q.stream_id and e.seq = q.request_seq
		left join session_work w on w.session_id = q.session_id and w.stream_id = q.stream_id and w.start_seq = q.work
		where q.session_id = $1 and `+which, arguments...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (WorkApproval, error) {
		var a WorkApproval
		var body []byte
		if err := row.Scan(&a.Session, &a.Stream, &a.Seq, &a.ID, &a.Work, &a.AskedAt, &body,
			&a.Option, &a.AnsweredAt, &a.ConfirmBy, &a.Outcome); err != nil {
			return a, err
		}
		var err error
		a.Request, err = eventData(body)
		return a, err
	})
}

// OpenApprovals returns the session's approval requests that are not closed,
// in the order in which they came.
func (s *Store) OpenApprovals(ctx context.Context, session uuid.UUID) ([]WorkApproval, error) {
	return s.approvals(ctx, "q.outcome is null order by q.id", session)
}

func (s *Store) WorkApproval(ctx context.Context, session, id uuid.UUID) (WorkApproval, error) {
	found, err := s.approvals(ctx, "q.id = $2", session, id)
	if err == nil && len(found) == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return WorkApproval{}, err
	}
	return found[0], nil
}

func eventData(body []byte) (json.RawMessage, error) {
	var e struct{ Data json.RawMessage }
	err := json.Unmarshal(body, &e)
	return e.Data, err
}

// WorkEvent is an event of a session's work. In a list its data is brief.
type WorkEvent struct {
	Seq  int64
	Name string
	At   time.Time
	Data json.RawMessage
	// Omitted has the sizes of the fields that a list leaves out, and Dropped
	// of those that were not kept.
	Omitted, Dropped map[string]int
}

// listed sets the event's data from what a list read: the event's brief, or
// its body, which is shortened if it is from before briefs were stored.
func (e *WorkEvent) listed(body []byte) error {
	var shown brief
	if err := json.Unmarshal(body, &shown); err != nil {
		return err
	}
	if shown.Omitted == nil {
		shown.shorten(e.Name, false)
	}
	e.Data, e.Omitted, e.Dropped = json.RawMessage(shown.Data), shown.Omitted, shown.Dropped
	return nil
}

// WorkPageBytes is the most bytes of a page of events as lists show them,
// unless its only event is larger.
const WorkPageBytes = 1 << 20

// WorkEvents returns up to limit events of the work, in order, and whether
// there are more: the first ones after the position, or with last, the last
// ones before it. admit reserves room for the page before it is read.
func (s *Store) WorkEvents(ctx context.Context, id ActivityID, position int64, last bool, limit int, admit func(bytes int) error) ([]WorkEvent, bool, error) {
	sizes := `select seq, octet_length(coalesce(brief, body)) from session_events
		where session_id = $1 and stream_id = $2 and work = $3 and seq > $4 order by seq limit $5`
	if last {
		sizes = `select seq, octet_length(coalesce(brief, body)) from session_events
			where session_id = $1 and stream_id = $2 and work = $3 and seq < $4 order by seq desc limit $5`
	}
	rows, err := s.pool.Query(ctx, sizes, id.Session, id.Stream, id.Seq, position, limit+1)
	if err != nil {
		return nil, false, err
	}
	var first, end, total, seq, size int64
	taken, more := 0, false
	if _, err = pgx.ForEachRow(rows, []any{&seq, &size}, func() error {
		if more || taken == limit || taken > 0 && total+size > WorkPageBytes {
			more = true
			return nil
		}
		if taken == 0 {
			first, end = seq, seq
		}
		first, end = min(first, seq), max(end, seq)
		total += size
		taken++
		return nil
	}); err != nil || taken == 0 {
		return nil, false, err
	}
	if err = admit(int(total)); err != nil {
		return nil, false, err
	}
	rows, err = s.pool.Query(ctx, `select seq, name, received_at, coalesce(brief, body) from session_events
		where session_id = $1 and stream_id = $2 and work = $3 and seq between $4 and $5 order by seq`,
		id.Session, id.Stream, id.Seq, first, end)
	if err != nil {
		return nil, false, err
	}
	events, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (WorkEvent, error) {
		var e WorkEvent
		var body []byte
		err := row.Scan(&e.Seq, &e.Name, &e.At, &body)
		if err == nil {
			err = e.listed(body)
		}
		return e, err
	})
	return events, more, err
}

// WorkEvent returns the event of the work at the position with all that it
// has. admit reserves room for it before it is read.
func (s *Store) WorkEvent(ctx context.Context, id ActivityID, seq int64, admit func(bytes int) error) (WorkEvent, error) {
	const from = ` from session_events where session_id = $1 and stream_id = $2 and work = $3 and seq = $4`
	e := WorkEvent{Seq: seq}
	var size int
	var shown, body []byte
	err := s.pool.QueryRow(ctx, "select octet_length(body), coalesce(brief, '{}')"+from, id.Session, id.Stream, id.Seq, seq).Scan(&size, &shown)
	var listed, whole brief
	if err == nil {
		err = json.Unmarshal(shown, &listed)
	}
	if err == nil {
		for _, f := range listed.Folds {
			size += f.Len
		}
		err = admit(size)
	}
	if err == nil {
		err = s.pool.QueryRow(ctx, "select name, received_at, body"+from, id.Session, id.Stream, id.Seq, seq).Scan(&e.Name, &e.At, &body)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return WorkEvent{}, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(unfolded(body, listed.Folds), &whole)
	}
	e.Data, e.Dropped = json.RawMessage(whole.Data), whole.Dropped
	return e, err
}

// LastEvents returns the last events of each of the works, up to a page in
// all, which the last ones of the works fill first, and up to a quarter of a
// page for each. admit reserves room for all of them as the first is read.
func (s *Store) LastEvents(ctx context.Context, session uuid.UUID, works []Work, admit func(bytes int) error) (map[uuid.UUID][]WorkEvent, error) {
	ids, streams, starts := make([]uuid.UUID, len(works)), make([]uuid.UUID, len(works)), make([]int64, len(works))
	for i, w := range works {
		ids[i], streams[i], starts[i] = w.ID, w.Stream, w.Seq
	}
	rows, err := s.pool.Query(ctx, `select sum(size) over (), id, seq, name, received_at, body from (
			select listed.n, listed.id, last.*, sum(last.size) over (order by listed.n desc, last.seq desc) as total
			from unnest($2::uuid[], $3::uuid[], $4::bigint[]) with ordinality as listed(id, stream, start, n)
			cross join lateral (
				select * from (
					select seq, name, received_at, coalesce(brief, body) as body, octet_length(coalesce(brief, body)) as size,
						sum(octet_length(coalesce(brief, body))) over (order by seq desc) as within
					from session_events where session_id = $1 and stream_id = listed.stream and work = listed.start
					order by seq desc limit 1000) e
				where within <= $5 / 4) last) found
		where total <= $5 order by n, seq`, session, ids, streams, starts, WorkPageBytes)
	if err != nil {
		return nil, err
	}
	found := map[uuid.UUID][]WorkEvent{}
	var total int
	var id uuid.UUID
	var e WorkEvent
	var body []byte
	_, err = pgx.ForEachRow(rows, []any{&total, &id, &e.Seq, &e.Name, &e.At, &body}, func() error {
		var err error
		if len(found) == 0 {
			if err = admit(total); err != nil {
				return err
			}
		}
		if err = e.listed(body); err == nil {
			found[id] = append(found[id], e)
		}
		return err
	})
	return found, err
}
