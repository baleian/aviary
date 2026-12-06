package driver

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"aviary/supervisor/internal/events"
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
func (d *Driver) keep(ctx context.Context, turnID uuid.UUID, all []events.Event) error {
	space, session, err := d.store.TurnPlace(ctx, turnID)
	if err != nil {
		return err
	}
	message, err := d.store.TurnMessage(ctx, turnID)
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
