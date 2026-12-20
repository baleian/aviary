package api

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

func (a *api) turnPage(w http.ResponseWriter, r *http.Request, session uuid.UUID, before, limit int) error {
	ctx := r.Context()
	done, err := a.responses.pages.Acquire(ctx, personOf(ctx), max(256<<10, int64(limit)*store.CardBytes), 0)
	if err != nil {
		return err
	}
	defer done()
	cards, err := a.store.Cards(ctx, session, before, limit)
	if err != nil {
		return err
	}
	for i := range cards {
		c := &cards[i]
		if c.State != store.TurnRunning {
			continue
		}
		fresh := a.liveCard(ctx, c)
		if fresh && len(c.Waiting) > 0 {
			fresh, err = a.store.CardCurrent(ctx, c.ID, c.Revision)
			if err != nil {
				return err
			}
		}
		if !fresh {
			cards, err = a.store.Cards(ctx, session, before, limit)
			if err != nil {
				return err
			}
		}
		break
	}
	finishLookup(ctx)
	shown := make([]v1.Turn, len(cards))
	for i, c := range cards {
		t := turnShown(c.Turn)
		t.ForgottenAt = c.ForgottenAt
		if c.ForgottenAfter != nil {
			t.ForgottenAfter = *c.ForgottenAfter
		}
		t.Message, err = addressedFiles(ctx, c.Message)
		if err != nil {
			return err
		}
		names := map[store.Person]string{c.CancelledBy: c.CancellerName, c.Sender: c.SenderName}
		if t.Sender, err = a.personShown(ctx, c.Sender, names); err != nil {
			return err
		}
		if t.CancelledBy, err = a.cancellerShown(ctx, c.Turn, names); err != nil {
			return err
		}
		if len(c.Waiting) > 0 {
			t.WaitingItem = c.Waiting[0].ItemSeq
		}
		if c.NextItem != 0 {
			t.LastMessageItem = c.LastMessageItem
		}
		page := itemPage(c)
		t.Surfaces, t.SurfaceRequests = page.Surfaces, page.SurfaceRequests
		t.Items, t.Sources, t.Excerpts = page.Items, page.Sources, page.Excerpts
		t.NextItem, t.Revision = page.NextItem, &c.Revision
		shown[i] = t
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(largeTaskTimeout))
	respond(w, http.StatusOK, v1.Turns{Turns: shown})
	return nil
}

// Merge only a suffix that fits the complete display prefix. An excerpt
// cannot stand in for the original when applying a delta.
func (a *api) liveCard(ctx context.Context, c *store.Card) bool {
	if c.NextItem != 0 || slices.ContainsFunc(c.Excerpts, func(e v1.Excerpt) bool { return e.Item > 0 }) {
		return true
	}
	through, err := a.outputBound(ctx, c.ID)
	if err != nil {
		return false
	}
	if through <= c.LastOutputSeq {
		return true
	}
	builder := turnrecord.NewRestorer()
	for _, item := range c.Items {
		if builder.Append(item) != nil {
			return false
		}
	}
	left := store.CardBytes
	if err := a.through(ctx, c.ID, c.LastOutputSeq, through, 0, func(e events.Event) error {
		left -= len(e.Data)
		if left < 0 || committedEvent(e) {
			return events.ErrGap
		}
		return builder.Overlay(e.Type, e.Data)
	}); err != nil {
		return false
	}
	items, err := builder.Snapshot()
	if err != nil || len(items) > store.CardItemLimit {
		return false
	}
	c.Items = items
	return true
}

func itemPage(c store.Card) v1.ItemPage {
	page := v1.ItemPage{Items: make([]json.RawMessage, 0, len(c.Items)), Sources: c.Sources, Excerpts: c.Excerpts, NextItem: c.NextItem, Revision: c.Revision}
	for _, it := range c.Items {
		page.Items = append(page.Items, it.Item)
	}
	page.Surfaces, page.SurfaceRequests = surfaceWaits(c.Waiting)
	return page
}

func (a *api) moreItems(w http.ResponseWriter, r *http.Request) error {
	session, err := a.session(r)
	if err != nil {
		return err
	}
	id, err := pathID(r, "turn")
	if err != nil {
		return err
	}
	after, err := queryNumber(r, "after", 0, math.MaxInt32)
	if err != nil {
		return err
	}
	revision, err := strconv.ParseInt(r.URL.Query().Get("revision"), 10, 64)
	if err != nil || revision < 0 {
		return invalid("revision is required")
	}
	ctx := r.Context()
	done, err := a.responses.pages.Acquire(ctx, personOf(ctx), 256<<10, 0)
	if err != nil {
		return err
	}
	defer done()
	c, err := a.store.CardItems(ctx, session.ID, id, revision, after)
	if err != nil {
		return err
	}
	finishLookup(ctx)
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(largeTaskTimeout))
	respond(w, http.StatusOK, itemPage(c))
	return nil
}
