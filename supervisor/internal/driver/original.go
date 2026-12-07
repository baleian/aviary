package driver

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"

	"github.com/google/uuid"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/objects"
	"aviary/supervisor/internal/preview"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

// The original of an ended turn is what the turn's record is made of, kept
// whole in the object storage: the message that began the turn, as its
// sender sent it, and the turn's events, as the event log had them when the
// record was written. The record keeps only what each item ended with, but
// an event may tell a part of an item, such as a piece of a tool's output.

// originalFormat is the format of the originals that this Supervisor writes.
const originalFormat = 1

// Original is the original of a turn.
type Original struct {
	Format  int             `json:"format"`
	Message json.RawMessage `json:"message,omitempty"`
	Events  []OriginalEvent `json:"events"`
}

// OriginalEvent is an event of a turn's original.
type OriginalEvent struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data,omitempty"`
}

// originalKey returns the key of the original of the turn in the object
// storage, under its space and its session.
func originalKey(space, session, turn uuid.UUID) string {
	return fmt.Sprintf("spaces/%s/sessions/%s/turns/%s.json.gz", space, session, turn)
}

// keep writes the original of the ended turn, made of its message and its
// events, in place of one that is written.
func (d *Driver) keep(ctx context.Context, turnID uuid.UUID, message json.RawMessage, all []events.Event) error {
	space, session, err := d.store.TurnPlace(ctx, turnID)
	if err != nil {
		return err
	}
	original := Original{Format: originalFormat, Message: message, Events: make([]OriginalEvent, len(all))}
	for i, event := range all {
		original.Events[i].Type = event.Type
		if event.Data != "" {
			original.Events[i].Data = json.RawMessage(event.Data)
		}
	}
	var compressed bytes.Buffer
	zipped := gzip.NewWriter(&compressed)
	if err := json.NewEncoder(zipped).Encode(original); err != nil {
		return fmt.Errorf("encode the original of turn %s: %w", turnID, err)
	}
	if err := zipped.Close(); err != nil {
		return err
	}
	return d.config.Objects.Put(ctx, originalKey(space, session, turnID), &compressed, int64(compressed.Len()))
}

// Original returns the original of the ended turn. It returns
// objects.ErrNotFound if the object storage does not have it, as for a turn
// that ended before originals were kept, or one that the storage's lifecycle
// rules deleted.
func (d *Driver) Original(ctx context.Context, turn store.Turn) (Original, error) {
	space, session, err := d.store.TurnPlace(ctx, turn.ID)
	if err != nil {
		return Original{}, err
	}
	object, _, err := d.config.Objects.Get(ctx, originalKey(space, session, turn.ID))
	if err != nil {
		return Original{}, err
	}
	defer object.Close()
	unzipped, err := gzip.NewReader(object)
	if err != nil {
		return Original{}, fmt.Errorf("read the original of turn %s: %w", turn.ID, err)
	}
	var original Original
	if err := json.NewDecoder(unzipped).Decode(&original); err != nil {
		return Original{}, fmt.Errorf("read the original of turn %s: %w", turn.ID, err)
	}
	return original, nil
}

// Items returns what the agent said and did in the turn, as the turn's
// events amount to.
func (o Original) Items(ctx context.Context, turnID uuid.UUID) ([]json.RawMessage, error) {
	all := make([]events.Event, len(o.Events))
	for i, event := range o.Events {
		all[i] = events.Event{Type: event.Type, Data: string(event.Data)}
	}
	return events.RecordOf(ctx, turnID, all).Items()
}

// valueKey returns the key of a string that a tool event of the turn moved
// out of it, under the turn's original.
func valueKey(space, session, turn uuid.UUID, reference string) string {
	return fmt.Sprintf("spaces/%s/sessions/%s/turns/%s/values/%s", space, session, turn, reference)
}

// keepValues writes the strings that the event moved out of it, which the
// runner holds, to the object storage before the event is passed on, so
// that whoever reads the event can read them whole. A string that cannot be
// kept leaves the head that the event holds.
func (d *Driver) keepValues(ctx context.Context, turn store.FollowedTurn, runner *sandbox.Runner, data json.RawMessage) {
	references, err := preview.References(data)
	if err != nil {
		return
	}
	for _, reference := range references {
		if err := d.keepValue(ctx, turn, runner, reference); err != nil {
			slog.ErrorContext(ctx, "keep a string that a tool event moved out of it", "turn", turn.ID, "reference", reference, "error", err)
		}
	}
}

func (d *Driver) keepValue(ctx context.Context, turn store.FollowedTurn, runner *sandbox.Runner, reference string) error {
	value, size, err := runner.Value(ctx, turn.ID, reference)
	if err != nil {
		return err
	}
	defer value.Close()
	return d.config.Objects.Put(ctx, valueKey(turn.SpaceID, turn.SessionID, turn.ID, reference), value, size)
}

// MovedValues returns a function that returns a string that a tool event of
// the turn moved out of it, by its reference, and false if the object
// storage does not have it.
func (d *Driver) MovedValues(ctx context.Context, turnID uuid.UUID) func(reference string) (string, bool, error) {
	var space, session uuid.UUID
	return func(reference string) (string, bool, error) {
		if space == uuid.Nil {
			var err error
			if space, session, err = d.store.TurnPlace(ctx, turnID); err != nil {
				return "", false, err
			}
		}
		value, _, err := d.config.Objects.Get(ctx, valueKey(space, session, turnID, reference))
		switch {
		case errors.Is(err, objects.ErrNotFound):
			return "", false, nil
		case err != nil:
			return "", false, err
		}
		defer value.Close()
		whole, err := io.ReadAll(value)
		return string(whole), err == nil, err
	}
}
