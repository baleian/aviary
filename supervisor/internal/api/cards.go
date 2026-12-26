package api

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

func (a *api) turnPage(w http.ResponseWriter, r *http.Request, session uuid.UUID, before, limit int) error {
	ctx := r.Context()
	var reservation pageReservation
	defer reservation.freePage()
	admit := reservation.admit(ctx, a.responses, turnEstimate)
	cards, err := a.store.Cards(ctx, session, before, limit, admit)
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
			cards, err = a.store.Cards(ctx, session, before, limit, admit)
			if err != nil {
				return err
			}
		}
		break
	}
	ids := make([]uuid.UUID, len(cards))
	for i, c := range cards {
		ids[i] = c.ID
	}
	var followed pageReservation
	defer followed.freePage()
	after, err := a.followUpsOf(ctx, session, ids, uuid.Max, followUps, &followed)
	if err != nil {
		return err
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
		if c.ParentSession != uuid.Nil {
			t.ParentSession = c.ParentSession.String()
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
		t.FollowUps, t.EarlierFollowUps = after[c.ID].FollowUps, after[c.ID].Earlier
		shown[i] = t
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(pageTimeout))
	// Stream the turns without buffering a second copy of every preview.
	w.Header().Set("Content-Type", "application/json")
	unwritten(jsonv2.MarshalWrite(w, v1.Turns{Turns: shown}, json.DefaultOptionsV1(), json.ReportErrorsWithLegacySemantics(false)))
	return nil
}

// Merge only a suffix that fits the complete display prefix. An excerpt
// cannot stand in for the original when applying a delta.
func (a *api) liveCard(ctx context.Context, c *store.Card) bool {
	if c.Partial() {
		return true
	}
	tail, err := a.events.OutputTail(ctx, c.ID)
	if err != nil {
		return false
	}
	if tail.Through <= c.LastOutputSeq {
		return true
	}
	record, err := turnrecord.Preview(c.Items)
	if err != nil {
		return false
	}
	if err := a.liveSuffix(ctx, c.ID, c.LastOutputSeq, tail, record); err != nil {
		return false
	}
	items, err := record.Items()
	if err != nil || len(items) > store.CardItemLimit {
		return false
	}
	c.Items = items
	return true
}

func itemPage(c store.Card) v1.ItemPage {
	page := v1.ItemPage{Items: make([]json.RawMessage, 0, len(c.Items)), Excerpts: c.Excerpts, NextItem: c.NextItem, Revision: c.Revision}
	for _, it := range c.Items {
		page.Items = append(page.Items, displayItem(it.Item))
		excerpts, source := it.Excerpts(c.ID.String())
		page.Excerpts = append(page.Excerpts, excerpts...)
		if source != nil {
			page.Sources = append(page.Sources, *source)
		}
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
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(pageTimeout))
	respond(w, http.StatusOK, itemPage(c))
	return nil
}
