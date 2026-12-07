package api

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/objects"
	"aviary/supervisor/internal/preview"
	"aviary/supervisor/internal/store"
)

// originalReads is how many originals of turns one request reads at once.
const originalReads = 8

// content is what was said and done in a turn: the message that began it,
// and its items.
type content struct {
	message json.RawMessage
	items   []json.RawMessage
}

// contents returns the content of each turn: whole, or as previews, with
// each text cut as the store's preview of an ended turn cuts it. A turn that
// has not ended has its message from the store, and its items as its events
// in the log have them so far. An ended turn has the preview that the store
// keeps of it, unless the preview cut a text and the caller asks for the
// turn whole: then it has its original, or the preview if the object storage
// no longer has the original.
func (a *api) contents(ctx context.Context, turns []store.Turn, previews bool) (map[uuid.UUID]content, error) {
	ids := make([]uuid.UUID, len(turns))
	for i, turn := range turns {
		ids[i] = turn.ID
	}
	messages, err := a.store.MessagesOf(ctx, ids)
	if err != nil {
		return nil, err
	}
	items, err := a.store.ItemsOf(ctx, ids)
	if err != nil {
		return nil, err
	}
	contents := make(map[uuid.UUID]content, len(turns))
	var originals []store.Turn
	for _, turn := range turns {
		switch {
		case turn.RecordedAt == nil:
			record, _, err := a.events.Record(ctx, turn.ID)
			if err != nil {
				return nil, err
			}
			got := content{message: messages[turn.ID]}
			if got.items, err = record.Items(); err != nil {
				return nil, err
			}
			if contents[turn.ID], err = a.previewed(got, previews); err != nil {
				return nil, err
			}
		case turn.RecordCut && !previews:
			originals = append(originals, turn)
		default:
			contents[turn.ID] = content{message: messages[turn.ID], items: items[turn.ID]}
		}
	}
	read := make([]content, len(originals))
	group, reading := errgroup.WithContext(ctx)
	group.SetLimit(originalReads)
	for i, turn := range originals {
		group.Go(func() error {
			got, err := a.original(reading, turn)
			if errors.Is(err, objects.ErrNotFound) {
				got, err = content{message: messages[turn.ID], items: items[turn.ID]}, nil
			}
			read[i] = got
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	for i, turn := range originals {
		contents[turn.ID] = read[i]
	}
	for _, turn := range turns {
		if contents[turn.ID], err = a.shown(ctx, turn, contents[turn.ID], previews); err != nil {
			return nil, err
		}
	}
	return contents, nil
}

// content returns the content of the turn as contents does. record, if not
// nil, is the record of the turn's events in the log, which a caller read
// already.
func (a *api) content(ctx context.Context, turn store.Turn, record *events.Record, previews bool) (content, error) {
	if turn.RecordedAt != nil || record == nil {
		got, err := a.contents(ctx, []store.Turn{turn}, previews)
		return got[turn.ID], err
	}
	message, err := a.store.TurnMessage(ctx, turn.ID)
	if err != nil {
		return content{}, err
	}
	got := content{message: message}
	if got.items, err = record.Items(); err != nil {
		return content{}, err
	}
	if got, err = a.previewed(got, previews); err != nil {
		return content{}, err
	}
	return a.shown(ctx, turn, got, previews)
}

// shown returns the content as a response shows it: with the address of
// the API before the path of each file that the message names, and, unless
// previews, with the strings that the turn's tool events moved out of them
// whole. A preview has none of those: it has their heads.
func (a *api) shown(ctx context.Context, turn store.Turn, got content, previews bool) (content, error) {
	message, err := addressedFiles(ctx, got.message)
	if err != nil {
		return content{}, err
	}
	got.message = message
	if previews {
		return got, nil
	}
	fetch := a.driver.MovedValues(ctx, turn.ID)
	items := make([]json.RawMessage, len(got.items))
	for i, item := range got.items {
		if items[i], err = preview.Resolve(item, fetch); err != nil {
			return content{}, err
		}
	}
	got.items = items
	return got, nil
}

// original returns the content of the turn as its original has it.
func (a *api) original(ctx context.Context, turn store.Turn) (content, error) {
	original, err := a.driver.Original(ctx, turn)
	if err != nil {
		return content{}, err
	}
	items, err := original.Items(ctx, turn.ID)
	return content{message: original.Message, items: items}, err
}

// previewed returns the content of a turn that has not ended with each text
// cut as the store's preview of an ended turn cuts it, if previews, and else
// as it is.
func (a *api) previewed(got content, previews bool) (content, error) {
	if !previews {
		return got, nil
	}
	longest := a.driver.PreviewBytes()
	var err error
	if got.message, _, err = preview.Cut(got.message, longest); err != nil {
		return content{}, err
	}
	cuts := make([]json.RawMessage, len(got.items))
	for i, item := range got.items {
		if cuts[i], _, err = preview.Cut(item, longest); err != nil {
			return content{}, err
		}
	}
	got.items = cuts
	return got, nil
}
