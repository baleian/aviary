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

// A History page and its active turn come from the same database snapshot.
type History struct {
	Turns    []Turn
	Names    map[Person]string
	Messages map[uuid.UUID]json.RawMessage
	Items    map[uuid.UUID][]json.RawMessage
	Active   *ActiveHistory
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
	Totals                   bool
	RequireFit               bool
	// Admit runs before any body is loaded. It must not wait inside the snapshot.
	Admit  func(bytes int64) error
	States []string
	Since  *time.Time
}

// ErrHistoryBudget lets a caller wait outside the snapshot and retry
// without RequireFit before loading an oversized first turn.
var ErrHistoryBudget = errors.New("first turn exceeds history budget")

// Waiting distinguishes a running turn that needs input in a history filter.
const Waiting = "waiting"

func (s *Store) History(ctx context.Context, session uuid.UUID, query HistoryQuery) (History, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return History{}, err
	}
	defer tx.Rollback(ctx)
	q := s.queries.WithTx(tx)
	window, err := q.HistoryWindow(ctx, db.HistoryWindowParams{
		SessionID: session, Before: int32(query.Before), Count: int32(query.Limit), Budget: int64(query.Budget),
		States: query.States, Since: query.Since, Totals: query.Totals,
		IncludesAllCompleted: query.Since == nil && (query.States == nil || slices.Contains(query.States, TurnCompleted)),
		Messages:             query.Messages, Items: query.Items, Details: query.Details,
	})
	if err != nil {
		return History{}, err
	}
	if query.RequireFit && window.Bytes > int64(query.Budget) {
		return History{}, ErrHistoryBudget
	}
	if query.Admit != nil {
		if err := query.Admit(window.Bytes); err != nil {
			return History{}, err
		}
	}
	page := History{Total: int(window.Total), More: window.More}
	ids := window.Ids
	if len(ids) == 0 {
		return page, tx.Commit(ctx)
	}
	if err := page.readTurns(ctx, q, ids, query); err != nil {
		return History{}, err
	}
	// Only one turn of a session can have a live output suffix.
	for _, turn := range page.Turns {
		if turn.EndedAt != nil || turn.State == TurnQueued {
			continue
		}
		requests := q.ListCheckpointRequests
		if !query.Items {
			if turn.WaitingSince == nil || turn.CancelRequestedAt != nil || turn.Failure != nil {
				break
			}
			requests = q.ListWaitingRequests
		}
		rows, err := requests(ctx, turn.ID)
		if err != nil {
			return History{}, err
		}
		page.Active = &ActiveHistory{Turn: turn}
		page.Active.Requests, err = requestsFrom(rows)
		if err != nil {
			return History{}, err
		}
		break
	}
	if query.Items {
		page.Items, err = itemsOf(ctx, tx, ids, page.Active)
		if err != nil {
			return History{}, err
		}
	}
	return page, tx.Commit(ctx)
}

func (page *History) readTurns(ctx context.Context, q *db.Queries, ids []uuid.UUID, query HistoryQuery) error {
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
			turn := turnFrom(row.Turn)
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
		page.Turns = append(page.Turns, turnFrom(db.Turn{
			ID: r.ID, SessionID: r.SessionID, Seq: r.Seq, State: r.State, CreatedAt: r.CreatedAt,
			StartedAt: r.StartedAt, EndedAt: r.EndedAt, WaitingSince: r.WaitingSince,
			CancelRequestedAt: r.CancelRequestedAt, FailureReason: r.FailureReason, FailureMessage: r.FailureMessage,
			ControlDeadline: r.ControlDeadline, ExecutionID: r.ExecutionID, CopiedAfterGrant: r.CopiedAfterGrant,
			OutcomeUnknown: r.OutcomeUnknown, RecordIncomplete: r.RecordIncomplete, LastOutputSeq: r.LastOutputSeq,
		}))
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

func itemsOf(ctx context.Context, conn db.DBTX, ids []uuid.UUID, active *ActiveHistory) (map[uuid.UUID][]json.RawMessage, error) {
	items := make(map[uuid.UUID][]json.RawMessage, len(ids))
	err := readItems(ctx, conn, ids, func(id uuid.UUID, parts []turnrecord.Item) error {
		item, err := turnrecord.Join(parts)
		if err != nil {
			return err
		}
		if active != nil && active.Turn.ID == id {
			active.Items = append(active.Items, item)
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
