package api

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

// A turnView owns the prefix of an A2A task. output is the last
// public event included, which can be ahead of the saved checkpoint.
type turnView struct {
	turn    store.Turn
	items   []json.RawMessage
	record  *turnrecord.Record
	waiting []turnrecord.Request
	output  uint64
	sources []v1.Source
	card    *store.Card
}

func savedView(turn store.Turn, items []turnrecord.Item, requests []turnrecord.Request) (*turnView, error) {
	view := &turnView{turn: turn, output: turn.LastOutputSeq}
	for _, item := range items {
		view.items = append(view.items, item.Item)
	}
	// A fork has the final items without the original requests.
	if turn.EndedAt == nil {
		record, err := turnrecord.Restore(items, requests)
		if err != nil {
			return nil, err
		}
		view.record = record
	}
	return view, nil
}

type historyPage struct {
	store.History
	active map[uuid.UUID]*turnView
}

func (page historyPage) view(turn store.Turn) *turnView {
	if current := page.active[turn.ID]; current != nil {
		return current
	}
	c := page.Cards[turn.ID]
	view := &turnView{turn: turn, card: c, sources: c.Sources, waiting: c.Waiting, output: turn.LastOutputSeq}
	for _, item := range c.Items {
		view.items = append(view.items, item.Item)
	}
	return view
}

func (a *api) savedPage(ctx context.Context, session uuid.UUID, query store.HistoryQuery) (historyPage, error) {
	saved, err := a.store.History(ctx, session, query)
	if err != nil {
		return historyPage{}, err
	}
	page := historyPage{History: saved}
	if len(saved.Active) == 0 {
		return page, nil
	}
	page.Active = nil
	page.active = make(map[uuid.UUID]*turnView, len(saved.Active))
	for id, current := range saved.Active {
		c := saved.Cards[id]
		view, err := savedView(current.Turn, c.Items, current.Requests)
		if err != nil {
			return historyPage{}, err
		}
		view.sources, view.card = c.Sources, c
		page.active[id] = view
	}
	return page, nil
}

// Fix each live suffix once. A changed question or a committed event can
// move a task across the cursor, so refresh the entire page together.
func (a *api) readHistory(ctx context.Context, session uuid.UUID, query store.HistoryQuery) (historyPage, error) {
	read := func() (historyPage, error) {
		if err := ctx.Err(); err != nil {
			return historyPage{}, err
		}
		return a.savedPage(ctx, session, query)
	}
	page, err := read()
	if err != nil || !query.Items || len(page.active) == 0 {
		return page, err
	}
	after := make(map[uuid.UUID]uint64, len(page.active))
	for id, view := range page.active {
		after[id] = view.output
	}
	tails, err := a.events.ReadTails(ctx, after, maxLiveBytes)
	if err != nil {
		return read()
	}
	for range 2 {
		refresh := false
		var waiting []uuid.UUID
		for id, view := range page.active {
			tail := tails[id]
			if view.output != after[id] {
				// A new checkpoint may start inside the prefetched suffix.
				tail.Events = nil
			}
			if err := a.merge(ctx, view, tail); err != nil {
				refresh = true
				break
			}
			if canAnswer(view.turn) && view.turn.WaitingSince != nil {
				waiting = append(waiting, id)
			}
		}
		if refresh {
			page, err = read()
			if err != nil {
				return historyPage{}, err
			}
			continue
		}
		if len(waiting) == 0 {
			return page, nil
		}
		// A user answer changes neither stream position.
		open, err := a.store.WaitingRequestIDs(ctx, waiting)
		if err != nil {
			return historyPage{}, err
		}
		for _, id := range waiting {
			if !slices.Equal(waitingIDs(page.active[id].record.Requests()), open[id]) {
				return read()
			}
		}
		return page, nil
	}
	return page, nil
}

func waitingIDs(requests []turnrecord.Request) []string {
	var ids []string
	for _, request := range requests {
		if request.Waiting() {
			ids = append(ids, request.ID)
		}
	}
	return ids
}

func (a *api) merge(ctx context.Context, view *turnView, tail events.Tail) error {
	if view.output >= tail.Through {
		return nil
	}
	if err := a.liveSuffix(ctx, view.turn.ID, view.output, tail, func(kind, data string) error {
		_, err := view.record.Add(kind, data)
		return err
	}); err != nil {
		return err
	}
	view.output = tail.Through
	var err error
	view.items, err = view.record.Items()
	if len(view.items) > store.CardItemLimit {
		return events.ErrGap
	}
	return err
}

// Switch back to the stored snapshot when the live delta grows too large.
const maxLiveBytes = 64 << 10

func (a *api) liveSuffix(ctx context.Context, id uuid.UUID, after uint64, tail events.Tail, apply func(string, string) error) error {
	left := maxLiveBytes
	return a.through(ctx, id, after, tail, 0, func(event events.Event) error {
		left -= len(event.Data)
		if left < 0 || event.Type == events.ToolPreview || committedEvent(event) {
			return events.ErrGap
		}
		return apply(event.Type, event.Data)
	})
}

func committedEvent(event events.Event) bool {
	switch event.Type {
	case events.TurnStarted, turnrecord.ApprovalRequested, turnrecord.ApprovalResolved,
		turnrecord.SurfaceWaiting, turnrecord.SurfaceAnswered, turnrecord.SurfaceCancelled:
		return true
	}
	return events.IsLast(event.Type)
}

// through reads exactly the linked suffix up to a known public output.
// A replacement stream can start past the bound while a page is in flight.
func (a *api) through(ctx context.Context, id uuid.UUID, after uint64, tail events.Tail, grace time.Duration, apply func(events.Event) error) error {
	// A single checkpoint can reach the stream in several publications.
	// Share one deadline across all of them.
	until := time.Now().Add(grace)
	batch := tail.Events
	for after < tail.Through {
		var err error
		if len(batch) == 0 {
			batch, err = a.events.Read(ctx, id, events.OutputID(after), 0)
		}
		if wait := time.Until(until); err == nil && len(batch) == 0 && wait > 0 {
			batch, err = a.events.Read(ctx, id, events.OutputID(after), wait)
		}
		if err != nil {
			return err
		}
		if len(batch) == 0 {
			return events.ErrGap
		}
		for _, event := range batch {
			seq, err := event.SequenceAfter(after)
			if err != nil || seq <= after || seq > tail.Through {
				return events.ErrGap
			}
			if err := apply(event); err != nil {
				return err
			}
			after = seq
			if after == tail.Through {
				break
			}
		}
		batch = nil
	}
	return nil
}

func surfaceWaits(waiting []turnrecord.Request) ([]string, []v1.SurfaceRequest) {
	var ids []string
	var requests []v1.SurfaceRequest
	for _, q := range waiting {
		if q.Surface != "" {
			ids = append(ids, q.Surface)
			requests = append(requests, v1.SurfaceRequest{ID: q.Surface, Request: q.ID})
		}
	}
	return ids, requests
}

func (v *turnView) shown() v1.Turn {
	shown := turnShown(v.turn)
	shown.Items = v.items
	shown.Sources = v.sources
	shown.ForgottenAt = v.turn.ForgottenAt
	if v.turn.ForgottenAfter != nil {
		shown.ForgottenAfter = *v.turn.ForgottenAfter
	}
	if canAnswer(v.turn) && v.record != nil {
		shown.Surfaces, shown.SurfaceRequests = surfaceWaits(waitingIn(v.record))
	}
	return shown
}
