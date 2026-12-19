package store

import (
	"context"
	_ "embed"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"aviary/supervisor/internal/store/internal/db"
	"aviary/supervisor/internal/turnrecord"
)

// A History page owns its messages and completed turns. Live output is
// read separately at a checkpoint that also includes the open requests.
type History struct {
	Turns    []Turn
	Messages map[uuid.UUID]json.RawMessage
	Items    map[uuid.UUID][]json.RawMessage
}

// History budgets stored JSON before fetching any bodies. The first turn
// always fits, even if it alone exceeds the budget.
func (s *Store) History(ctx context.Context, session uuid.UUID, before, limit, budget int) (History, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return History{}, err
	}
	defer tx.Rollback(ctx)
	q := s.queries.WithTx(tx)
	rows, err := q.ListHistory(ctx, db.ListHistoryParams{SessionID: session, Before: int32(before), Count: int32(limit), Budget: int64(budget)})
	if err != nil {
		return History{}, err
	}
	page := History{Turns: make([]Turn, len(rows))}
	ids := make([]uuid.UUID, len(rows))
	ended := make([]uuid.UUID, 0, len(rows))
	for i, row := range rows {
		page.Turns[i] = turnFrom(row)
		ids[i] = row.ID
		if row.EndedAt != nil {
			ended = append(ended, row.ID)
		}
	}
	if len(ids) == 0 {
		return page, tx.Commit(ctx)
	}
	if page.Messages, err = messagesOf(ctx, q, ids); err != nil {
		return History{}, err
	}
	if page.Items, err = itemsOf(ctx, tx, ended); err != nil {
		return History{}, err
	}
	return page, tx.Commit(ctx)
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

func itemsOf(ctx context.Context, conn db.DBTX, ids []uuid.UUID) (map[uuid.UUID][]json.RawMessage, error) {
	items := make(map[uuid.UUID][]json.RawMessage, len(ids))
	err := readItems(ctx, conn, ids, func(id uuid.UUID, parts []turnrecord.Item) error {
		item, err := turnrecord.Join(parts)
		if err != nil {
			return err
		}
		items[id] = append(items[id], item.Item)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return items, nil
}
