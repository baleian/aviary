package store

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/turnrecord"
)

type ActivityEvent struct {
	Seq  int64
	Name string
	Body json.RawMessage
}

type envelope struct {
	Session string    `json:"session_id"`
	Harness uuid.UUID `json:"harness_id"`
	Work    *struct {
		Start int64
		Turn  uuid.UUID `json:"turn_id"`
	}
	Data   json.RawMessage
	Bodies []v1.Body
	// Reason is why the harness is gone.
	Reason string
}

var ErrActivityLimit = errors.New("session output grant exhausted")

// SaveActivity fences the whole batch. Only the returned position may be
// acknowledged to the Runner. Message patches and chunks stay in wire order.
func (s *Store) SaveActivity(ctx context.Context, r Receiver, events []ActivityEvent) (Receiver, error) {
	if len(events) == 0 {
		return r, nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return r, err
	}
	defer tx.Rollback(ctx)
	var turn uuid.UUID
	var required int64
	// Use the same lock order as prompt completion and session deletion.
	// In particular the first grant must see whether the prompt has settled.
	err = tx.QueryRow(ctx, `with parent as (
		select id from sessions where id = $1 and ended_at is null for no key update
		)
		select turn_id, required_through from session_receivers r join parent p on p.id = r.session_id
		where session_id = $1 and stream_id = $2 and control_seq = $3 and through = $4 and listening and harness_id = $5
		for update of r`,
		r.Session, r.ID, r.Control, r.Through, r.Harness).Scan(&turn, &required)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrChanged
	}
	if err != nil {
		return r, err
	}

	ended := false
	var reason string
	followUp := false
	parentRunning := false
	charges := make(map[int64]uuid.UUID)
	grants := make(map[uuid.UUID]*grant)
	truncated := make(map[int64]bool)
	rows := make([][]any, 0, len(events))
	var pieces segments
	for _, event := range events {
		if event.Name == turnrecord.BodyPiece {
			piece, err := turnrecord.PieceOf(event.Body)
			if err != nil || event.Seq != r.Through+1 || ended {
				return r, ErrChanged
			}
			// The turn that runs, or else the last one, pays for what is told
			// ahead of the event that says whose it is.
			g, err := grantOf(ctx, tx, grants, turn, turn)
			if err != nil {
				return r, err
			}
			// Without room the piece is lost, and so is what follows it. What
			// names the body says so.
			stored, err := storedBefore(ctx, tx, r, pieces, piece.ID, piece.Start)
			if err != nil {
				return r, err
			}
			if stored > piece.Start {
				return r, ErrChanged
			}
			if stored == piece.Start && g.hasRoom(len(event.Name)+len(event.Body)) {
				pieces.add(piece)
				g.added.Events++
				g.added.Bytes += int64(len(event.Name) + len(event.Body))
			}
			r.Through++
			continue
		}
		var e envelope
		// PostgreSQL has no NUL in what the harness names. The body keeps it.
		if event.Seq != r.Through+1 || json.Unmarshal(withoutNUL(event.Body), &e) != nil || e.Harness == uuid.Nil {
			return r, ErrChanged
		}
		if ended || e.Harness != r.Harness && event.Seq > required {
			return r, ErrChanged
		}
		ended = e.Harness == r.Harness && event.Name == "harness.ended"
		if ended && e.Reason == FailureOutputLimit {
			reason = e.Reason
		}
		origin := turn
		var work *int64
		if e.Work != nil {
			if e.Work.Start <= 0 || e.Work.Start > event.Seq {
				return r, ErrChanged
			}
			work = &e.Work.Start
			if e.Work.Turn != uuid.Nil {
				origin = e.Work.Turn
			} else if e.Work.Start == event.Seq {
				charges[e.Work.Start] = turn
			} else if existing, ok := charges[e.Work.Start]; ok {
				origin = existing
			} else {
				// An unassigned work keeps its original cap across later prompts.
				err = tx.QueryRow(ctx, `select charged_to from session_work where session_id = $1 and stream_id = $2 and start_seq = $3`, r.Session, r.ID, e.Work.Start).Scan(&origin)
				if err != nil {
					return r, err
				}
				charges[e.Work.Start] = origin
			}
		}
		g, err := grantOf(ctx, tx, grants, origin, turn)
		if err != nil {
			return r, err
		}
		body := event.Body
		cut := false
		if work != nil && (event.Name == "terminal.output" || event.Name == "terminal.update") {
			had, known := truncated[*work]
			if !known {
				err = tx.QueryRow(ctx, `select output_truncated from session_work where session_id = $1 and stream_id = $2 and start_seq = $3`,
					r.Session, r.ID, *work).Scan(&had)
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return r, err
				}
			}
			if body, truncated[*work], err = keptOutput(event, *work == event.Seq, had, g); err != nil {
				return r, err
			}
			if cut = truncated[*work] && !had; truncated[*work] {
				e.Bodies = slices.DeleteFunc(e.Bodies, func(b v1.Body) bool { return b.Field() == "output" })
			}
		}
		if body != nil {
			var bodies []byte
			for i, b := range e.Bodies {
				stored, err := storedBefore(ctx, tx, r, pieces, b.ID, b.End)
				if err != nil {
					return r, err
				}
				e.Bodies[i].Dropped = stored < b.End
			}
			if len(e.Bodies) > 0 {
				bodies, _ = json.Marshal(e.Bodies)
			}
			rows = append(rows, []any{r.Session, r.ID, event.Seq, e.Harness, work, event.Name, []byte(body), bodies})
			g.added.Events++
			g.added.Bytes += int64(len(event.Name) + len(body))
		}
		if e.Harness == r.Harness && !ended {
			switch event.Name {
			case "terminal.output":
				// Output from a long-lived terminal cannot keep renewing access.
			case "session.update", "context.update":
				// The title of the session, or how full its context is, tells
				// of no work.
			case "terminal.update":
				exited, err := updateTerminal(ctx, tx, r, event.Seq, e, origin)
				if err != nil {
					return r, err
				}
				followUp = followUp || exited
			default:
				followUp = true
				parentRunning = parentRunning || event.Name == "parent.running"
				if err := projectActivity(ctx, tx, r, event, e, origin); err != nil {
					return r, err
				}
			}
		}
		if cut {
			if _, err := tx.Exec(ctx, `update session_work set output_truncated = true
				where session_id = $1 and stream_id = $2 and start_seq = $3`, r.Session, r.ID, *work); err != nil {
				return r, err
			}
		}
		r.Through++
	}
	for id, g := range grants {
		// A settled turn's entry is the grant of the latest turn.
		if g.turn != id || g.added.Events == 0 {
			continue
		}
		if err := chargeActivity(ctx, tx, r.Session, g); err != nil {
			return r, err
		}
	}
	_, err = tx.CopyFrom(ctx, pgx.Identifier{"session_events"}, []string{"session_id", "stream_id", "seq", "harness_id", "work", "name", "body", "bodies"}, pgx.CopyFromRows(rows))
	if err != nil {
		return r, err
	}
	if len(pieces.names) > 0 {
		if _, err = tx.Exec(ctx, `insert into session_bodies (session_id, owner, body, start_byte, data, digest)
			select $1, $2, unnest($3::text[]), unnest($4::bigint[]), unnest($5::bytea[]), unnest($6::bytea[])`,
			r.Session, r.ID, pieces.names, pieces.offsets, pieces.bodies, pieces.digests); err != nil {
			return r, err
		}
	}
	if ended {
		if _, err = tx.Exec(ctx, `select aviary_lose_activity($1, nullif($2, ''))`, r.Session, reason); err != nil {
			return r, err
		}
		// Lock the session's status before the owner's storage, as turns do.
		if _, err = tx.Exec(ctx, `set constraints questions_changed immediate`); err != nil {
			return r, err
		}
	}
	err = tx.QueryRow(ctx, `update session_receivers r set through = $2, recover_by = case when $2 < required_through then recover_by end,
		busy = exists (select from session_work where session_id = r.session_id and ended_at is null)
		or exists (select from session_questions where session_id = r.session_id and outcome is null),
		model_until = case when $3 or $5 then null else model_until end,
		tail_until = case when $3 then null when $4 then now()+interval '2 seconds' else tail_until end
		where r.session_id = $1 returning busy, recover_by, coalesce(model_until > now(), false)`, r.Session, r.Through, ended, followUp, parentRunning).Scan(&r.Busy, &r.RecoverBy, &r.AwaitingModel)
	if err != nil {
		return r, err
	}
	if _, err = tx.Exec(ctx, `select aviary_release_generation($1, false)`, r.Session); err != nil {
		return r, err
	}
	r.CatchingUp = r.Through < required
	return r, tx.Commit(ctx)
}

// grant is what the background work of a turn may generate: what is stored of
// it, and what a batch adds.
type grant struct {
	turn          uuid.UUID
	stored, added Generation
}

// grantOf returns the grant for the work of the turn. A subagent's command can
// be told of just after the turn's work has settled: the latest turn, whose
// generation stays open, then takes it.
func grantOf(ctx context.Context, tx pgx.Tx, grants map[uuid.UUID]*grant, turn, latest uuid.UUID) (*grant, error) {
	if g := grants[turn]; g != nil {
		return g, nil
	}
	g := &grant{turn: turn}
	var settled bool
	err := tx.QueryRow(ctx, "select events, bytes, settled from session_generation where turn_id = $1", turn).
		Scan(&g.stored.Events, &g.stored.Bytes, &settled)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	if settled && turn != latest {
		if g, err = grantOf(ctx, tx, grants, latest, latest); err != nil {
			return nil, err
		}
	}
	grants[turn] = g
	return g, nil
}

// hasRoom reports whether the bytes are within three quarters of the grant,
// which is as much as output and long results get. The rest is for what the
// work says, asks and does next, and for how it ends.
func (g *grant) hasRoom(bytes int) bool {
	return 4*(g.stored.Bytes+g.added.Bytes+int64(bytes)) <= 3*MaxTurnBytes
}

// storedBefore returns how much of the body is stored, or is among the pieces
// that are about to be, counting only pieces that begin before the position.
func storedBefore(ctx context.Context, tx pgx.Tx, r Receiver, pieces segments, id string, position int64) (int64, error) {
	for n, name := range slices.Backward(pieces.names) {
		if name == id && pieces.offsets[n] < position {
			return pieces.offsets[n] + int64(len(pieces.bodies[n])), nil
		}
	}
	var end int64
	err := tx.QueryRow(ctx, `select coalesce(max(start_byte + octet_length(data)), 0) from (
		select start_byte, data from session_bodies where session_id = $1 and owner = $2 and body = $3 and start_byte < $4
		order by start_byte desc limit 1) last`, r.Session, r.ID, id, position).Scan(&end)
	return end, err
}

// keptOutput returns what to store of an event of a command, or nil for
// nothing, and whether output of the command is left out by now, as it was
// before if truncated. A command can print for as long as it runs. After the
// first output that has no room, only the end of the command is stored, so
// that its output has no gap.
func keptOutput(event ActivityEvent, first, truncated bool, g *grant) (json.RawMessage, bool, error) {
	if !truncated && 4*(g.stored.Events+g.added.Events+1) <= 3*MaxTurnEvents && g.hasRoom(len(event.Name)+len(event.Body)) {
		return event.Body, false, nil
	}
	if event.Name == "terminal.output" {
		return nil, true, nil
	}
	var body, data map[string]json.RawMessage
	if json.Unmarshal(event.Body, &body) != nil || json.Unmarshal(body["data"], &data) != nil {
		return nil, false, ErrChanged
	}
	if _, printed := data["output"]; !printed && !truncated {
		return event.Body, false, nil
	}
	if exit := data["exitStatus"]; !first && (exit == nil || string(exit) == "null") {
		return nil, true, nil
	}
	delete(data, "output")
	var err error
	if body["data"], err = json.Marshal(data); err != nil {
		return nil, false, err
	}
	kept, err := json.Marshal(body)
	return kept, true, err
}

// chargeActivity counts what the batch adds to the grant.
func chargeActivity(ctx context.Context, tx pgx.Tx, session uuid.UUID, g *grant) error {
	var root uuid.UUID
	var first bool
	err := tx.QueryRow(ctx, `insert into session_generation as g(turn_id, session_id, root_id, events, bytes)
		select id, session_id, coalesce(root_turn_id, id), $3, $4 from turns
		where id = $1 and session_id = $2 and execution_id is not null and $3::bigint <= $5 and $4::bigint <= $6
		on conflict (turn_id) do update set events = g.events+$3, bytes = g.bytes+$4
		where not g.settled and g.events+$3 <= $5 and g.bytes+$4 <= $6
		returning root_id, events = $3`, g.turn, session, g.added.Events, g.added.Bytes, MaxTurnEvents, MaxTurnBytes).Scan(&root, &first)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrActivityLimit
	}
	if err != nil {
		return err
	}
	if first {
		// A new root has a foreground grant only while the prompt is open.
		tag, err := tx.Exec(ctx, `insert into delegation_budgets as b(root_id, calls, outstanding)
		select $1, 0, case when ended_at is null then 2 else 1 end from turns where id = $6
		on conflict (root_id) do update set outstanding = b.outstanding+1
		where b.events+(b.outstanding+b.unconfirmed+1)*$2::bigint <= $4
		and b.bytes+(b.outstanding+b.unconfirmed+1)*$3::bigint <= $5`,
			root, MaxTurnEvents, MaxTurnBytes, MaxTurnEvents*rootGrants, MaxTurnBytes*rootGrants, g.turn)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrActivityLimit
		}
	}
	_, err = tx.Exec(ctx, `select aviary_output($1, $2, 0)`, g.turn, g.added.Bytes)
	return err
}

func projectActivity(ctx context.Context, tx pgx.Tx, r Receiver, event ActivityEvent, e envelope, origin uuid.UUID) error {
	switch event.Name {
	case "parent.running", "parent.idle":
		// Autonomous activity has no known parent prompt. It holds the same
		// receiver and generation as other work, without delegating authority.
		var data struct {
			StopReason   string
			Capabilities struct{ Cancel *struct{} }
			Usage        *Usage
		}
		if e.Work == nil || e.Work.Turn != uuid.Nil || e.Session == "" || json.Unmarshal(e.Data, &data) != nil {
			return ErrChanged
		}
		if event.Name == "parent.running" {
			if e.Work.Start != event.Seq {
				return ErrChanged
			}
			id, err := uuid.NewV7()
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `insert into session_work(session_id, stream_id, start_seq, id, charged_to, parent, cancellable, state)
				values ($1, $2, $3, $4, $5, $6, $7, 'running')`,
				r.Session, r.ID, event.Seq, id, origin, e.Session, data.Capabilities.Cancel != nil)
			return err
		}
		// A harness need not tell the usage.
		used := make([]any, 6)
		if u := data.Usage; u != nil {
			used = []any{u.TotalTokens, u.InputTokens, u.OutputTokens, u.ThoughtTokens, u.CachedReadTokens, u.CachedWriteTokens}
		}
		tag, err := tx.Exec(ctx, `update session_work set state = 'idle', stop_reason = nullif($5, ''), ended_at = now(),
				total_tokens = $6, input_tokens = $7, output_tokens = $8,
				thought_tokens = $9, cached_read_tokens = $10, cached_write_tokens = $11
			where session_id = $1 and stream_id = $2 and start_seq = $3 and parent = $4 and ended_at is null`,
			append([]any{r.Session, r.ID, e.Work.Start, e.Session, data.StopReason}, used...)...)
		if err == nil && tag.RowsAffected() != 1 {
			return ErrChanged
		}
		if err == nil && data.Usage != nil {
			_, err = tx.Exec(ctx, "select aviary_add_usage($1, $2, $3, $4, $5, $6, $7)", append([]any{r.Session}, used...)...)
		}
		return err
	case "subagent.update":
		return updateChild(ctx, tx, r, event.Seq, e, origin)
	case "approval.requested", "approval.resolved":
		var data struct {
			ID, Outcome string
			Option      string `json:"option_id"`
		}
		if json.Unmarshal(e.Data, &data) != nil {
			return ErrChanged
		}
		seq, err := strconv.ParseInt(data.ID, 10, 64)
		if err != nil || seq < 1 {
			return ErrChanged
		}
		if event.Name == "approval.requested" {
			if seq != event.Seq {
				return ErrChanged
			}
			var work *int64
			if e.Work != nil {
				work = &e.Work.Start
			}
			id, err := uuid.NewV7()
			if err != nil {
				return err
			}
			asks := asksFor(e.Data)
			_, err = tx.Exec(ctx, `insert into session_questions(session_id, stream_id, request_seq, id, work, tool_kind, title, description)
				values ($1, $2, $3, $4, $5, nullif(left($6::text, 200), ''), nullif(left($7::text, 200), ''), nullif(left($8::text, 200), ''))`,
				r.Session, r.ID, seq, id, work, asks.ToolKind, asks.Title, asks.Description)
			return err
		}
		tag, err := tx.Exec(ctx, `update session_questions set outcome = $4
		where session_id = $1 and stream_id = $2 and request_seq = $3 and outcome is null
		and ($4 = 'cancelled' or ($4 = 'selected' and option_id = $5))`, r.Session, r.ID, seq, data.Outcome, data.Option)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrChanged
		}
	}
	return nil
}

func updateChild(ctx context.Context, tx pgx.Tx, r Receiver, seq int64, e envelope, origin uuid.UUID) error {
	var data struct {
		Child        string `json:"sessionId"`
		Title        json.RawMessage
		Description  json.RawMessage
		Capabilities json.RawMessage
		State        json.RawMessage
	}
	if json.Unmarshal(e.Data, &data) != nil || data.Child == "" {
		return ErrChanged
	}
	// Subagent updates are patches. Only an explicit null clears a field.
	var title, description *string
	if data.Title != nil && json.Unmarshal(data.Title, &title) != nil ||
		data.Description != nil && json.Unmarshal(data.Description, &description) != nil {
		return ErrChanged
	}
	var status struct{ State, StopReason string }
	if data.State != nil {
		if string(data.State) == "null" {
			status.State = "unknown"
		} else if json.Unmarshal(data.State, &status) != nil {
			return ErrChanged
		}
	}
	var cancel *bool
	if data.Capabilities != nil {
		var caps struct{ Cancel *struct{} }
		if json.Unmarshal(data.Capabilities, &caps) != nil {
			return ErrChanged
		}
		supported := caps.Cancel != nil
		cancel = &supported
	}
	var supported bool
	err := tx.QueryRow(ctx, `insert into session_children as c(session_id, harness_id, child, title, description, cancellable)
		values ($1, $2, $3, $4, $5, coalesce($6, false))
		on conflict (session_id, harness_id, md5(child)) do update
		set title = case when $7 then excluded.title else c.title end,
		description = case when $8 then excluded.description else c.description end,
		cancellable = coalesce($6, c.cancellable)
		where c.child = $3 returning title, description, cancellable`, r.Session, r.Harness, data.Child, title, description, cancel,
		data.Title != nil, data.Description != nil).Scan(&title, &description, &supported)
	if err != nil || e.Work == nil {
		return err
	}
	state := status.State
	if e.Work.Start == seq {
		if state != "running" && state != "requires_action" {
			return ErrChanged
		}
		id, err := uuid.NewV7()
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `insert into session_work(session_id, stream_id, start_seq, id, turn_id, child, title, description, cancellable, state, charged_to)
		values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`, r.Session, r.ID, seq, id, optionalID(e.Work.Turn), data.Child, title, description, supported, state, origin)
		return err
	}
	tag, err := tx.Exec(ctx, `update session_work set title = $5, cancellable = $6, state = coalesce(nullif($7, ''), state),
		stop_reason = nullif($8, ''), ended_at = case when $7 = 'idle' then now() end, description = $10
		where session_id = $1 and stream_id = $2 and start_seq = $3 and child = $4 and ended_at is null
		and turn_id is not distinct from $9`, r.Session, r.ID, e.Work.Start, data.Child, title, supported, state, status.StopReason,
		optionalID(e.Work.Turn), description)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrChanged
	}
	return nil
}

// A terminal may outlive both its tool call and the turn. Its output stays
// in session_events. Only changes to the live handle need a row update.
func updateTerminal(ctx context.Context, tx pgx.Tx, r Receiver, seq int64, e envelope, origin uuid.UUID) (bool, error) {
	var patch struct {
		TerminalID   string
		Command      json.RawMessage
		Capabilities json.RawMessage
		ExitStatus   *struct{}
	}
	if e.Work == nil || e.Session == "" || json.Unmarshal(e.Data, &patch) != nil || patch.TerminalID == "" {
		return false, ErrChanged
	}
	var title *string
	if patch.Command != nil && json.Unmarshal(patch.Command, &title) != nil {
		return false, ErrChanged
	}
	var caps struct{ Cancel *struct{} }
	if patch.Capabilities != nil && json.Unmarshal(patch.Capabilities, &caps) != nil {
		return false, ErrChanged
	}
	exited := patch.ExitStatus != nil
	if e.Work.Start == seq {
		if exited {
			return false, ErrChanged
		}
		id, err := uuid.NewV7()
		if err != nil {
			return false, err
		}
		_, err = tx.Exec(ctx, `insert into session_work(session_id, stream_id, start_seq, id, turn_id, charged_to,
			terminal_session, terminal_id, title, cancellable, state)
			values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, 'running')`,
			r.Session, r.ID, seq, id, optionalID(e.Work.Turn), origin, e.Session, patch.TerminalID, title, caps.Cancel != nil)
		return false, err
	}
	if !exited && patch.Capabilities == nil && patch.Command == nil {
		return false, nil
	}
	tag, err := tx.Exec(ctx, `update session_work set title = case when $6 then $7 else title end,
		cancellable = case when $8 then false when $9 then $10 else cancellable end,
		state = case when $8 then 'idle' else state end, ended_at = case when $8 then now() end
		where session_id = $1 and stream_id = $2 and start_seq = $3 and terminal_session = $4 and terminal_id = $5
		and ended_at is null and turn_id is not distinct from $11`, r.Session, r.ID, e.Work.Start, e.Session, patch.TerminalID,
		patch.Command != nil, title, exited, patch.Capabilities != nil, caps.Cancel != nil, optionalID(e.Work.Turn))
	if err == nil && tag.RowsAffected() != 1 {
		return false, ErrChanged
	}
	return exited, err
}
