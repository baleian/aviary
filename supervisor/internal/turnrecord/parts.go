package turnrecord

import (
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
)

// Join restores one logical item from its prefix and ordered continuations.
func Join(parts []Item) (Item, error) {
	if len(parts) == 0 || parts[0].StartAt != 0 {
		return Item{}, fmt.Errorf("%w: missing initial item", ErrConflict)
	}
	first := parts[0]
	if len(parts) == 1 {
		return first, nil
	}
	r := New()
	if err := r.restoreItem(first); err != nil {
		return Item{}, fmt.Errorf("%w: initial item %d: %w", ErrConflict, first.Seq, err)
	}
	it := r.items[0]
	if err := it.extend(first.Seq, parts[1:]); err != nil {
		return Item{}, err
	}
	encoded, err := it.encode()
	if err != nil {
		return Item{}, err
	}
	first.Item = encoded
	return first, nil
}

func (it *item) extend(seq int, parts []Item) error {
	if it.kind != itemMessage && it.kind != itemThought {
		return fmt.Errorf("%w: continuation of %s", ErrConflict, it.kind)
	}
	if it.blocks == nil {
		var size int
		for _, part := range parts {
			size += len(part.Item)
		}
		it.text.Grow(size)
	}
	var buf []byte
	for _, part := range parts {
		at := it.bodyLen()
		if part.Seq != seq || part.StartAt != int64(at) || at == 0 {
			return fmt.Errorf("%w: item %d at offset %d, expected %d", ErrConflict, part.Seq, part.StartAt, at)
		}
		text, blocks, err := decodePart(part.Item, buf)
		if err != nil {
			return err
		}
		if (it.blocks != nil) != (blocks != nil) {
			return fmt.Errorf("%w: item %d changed body type", ErrConflict, part.Seq)
		}
		if blocks != nil {
			it.blocks = append(it.blocks, blocks...)
		} else {
			it.text.Write(text)
			buf = text[:0]
		}
	}
	return nil
}

func decodePart(data json.RawMessage, buf []byte) ([]byte, []json.RawMessage, error) {
	if len(data) > 0 && data[0] == '[' {
		var blocks []json.RawMessage
		if json.Unmarshal(data, &blocks) != nil || len(blocks) == 0 {
			return nil, nil, fmt.Errorf("%w: invalid content continuation", ErrConflict)
		}
		return nil, blocks, nil
	}
	text, err := jsontext.AppendUnquote(buf, data)
	if err != nil || len(text) == 0 {
		return nil, nil, fmt.Errorf("%w: invalid text continuation", ErrConflict)
	}
	return text, nil, nil
}
