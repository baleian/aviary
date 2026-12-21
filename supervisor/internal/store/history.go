package store

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/store/internal/db"
	"aviary/supervisor/internal/turnrecord"
)

// A History page and its active turns come from the same database snapshot.
type History struct {
	Turns  []Turn
	Cards  map[uuid.UUID]*Card
	Active map[uuid.UUID]*ActiveHistory
	Total  int
	More   bool
}

// ActiveHistory holds the requests needed to resume a complete prefix.
type ActiveHistory struct {
	Turn     Turn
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
		CardItems: CardItemLimit, CardBytes: CardBytes, TaskIds: keys, Messages: query.Messages, Items: query.Items, Details: query.Details,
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
	rows, err := q.ListTurnCards(ctx, db.ListTurnCardsParams{TaskIds: ids, History: true, OmitInput: !query.Messages, OmitData: !query.Details})
	if err != nil {
		return History{}, err
	}
	cards := cardsFrom(rows)
	if query.Items {
		if err := readCards(ctx, tx, cards, 0); err != nil {
			return History{}, err
		}
	}
	page.Cards = make(map[uuid.UUID]*Card, len(cards))
	waiting := make(map[uuid.UUID]*Card)
	var extra []extraItem
	for i := range cards {
		c := &cards[i]
		page.Cards[c.ID] = c
		page.Turns = append(page.Turns, c.Turn)
		if query.Items && c.LastMessageItem > len(c.Items) {
			extra = append(extra, extraItem{c, c.LastMessageItem})
		}
		if query.Items && c.LastSurfaceItem > len(c.Items) && c.previousSurface <= len(c.Items) {
			extra = append(extra, extraItem{c, c.LastSurfaceItem})
		}
		if c.EndedAt != nil || c.State == TurnQueued {
			continue
		}
		// Only a complete prefix can seed a live record. Bound even the
		// requests that have been answered but not yet confirmed.
		if !query.Items || c.Partial() || slices.Contains(window.Partial, c.ID) {
			if c.WaitingSince != nil && c.CancelRequestedAt == nil && c.Failure == nil {
				waiting[c.ID] = c
			}
			continue
		}
		if page.Active == nil {
			page.Active = make(map[uuid.UUID]*ActiveHistory)
		}
		page.Active[c.ID] = &ActiveHistory{Turn: c.Turn}
	}
	if err := cardQuestions(ctx, q, 0, waiting); err != nil {
		return History{}, err
	}
	for _, c := range waiting {
		for i := range c.Waiting {
			r := &c.Waiting[i]
			if r.ItemSeq > len(c.Items) {
				extra = append(extra, extraItem{c, r.ItemSeq})
			} else if r.Surface == "" {
				r.Question = c.Items[r.ItemSeq-1].Item
			}
		}
	}
	if err := readExtra(ctx, tx, extra); err != nil {
		return History{}, err
	}
	if err := page.readActive(ctx, q); err != nil {
		return History{}, err
	}
	return page, tx.Commit(ctx)
}

type extraItem struct {
	card *Card
	seq  int
}

// Include the final message, result surface and oldest open question even
// when tools filled the page. Keep them separate from the numbered prefix.
func readExtra(ctx context.Context, tx pgx.Tx, extra []extraItem) error {
	if len(extra) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(extra))
	seqs := make([]int32, len(extra))
	for i, e := range extra {
		ids[i], seqs[i] = e.card.ID, int32(e.seq)
	}
	rows, err := tx.Query(ctx, `select k.n, i.item, i.sources::text,
		coalesce((select p.seq from turn_items p where p.turn_id=i.turn_id and p.seq<i.seq
		and p.item::text='{"type":"message"}' order by p.seq desc limit 1),0)
		from unnest($1::uuid[],$2::int[]) with ordinality k(id,seq,n)
		join turn_items i on i.turn_id=k.id and i.seq=k.seq`, ids, seqs)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var n, previous int
		var header, manifest []byte
		if err := rows.Scan(&n, &header, &manifest, &previous); err != nil {
			return err
		}
		c, seq := extra[n-1].card, extra[n-1].seq
		if err := c.append(seq, "", header, manifest); err != nil {
			return err
		}
		last := len(c.Items) - 1
		item := c.Items[last]
		c.Items = c.Items[:last]
		if seq == c.LastMessageItem {
			c.Final = item.Item
			c.Earlier = previous > len(c.Items)
		} else if seq == c.LastSurfaceItem {
			c.SingleSurface = item.Item
		} else {
			c.Waiting[0].Question = item.Item
		}
	}
	if rows.Err() != nil {
		return rows.Err()
	}
	if int(rows.CommandTag().RowsAffected()) != len(ids) {
		return turnrecord.ErrConflict
	}
	return nil
}

func (page *History) readActive(ctx context.Context, q *db.Queries) error {
	var active []uuid.UUID
	for id := range page.Active {
		active = append(active, id)
	}
	if len(active) == 0 {
		return nil
	}
	rows, err := q.ListHistoryRequests(ctx, active)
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

func itemsOf(ctx context.Context, conn db.DBTX, ids []uuid.UUID) (map[uuid.UUID][]json.RawMessage, error) {
	items := make(map[uuid.UUID][]json.RawMessage, len(ids))
	err := readItems(ctx, conn, ids, 0, func(saved storedItem) error {
		id := saved.turn
		item, err := saved.item()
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

// PublicMessages reads a page of field references, never tool calls,
// private thoughts or the bytes that the references identify.
func (s *Store) PublicMessages(ctx context.Context, session, id uuid.UUID, after, before int) ([][]v1.Excerpt, error) {
	const query = `select i.seq,i.sources::text from turn_items i
		where i.turn_id=$1 and i.seq>$2 and i.seq<$3 and i.item::text='{"type":"message"}'
		and exists (select from turns t join turn_items last on last.turn_id=t.id
			where t.id=$1 and t.session_id=$4 and last.seq=$3 and last.item::text='{"type":"message"}')
		order by i.seq limit $5`
	return s.publicFiles(ctx, id, query, []string{"text", "content", "content.data"}, id, after, before, session, CardItemLimit)
}

// A previously drawn surface can change. Check the revision after each
// batch, including the last empty one, before publishing its links.
func (s *Store) PublicSurfaces(ctx context.Context, session, id uuid.UUID, after int, revision int64) ([][]v1.Excerpt, error) {
	const query = `select i.seq,i.sources::text from turn_items i join turns t on t.id=i.turn_id
		where i.turn_id=$1 and i.seq>$2 and t.session_id=$3 and i.item::text like '{"id":%,"type":"surface"}'
		order by i.seq limit $4`
	page, err := s.publicFiles(ctx, id, query, []string{"messages"}, id, after, session, CardItemLimit)
	if err != nil {
		return nil, err
	}
	var current int64
	if err := s.pool.QueryRow(ctx, "select record_revision from turns where id=$1 and session_id=$2", id, session).Scan(&current); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if current != revision {
		return nil, ErrChanged
	}
	return page, nil
}

func (s *Store) publicFiles(ctx context.Context, id uuid.UUID, query string, fields []string, args ...any) ([][]v1.Excerpt, error) {
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var page [][]v1.Excerpt
	for rows.Next() {
		var seq int
		var data []byte
		if err := rows.Scan(&seq, &data); err != nil {
			return nil, err
		}
		var versions map[string]fieldVersion
		if json.Unmarshal(data, &versions) != nil {
			return nil, turnrecord.ErrConflict
		}
		var refs []v1.Excerpt
		for _, name := range fields {
			if v, ok := versions[name]; ok && v.End > 0 {
				refs = append(refs, v1.Excerpt{Source: v1.Source{TurnID: id.String(), Item: seq, Field: name, Generation: v.Generation, End: v.End}, Format: v.Format})
			}
		}
		if len(refs) == 0 {
			return nil, turnrecord.ErrConflict
		}
		page = append(page, refs)
	}
	return page, rows.Err()
}
