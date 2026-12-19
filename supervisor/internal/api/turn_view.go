package api

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

// A turnView owns the prefix shown by both APIs. output is the last
// public event included, which can be ahead of the saved checkpoint.
type turnView struct {
	turn   store.Turn
	items  []json.RawMessage
	record *turnrecord.Record
	output uint64
}

func (a *api) savedTurn(ctx context.Context, id uuid.UUID) (*turnView, error) {
	saved, err := a.store.ReadTurnCheckpoint(ctx, id)
	if err != nil {
		return nil, err
	}
	view := &turnView{turn: saved.Turn, output: saved.Checkpoint.LastOutputSeq}
	for _, item := range saved.Items {
		view.items = append(view.items, item.Item)
	}
	// A fork has the final items without the original requests.
	if saved.Turn.EndedAt == nil {
		view.record, err = turnrecord.Restore(saved.Items, saved.Requests)
	}
	return view, err
}

// readTurn fixes the upper bound once. A committed boundary, a lost
// suffix or a bad link invalidates the tentative result, never the
// database record. A retry uses the same bound even on a busy turn.
func (a *api) readTurn(ctx context.Context, id uuid.UUID) (*turnView, error) {
	view, err := a.savedTurn(ctx, id)
	if err != nil || view.turn.EndedAt != nil {
		return view, err
	}
	tail, err := a.events.Tail(ctx, id)
	if err != nil {
		return a.savedTurn(ctx, id)
	}
	var through uint64
	if tail != events.Start {
		number, kind, _ := strings.Cut(tail, "-")
		through, err = strconv.ParseUint(number, 10, 63)
		if err != nil || kind != "0" {
			return a.savedTurn(ctx, id)
		}
	}
	for attempt := 0; ; attempt++ {
		if err := a.merge(ctx, view, through); err == nil {
			if canAnswer(view.turn) && view.turn.WaitingSince != nil {
				// A user answer changes neither stream position. Only prompt
				// for the same set of unanswered requests as the database.
				open, err := a.store.OpenTurnRequests(ctx, id)
				if err != nil {
					return nil, err
				}
				if !slices.Equal(waitingIDs(view.record.Requests()), waitingIDs(open)) {
					return a.savedTurn(ctx, id)
				}
			}
			return view, nil
		}
		view, err = a.savedTurn(ctx, id)
		if err != nil || attempt != 0 || view.turn.EndedAt != nil {
			return view, err
		}
	}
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

func (v *turnView) shown() v1.Turn {
	shown := turnShown(v.turn)
	shown.Items = v.items
	shown.ForgottenAt = v.turn.ForgottenAt
	if v.turn.ForgottenAfter != nil {
		shown.ForgottenAfter = *v.turn.ForgottenAfter
	}
	if canAnswer(v.turn) && v.record != nil {
		for _, request := range waitingIn(v.record) {
			if request.Surface != "" {
				shown.Surfaces = append(shown.Surfaces, request.Surface)
			}
		}
	}
	return shown
}

func (h a2aHandler) taskView(ctx context.Context, v *turnView, artifacts bool, history *int) (*a2a.Task, int, error) {
	message, err := h.messageOf(ctx, v.turn, history)
	if err != nil {
		return nil, 0, err
	}
	names, err := h.namesOf(ctx, v.turn)
	if err != nil {
		return nil, 0, err
	}
	task, err := taskOf(ctx, v, names, message, artifacts, history)
	size := len(message)
	for _, item := range v.items {
		size += len(item)
	}
	if failure := v.turn.Failure; failure != nil {
		size += len(failure.Message) + len(failure.Data)
	}
	return task, size, err
}
