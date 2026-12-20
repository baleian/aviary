package api

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

// A turnView owns the prefix shown by both APIs. output is the last
// public event included, which can be ahead of the saved checkpoint.
type turnView struct {
	turn       store.Turn
	items      []json.RawMessage
	record     *turnrecord.Record
	waiting    []turnrecord.Request
	output     uint64
	savedItems int
	savedEnd   int64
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
	return &turnView{turn: turn, items: page.Items[turn.ID], output: turn.LastOutputSeq}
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
		if !query.Items {
			page.active[id] = &turnView{turn: current.Turn, waiting: current.Requests}
			continue
		}
		view, err := savedView(current.Turn, current.Items, current.Requests)
		if err != nil {
			return historyPage{}, err
		}
		page.active[id] = view
	}
	return page, nil
}

// Fix each live suffix once. A changed question or a committed event can
// move a task across the cursor, so refresh the entire page together.
func (a *api) readHistory(ctx context.Context, session uuid.UUID, query store.HistoryQuery) (historyPage, error) {
	read := func() (historyPage, error) { return a.savedPage(ctx, session, query) }
	page, err := read()
	if err != nil || !query.Items || len(page.active) == 0 {
		return page, err
	}
	bounds := make(map[uuid.UUID]uint64, len(page.active))
	for id := range page.active {
		tail, err := a.events.Tail(ctx, id)
		if err != nil {
			return read()
		}
		if tail != events.Start {
			number, kind, _ := strings.Cut(tail, "-")
			through, err := strconv.ParseUint(number, 10, 63)
			if err != nil || kind != "0" {
				return read()
			}
			bounds[id] = through
		}
	}
	for range 2 {
		refresh := false
		var waiting []uuid.UUID
		for id, view := range page.active {
			if err := a.merge(ctx, view, bounds[id]); err != nil {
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

func (a *api) merge(ctx context.Context, view *turnView, through uint64) error {
	if view.output >= through {
		return nil
	}
	// A live suffix can extend the last item before its next checkpoint.
	view.savedItems, view.savedEnd = view.record.TextBoundary()
	if err := a.through(ctx, view.turn.ID, view.output, through, 0, func(event events.Event) error {
		if committedEvent(event) {
			return events.ErrGap
		}
		_, err := view.record.Add(event.Type, event.Data)
		return err
	}); err != nil {
		return err
	}
	view.output = through
	var err error
	view.items, err = view.record.Items()
	return err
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
func (a *api) through(ctx context.Context, id uuid.UUID, after, through uint64, grace time.Duration, apply func(events.Event) error) error {
	// A single checkpoint can reach the stream in several publications.
	// Share one deadline across all of them.
	until := time.Now().Add(grace)
	for after < through {
		batch, err := a.events.Read(ctx, id, events.OutputID(after), 0)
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
			if err != nil || seq <= after || seq > through {
				return events.ErrGap
			}
			if err := apply(event); err != nil {
				return err
			}
			after = seq
			if after == through {
				break
			}
		}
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

// Count a saved string without copying its entire body just to get its
// size. Unescaped strings already contain the original UTF-8 bytes.
type textBytes int

func (n *textBytes) UnmarshalJSON(raw []byte) error {
	if raw[0] != '"' {
		return nil
	}
	if bytes.IndexByte(raw, '\\') < 0 {
		*n = textBytes(len(raw) - 2)
		return nil
	}
	decoded, err := jsontext.AppendUnquote(nil, raw)
	*n = textBytes(len(decoded))
	return err
}

func (v *turnView) shown() v1.Turn {
	shown := turnShown(v.turn)
	shown.Items = v.items
	var item struct {
		Type string
		Text textBytes
	}
	for i, encoded := range v.items {
		item.Type, item.Text = "", 0
		if json.Unmarshal(encoded, &item) != nil {
			continue
		}
		if source, ok := v.textSource(i+1, item.Type, int(item.Text)); ok {
			shown.Sources = append(shown.Sources, source)
		}
	}
	shown.ForgottenAt = v.turn.ForgottenAt
	if v.turn.ForgottenAfter != nil {
		shown.ForgottenAfter = *v.turn.ForgottenAfter
	}
	if canAnswer(v.turn) && v.record != nil {
		shown.Surfaces, shown.SurfaceRequests = surfaceWaits(waitingIn(v.record))
	}
	return shown
}

// Text is append-only within an item. Its end excludes JSON escapes
// and the separators in the response artifact.
func (v *turnView) textSource(seq int, kind string, size int) (v1.Source, bool) {
	if size == 0 || kind != "message" && kind != "thought" {
		return v1.Source{}, false
	}
	end := int64(size)
	if v.output > v.turn.LastOutputSeq {
		if seq > v.savedItems {
			return v1.Source{}, false
		}
		if seq == v.savedItems {
			end = v.savedEnd
		}
	}
	return v1.Source{TurnID: v.turn.ID.String(), Item: seq, Field: "text", Generation: 1, End: end}, true
}
