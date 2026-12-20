package store

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"aviary/supervisor/internal/store/internal/db"
	"aviary/supervisor/internal/turnrecord"
)

// A History page and its active turns come from the same database snapshot.
type History struct {
	Turns    []Turn
	Names    map[Person]string
	Messages map[uuid.UUID]json.RawMessage
	Items    map[uuid.UUID][]json.RawMessage
	Active   map[uuid.UUID]*ActiveHistory
	Total    int
	More     bool
}

// ActiveHistory holds the prefix needed to merge live output. A status-only
// page needs just the questions that are still waiting for an answer.
type ActiveHistory struct {
	Turn     Turn
	Items    []turnrecord.Item
	Requests []turnrecord.Request
}

// TurnPosition locates a task without fetching its failure or other bodies.
func (s *Store) TurnPosition(ctx context.Context, agent, id uuid.UUID) (uuid.UUID, int, error) {
	row, err := s.queries.GetTurnPosition(ctx, db.GetTurnPositionParams{AgentID: agent, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return row.SessionID, int(row.Seq), err
}

// HistoryQuery selects whole turns newest first. By default the first
// match is included even if its stored bodies alone exceed Budget.
type HistoryQuery struct {
	Before, Limit, Budget    int
	Messages, Items, Details bool
	Tasks                    *TaskList
	RequireFit               bool
	// Admit runs before any body is loaded. It must not wait inside the snapshot.
	Admit func(bytes int64) error
}

// TaskList selects by status time. Pass uuid.Nil to History to include
// all sessions of the agent.
type TaskList struct {
	AgentID uuid.UUID
	States  []string
	Since   *time.Time
	Before  *TaskCursor
}

// TaskCursor keeps the page boundary even if the task changes state or disappears.
type TaskCursor struct {
	At      time.Time
	Session uuid.UUID
	Seq     int
}

// ErrHistoryBudget lets a caller wait outside the snapshot and retry
// without RequireFit before loading an oversized first turn.
var ErrHistoryBudget = errors.New("first turn exceeds history budget")

// Waiting distinguishes a running turn that needs input in a history filter.
const Waiting = "waiting"

func (s *Store) History(ctx context.Context, session uuid.UUID, query HistoryQuery) (History, error) {
	return s.history(ctx, session, query, true)
}

func (s *Store) history(ctx context.Context, session uuid.UUID, query HistoryQuery, publish bool) (History, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return History{}, err
	}
	defer tx.Rollback(ctx)
	// Publish outside the snapshot and reselect once, before admitting any
	// bodies. A finish holding the row can still commit or roll back.
	reselect := func(ids []uuid.UUID) (History, error) {
		if err := tx.Rollback(ctx); err != nil {
			return History{}, err
		}
		if err := s.queries.PublishQuarantines(ctx, ids); err != nil {
			return History{}, err
		}
		return s.history(ctx, session, query, false)
	}
	q := s.queries.WithTx(tx)
	var page History
	var keys []uuid.UUID
	if tasks := query.Tasks; tasks != nil {
		params := db.TaskWindowParams{
			AgentID: tasks.AgentID, SessionID: session, AllContexts: session == uuid.Nil,
			Count: int32(query.Limit), States: tasks.States, Since: tasks.Since,
			IncludesCompleted: tasks.States == nil || slices.Contains(tasks.States, TurnCompleted),
		}
		if c := tasks.Before; c != nil {
			params.BeforeAt, params.BeforeSession, params.BeforeSeq = &c.At, c.Session, int32(c.Seq)
		}
		selected, err := q.TaskWindow(ctx, params)
		if errors.Is(err, pgx.ErrNoRows) {
			return page, tx.Commit(ctx)
		}
		if err != nil {
			return History{}, err
		}
		if publish && len(selected.Due) > 0 {
			return reselect(selected.Due)
		}
		keys, page.Total = selected.Ids, int(selected.Total)
		if len(keys) == 0 {
			return page, tx.Commit(ctx)
		}
	}
	window, err := q.HistoryWindow(ctx, db.HistoryWindowParams{
		SessionID: session, Before: int32(query.Before), Count: int32(query.Limit), Budget: int64(query.Budget),
		TaskIds: keys, Messages: query.Messages, Items: query.Items, Details: query.Details,
	})
	if err != nil {
		return History{}, err
	}
	if publish && len(window.Due) > 0 {
		return reselect(window.Due)
	}
	if query.RequireFit && window.Bytes > int64(query.Budget) {
		return History{}, ErrHistoryBudget
	}
	if query.Admit != nil {
		if err := query.Admit(window.Bytes); err != nil {
			return History{}, err
		}
	}
	page.More = len(window.Ids) < len(keys)
	ids := window.Ids
	if len(ids) == 0 {
		return page, tx.Commit(ctx)
	}
	// Use the same transaction time as TaskWindow even if a stop expires
	// between selecting a page and reading its bodies.
	if err := page.readTurns(ctx, q, ids, query, window.ObservedAt); err != nil {
		return History{}, err
	}
	if err := page.readActive(ctx, q, query.Items); err != nil {
		return History{}, err
	}
	if query.Items {
		page.Items, err = itemsOf(ctx, tx, ids, page.Active)
		if err != nil {
			return History{}, err
		}
	}
	return page, tx.Commit(ctx)
}

func (page *History) readActive(ctx context.Context, q *db.Queries, items bool) error {
	var active []uuid.UUID
	for _, turn := range page.Turns {
		if turn.EndedAt != nil || turn.State == TurnQueued {
			continue
		}
		if !items && (turn.WaitingSince == nil || turn.CancelRequestedAt != nil || turn.Failure != nil) {
			continue
		}
		if page.Active == nil {
			page.Active = make(map[uuid.UUID]*ActiveHistory)
		}
		page.Active[turn.ID] = &ActiveHistory{Turn: turn}
		active = append(active, turn.ID)
	}
	if len(active) == 0 {
		return nil
	}
	rows, err := q.ListHistoryRequests(ctx, db.ListHistoryRequestsParams{Ids: active, Items: items})
	if err != nil {
		return err
	}
	for len(rows) > 0 {
		current := page.Active[rows[0].TurnID]
		n := 1
		for n < len(rows) && rows[n].TurnID == current.Turn.ID {
			n++
		}
		current.Requests, err = requestsFrom(rows[:n])
		if err != nil {
			return err
		}
		rows = rows[n:]
	}
	return nil
}

// WaitingRequestIDs rechecks a whole page without loading the bodies again.
func (s *Store) WaitingRequestIDs(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID][]string, error) {
	rows, err := s.queries.WaitingRequestIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	waiting := make(map[uuid.UUID][]string, len(ids))
	for _, r := range rows {
		waiting[r.TurnID] = append(waiting[r.TurnID], r.RequestID)
	}
	return waiting, nil
}

func (page *History) readTurns(ctx context.Context, q *db.Queries, ids []uuid.UUID, query HistoryQuery, at time.Time) error {
	page.Turns = make([]Turn, 0, len(ids))
	if query.Messages {
		page.Messages = make(map[uuid.UUID]json.RawMessage, len(ids))
	}
	if query.Details {
		rows, err := q.ListHistoryTurns(ctx, db.ListHistoryTurnsParams{Ids: ids, Messages: query.Messages})
		if err != nil {
			return err
		}
		page.Names = make(map[Person]string)
		for _, row := range rows {
			turn := turnFromAt(row.Turn, at)
			page.Turns = append(page.Turns, turn)
			if row.Message != nil {
				page.Messages[turn.ID] = row.Message
			}
			if !turn.Sender.IsZero() {
				page.Names[turn.Sender] = row.SenderName
			}
			if turn.State == TurnCancelled && !turn.CancelledBy.IsZero() {
				page.Names[turn.CancelledBy] = row.CancellerName
			}
		}
		return nil
	}
	rows, err := q.ListTaskStatuses(ctx, db.ListTaskStatusesParams{Ids: ids, Messages: query.Messages})
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.Message != nil {
			page.Messages[r.ID] = r.Message
		}
		page.Turns = append(page.Turns, turnFromAt(db.Turn{
			ID: r.ID, SessionID: r.SessionID, Seq: r.Seq, State: r.State, CreatedAt: r.CreatedAt,
			StatusChangedAt: r.StatusChangedAt, DispatchedAt: r.DispatchedAt,
			StartedAt: r.StartedAt, EndedAt: r.EndedAt, WaitingSince: r.WaitingSince,
			CancelRequestedAt: r.CancelRequestedAt, FailureReason: r.FailureReason, FailureMessage: r.FailureMessage,
			ControlDeadline: r.ControlDeadline, ExecutionID: r.ExecutionID, CopiedAfterGrant: r.CopiedAfterGrant,
			OutcomeUnknown: r.OutcomeUnknown, RecordIncomplete: r.RecordIncomplete, LastOutputSeq: r.LastOutputSeq,
		}, at))
	}
	return nil
}

//go:embed items.sql
var listItems string

// Consume ordered rows directly. Only the current item's parts have to
// survive until the next position, even on a multi-turn page.
func readItems(ctx context.Context, conn db.DBTX, ids []uuid.UUID, consume func(uuid.UUID, []turnrecord.Item) error) error {
	if len(ids) == 0 {
		return nil
	}
	rows, err := conn.Query(ctx, listItems, ids)
	if err != nil {
		return err
	}
	var current uuid.UUID
	var turn pgtype.UUID
	var seq int32
	var messageID string
	var start int64
	var body []byte
	var parts []turnrecord.Item
	_, err = pgx.ForEachRow(rows, []any{&turn, &seq, &body, &messageID, &start}, func() error {
		id := uuid.UUID(turn.Bytes)
		if len(parts) > 0 && (id != current || int(seq) != parts[0].Seq) {
			if err := consume(current, parts); err != nil {
				return err
			}
			clear(parts)
			parts = parts[:0]
		}
		current = id
		parts = append(parts, turnrecord.Item{Seq: int(seq), Item: body, MessageID: messageID, StartAt: start})
		return nil
	})
	if err != nil {
		return err
	}
	if len(parts) > 0 {
		return consume(current, parts)
	}
	return nil
}

func itemsOf(ctx context.Context, conn db.DBTX, ids []uuid.UUID, active map[uuid.UUID]*ActiveHistory) (map[uuid.UUID][]json.RawMessage, error) {
	items := make(map[uuid.UUID][]json.RawMessage, len(ids))
	err := readItems(ctx, conn, ids, func(id uuid.UUID, parts []turnrecord.Item) error {
		item, err := turnrecord.Join(parts)
		if err != nil {
			return err
		}
		if current := active[id]; current != nil {
			current.Items = append(current.Items, item)
		} else {
			items[id] = append(items[id], item.Item)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return items, nil
}
