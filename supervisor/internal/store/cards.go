package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/store/internal/db"
	"aviary/supervisor/internal/turnrecord"
)

// A card contains display values only. Never resume a writer from this view.
type Card struct {
	Media map[int]string
	Turn
	Revision                         int64
	SenderName, CancellerName        string
	ParentSession                    uuid.UUID
	Message                          json.RawMessage
	Items                            []turnrecord.Item
	Sources                          []v1.Source
	Excerpts                         []v1.Excerpt
	NextItem, LastMessageItem        int
	Waiting                          []turnrecord.Request
	Final                            json.RawMessage
	Earlier                          bool
	LastSurfaceItem, previousSurface int
	SingleSurface                    json.RawMessage
}

func cardTurn(r db.ListTurnCardsRow) db.Turn {
	return db.Turn{
		ID: r.ID, SessionID: r.SessionID, Seq: r.Seq, State: r.State, CreatedAt: r.CreatedAt,
		StatusChangedAt: r.StatusChangedAt, DispatchedAt: r.DispatchedAt, StartedAt: r.StartedAt,
		EndedAt: r.EndedAt, WaitingSince: r.WaitingSince, CancelRequestedAt: r.CancelRequestedAt,
		StopReason: r.StopReason, FailureReason: r.FailureReason, FailureMessage: &r.FailureMessage, FailureData: r.FailureData,
		TotalTokens: r.TotalTokens, InputTokens: r.InputTokens, OutputTokens: r.OutputTokens, ThoughtTokens: r.ThoughtTokens,
		CachedReadTokens: r.CachedReadTokens, CachedWriteTokens: r.CachedWriteTokens,
		SenderIssuer: r.SenderIssuer, SenderSubject: r.SenderSubject, CancelledByIssuer: r.CancelledByIssuer, CancelledBySubject: r.CancelledBySubject,
		RecordIncomplete: r.RecordIncomplete, ForgottenAt: r.ForgottenAt, ForgottenAfter: r.ForgottenAfter, ControlDeadline: r.ControlDeadline,
		ExecutionID: r.ExecutionID, OutcomeUnknown: r.OutcomeUnknown,
		LastOutputSeq: r.LastOutputSeq, RecordedSeq: r.RecordedSeq, GeneratedBytes: r.GeneratedBytes,
		ParentTurnID: r.ParentTurnID, RootTurnID: r.RootTurnID,
	}
}

func dueCards(rows []db.ListTurnCardsRow) []uuid.UUID {
	var due []uuid.UUID
	for _, row := range rows {
		if quarantineDue(cardTurn(row), row.ObservedAt) {
			due = append(due, row.ID)
		}
	}
	return due
}

// Cards selects the turns, their item prefixes and open questions at one
// instant. admit must not wait inside the snapshot.
func (s *Store) Cards(ctx context.Context, session uuid.UUID, before, limit int, admit func(count int) error) ([]Card, error) {
	for publish := true; ; publish = false {
		tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		if err != nil {
			return nil, err
		}
		defer tx.Rollback(ctx)
		q := s.queries.WithTx(tx)
		rows, err := q.ListTurnCards(ctx, db.ListTurnCardsParams{SessionIds: []uuid.UUID{session}, Before: int64(before), Count: int32(limit), History: true})
		if err != nil {
			return nil, err
		}
		if due := dueCards(rows); publish && len(due) > 0 {
			if err := tx.Rollback(ctx); err != nil {
				return nil, err
			}
			if err := s.queries.PublishQuarantines(ctx, due); err != nil {
				return nil, err
			}
			continue
		}
		if admit != nil {
			if err := admit(len(rows)); err != nil {
				return nil, err
			}
		}
		cards := cardsFrom(rows)
		if err := readCards(ctx, tx, cards, 0); err != nil {
			return nil, err
		}
		for i := range cards {
			c := &cards[i]
			if c.WaitingSince != nil && c.CancelRequestedAt == nil && c.Failure == nil {
				if err := cardQuestions(ctx, q, 0, map[uuid.UUID]*Card{c.ID: c}); err != nil {
					return nil, err
				}
			}
		}
		return cards, tx.Commit(ctx)
	}
}

func cardsFrom(rows []db.ListTurnCardsRow) []Card {
	cards := make([]Card, len(rows))
	for i, row := range rows {
		c := &cards[i]
		c.Turn = turnFromAt(cardTurn(row), row.ObservedAt)
		c.SenderName, c.CancellerName = row.SenderName, row.CancellerName
		if row.ParentSessionID != nil {
			c.ParentSession = *row.ParentSessionID
		}
		c.Revision = row.RecordRevision
		c.LastMessageItem = int(row.LastMessageItem)
		if len(row.ResultSurfaces) > 0 {
			c.LastSurfaceItem = int(row.ResultSurfaces[0])
			if len(row.ResultSurfaces) > 1 {
				c.previousSurface = int(row.ResultSurfaces[1])
			}
		}
		c.Message = row.Message
		if row.MessageBytes > 0 && row.Message == nil {
			preview := map[string]any{"role": "ROLE_USER", "parts": []map[string]string{{"text": row.Preview}}}
			if row.PreviewMessageID != "" {
				preview["messageId"] = row.PreviewMessageID
			}
			if row.SurfaceTask != "" {
				preview["referenceTaskIds"] = []string{row.SurfaceTask}
			}
			c.Message, _ = json.Marshal(preview)
			c.detail("message", turnrecord.JSON, row.MessageBytes, 1)
			c.Excerpts[len(c.Excerpts)-1].Media = row.PreviewFiles
		}
		if row.FailureBytes > int32(len(row.FailureMessage)) {
			c.detail("failure.message", turnrecord.UTF8, row.FailureBytes, failureGeneration(c.EndedAt != nil))
		}
		if row.DataBytes > 0 && row.FailureData == nil {
			c.detail("failure.data", turnrecord.JSON, row.DataBytes, failureGeneration(c.EndedAt != nil))
		}
	}
	return cards
}

func cardQuestions(ctx context.Context, q *db.Queries, after int, cards map[uuid.UUID]*Card) error {
	if len(cards) == 0 {
		return nil
	}
	params := db.CardRequestsParams{FirstItem: int32(after + 1)}
	for id, c := range cards {
		params.TurnIds = append(params.TurnIds, id)
		params.LastItems = append(params.LastItems, int32(after+len(c.Items)))
	}
	rows, err := q.CardRequests(ctx, params)
	if err != nil {
		return err
	}
	for _, r := range rows {
		c := cards[r.TurnID]
		waiting := turnrecord.Request{ID: r.RequestID, ItemSeq: int(r.ItemSeq)}
		if r.SurfaceID != nil {
			waiting.Surface = *r.SurfaceID
		}
		c.Waiting = append(c.Waiting, waiting)
	}
	return nil
}

// Answers change the revision even when the runner has no new output.
func (s *Store) CardCurrent(ctx context.Context, id uuid.UUID, revision int64) (bool, error) {
	var current bool
	err := s.pool.QueryRow(ctx, "select exists(select from turns where id=$1 and record_revision=$2)", id, revision).Scan(&current)
	return current, err
}

func failureGeneration(ended bool) int64 {
	if ended {
		return 2
	}
	return 1
}

func (c *Card) detail(name, format string, n int32, gen int64) {
	c.Excerpts = append(c.Excerpts, v1.Excerpt{Source: v1.Source{TurnID: c.ID.String(), Field: name, Generation: gen, End: int64(n)}, Format: format})
}

// CardItems continues a page only if no checkpoint or answer changed it.
func (s *Store) CardItems(ctx context.Context, session, id uuid.UUID, revision int64, after int) (Card, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return Card{}, err
	}
	defer tx.Rollback(ctx)
	var current int64
	var waiting bool
	err = tx.QueryRow(ctx, `select record_revision, waiting_since is not null and cancel_requested_at is null and failure_reason is null from turns where session_id=$1 and id=$2`, session, id).Scan(&current, &waiting)
	if errors.Is(err, pgx.ErrNoRows) {
		return Card{}, ErrNotFound
	}
	if err != nil {
		return Card{}, err
	}
	if current != revision {
		return Card{}, ErrChanged
	}
	cards := []Card{{Turn: Turn{ID: id}, Revision: revision}}
	if err := readCards(ctx, tx, cards, after); err != nil {
		return Card{}, err
	}
	if waiting && len(cards[0].Items) > 0 {
		if err := cardQuestions(ctx, s.queries.WithTx(tx), after, map[uuid.UUID]*Card{id: &cards[0]}); err != nil {
			return Card{}, err
		}
	}
	return cards[0], tx.Commit(ctx)
}

const CardItemLimit = 32

func readCards(ctx context.Context, tx pgx.Tx, cards []Card, after int) error {
	if len(cards) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(cards))
	for i := range cards {
		ids[i] = cards[i].ID
	}
	// Read one extra position per turn, leaving its payload for the next page.
	rows, err := tx.Query(ctx, `select k.n, i.seq,
			case when i.seq <= $4::bigint then i.item end,
			case when i.seq <= $4 then i.message_id else '' end,
			case when i.seq <= $4 then i.sources end
		from unnest($1::uuid[]) with ordinality k(id,n)
		cross join lateral (
			select seq, item, message_id, sources from turn_items
			where turn_id=k.id and seq>$2 order by seq limit $3
		) i order by k.n, i.seq`, ids, after, CardItemLimit+1, int64(after)+CardItemLimit)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var n, seq int
		var header, manifest []byte
		var message string
		if err := rows.Scan(&n, &seq, &header, &message, &manifest); err != nil {
			return err
		}
		c := &cards[n-1]
		if seq != after+len(c.Items)+1 {
			return turnrecord.ErrConflict
		}
		if len(c.Items) == CardItemLimit {
			c.NextItem = seq - 1
			continue
		}
		if err := c.append(seq, message, header, manifest); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (c *Card) Partial() bool {
	return c.NextItem != 0 || slices.ContainsFunc(c.Excerpts, func(e v1.Excerpt) bool { return e.Item > 0 })
}

func (c *Card) append(seq int, message string, header, manifest []byte) error {
	var versions map[string]fieldVersion
	var meta struct{ Type string }
	if json.Unmarshal(manifest, &versions) != nil || json.Unmarshal(header, &meta) != nil {
		return turnrecord.ErrConflict
	}
	fields := make(map[string]turnrecord.Field, len(versions))
	blocks := versions["content"].Format == turnrecord.Blocks && (versions["content"].End > InlineBytes || versions["content.data"].End > InlineBytes)
	// A single image or audio block occupies the whole binary field.
	// Mixed blocks keep their ordered descriptors and byte stream.
	if blocks && meta.Type == "message" && versions["content.data"].End > 0 {
		var b struct {
			Type, MimeType string
			Data           int64
		}
		if json.Unmarshal(versions["content"].Head, &b) == nil && (b.Type == "image" || b.Type == "audio") && b.Data == versions["content.data"].End && b.MimeType != "" {
			if c.Media == nil {
				c.Media = make(map[int]string)
			}
			c.Media[seq] = b.MimeType
		}
	}
	for _, name := range slices.Sorted(maps.Keys(versions)) {
		v := versions[name]
		if v.Generation <= 0 || v.End < 0 || int64(len(v.Head)) != previewLength(v.Format, v.End) || len(v.Digest) != sha256.Size {
			return turnrecord.ErrConflict
		}
		ref := v1.Source{TurnID: c.ID.String(), Item: seq, Field: name, Generation: v.Generation, End: v.End}
		if name == "text" && (meta.Type == "message" || meta.Type == "thought") {
			c.Sources = append(c.Sources, ref)
		}
		if v.End > InlineBytes || blocks && (name == "content" || name == "content.data") {
			c.Excerpts = append(c.Excerpts, v1.Excerpt{Source: ref, Format: v.Format, SHA256: hex.EncodeToString(v.Digest), NoDiff: v.NoDiff, Media: v.Media, Preview: v.Preview})
			if v.Format == turnrecord.UTF8 {
				head := v.Head
				for i := 0; i < utf8.UTFMax-1 && !utf8.Valid(head); i++ {
					head = head[:len(head)-1]
				}
				if !utf8.Valid(head) {
					return turnrecord.ErrConflict
				}
				fields[name] = turnrecord.Field{Format: v.Format, Data: head}
			}
			continue
		}
		sum := sha256.Sum256(v.Head)
		if !bytes.Equal(sum[:], v.Digest) {
			return turnrecord.ErrConflict
		}
		fields[name] = turnrecord.Field{Format: v.Format, Data: v.Head}
	}
	if blocks && (meta.Type == "message" || meta.Type == "thought") || meta.Type == "surface" && fields["messages"].Data == nil {
		c.Items = append(c.Items, turnrecord.Item{Seq: seq, MessageID: message, Item: header})
		return nil
	}
	item, err := turnrecord.Assemble(seq, message, header, fields)
	if err != nil {
		return err
	}
	c.Items = append(c.Items, item)
	return nil
}

// SurfaceAsked checks a follow-up action without loading any bodies.
func (s *Store) SurfaceAsked(ctx context.Context, id uuid.UUID, surface string) (bool, error) {
	// A tool ID elsewhere in the turn can contain an escaped NUL.
	// Decode only surface headers, in Go, as in a history read.
	rows, err := s.pool.Query(ctx, `select item from turn_items where turn_id=$1 and item::text like '%"type":"surface"}'`, id)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var header struct {
			ID    string
			Asked bool
		}
		if err := rows.Scan(&header); err != nil {
			return false, err
		}
		if header.ID == surface {
			return header.Asked, nil
		}
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	return false, ErrNotFound
}

// TaskStatus polls the same bounded failure fields as a task read.
func (s *Store) TaskStatus(ctx context.Context, id uuid.UUID) (Card, error) {
	for publish := true; ; publish = false {
		rows, err := s.queries.ListTurnCards(ctx, db.ListTurnCardsParams{TaskIds: []uuid.UUID{id}, History: true, OmitInput: true})
		if err != nil {
			return Card{}, err
		}
		if len(rows) == 0 {
			return Card{}, ErrNotFound
		}
		if due := dueCards(rows); publish && len(due) > 0 {
			if err := s.queries.PublishQuarantines(ctx, due); err != nil {
				return Card{}, err
			}
			continue
		}
		return cardsFrom(rows)[0], nil
	}
}
