package turnrecord

import (
	"encoding/json"
	"fmt"
)

// Tail describes the end of the last committed item. Only unsplit short
// text retains its prefix. A continuation row always stays split.
type Tail struct {
	end    int64
	blocks bool

	kind, text, messageID string
}

const inlineTextBytes = 512

// TailOf needs just the last physical row, even after a long replay.
func TailOf(row Item) (Tail, error) {
	if row.StartAt != 0 {
		text, blocks, err := decodePart(row.Item, nil)
		if err != nil {
			return Tail{}, err
		}
		return Tail{end: row.StartAt + int64(len(text)+len(blocks)), blocks: blocks != nil}, nil
	}

	var fields struct {
		Type          string
		Text, Content json.RawMessage
	}
	if err := json.Unmarshal(row.Item, &fields); err != nil {
		return Tail{}, err
	}
	if fields.Type != itemMessage && fields.Type != itemThought {
		return Tail{}, nil
	}
	it := item{kind: fields.Type}
	if err := it.restoreContent(fields.Text, fields.Content); err != nil {
		return Tail{}, err
	}
	return it.tail(row.MessageID, false), nil
}

func (it *item) tail(messageID string, split bool) Tail {
	if it.kind != itemMessage && it.kind != itemThought {
		return Tail{}
	}
	t := Tail{end: int64(it.bodyLen()), blocks: it.blocks != nil}
	if !split && !t.blocks && it.text.Len()+len(messageID) <= inlineTextBytes {
		t.kind, t.text, t.messageID = it.kind, it.text.String(), messageID
	}
	return t
}

// Append checks a continuation against the committed position and returns
// the row to write and the tail that would result from a successful save.
func (t Tail) Append(part Item) (Item, Tail, error) {
	if t.end == 0 || t.end != part.StartAt || part.MessageID != "" {
		return Item{}, Tail{}, fmt.Errorf("%w: item %d at offset %d, expected %d", ErrConflict, part.Seq, part.StartAt, t.end)
	}
	text, blocks, err := decodePart(part.Item, nil)
	if err != nil {
		return Item{}, Tail{}, err
	}
	if t.blocks != (blocks != nil) {
		return Item{}, Tail{}, fmt.Errorf("%w: item %d changed body type", ErrConflict, part.Seq)
	}
	if t.kind != "" && len(t.text)+len(text)+len(t.messageID) <= inlineTextBytes {
		t.text += string(text)
		t.end = int64(len(t.text))
		encoded, err := encodeText(t.kind, t.text)
		return Item{Seq: part.Seq, Item: encoded, MessageID: t.messageID}, t, err
	}
	return part, Tail{end: t.end + int64(len(text)+len(blocks)), blocks: t.blocks}, nil
}
