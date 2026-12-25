package store

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"iter"
	"slices"

	"aviary/supervisor/internal/turnrecord"
)

const (
	// BriefBytes is the most bytes of a field of a tool call that a list of
	// events shows.
	BriefBytes = 8 << 10
	// A content of more blocks is long, however short they are.
	briefBlocks = 1000
	// A longer brief is not worth storing beside the event.
	maxBriefBytes = 64 << 10
)

// The JSON comes from the sandbox.
var lenient = jsonv2.JoinOptions(jsontext.AllowInvalidUTF8(true), jsontext.AllowDuplicateNames(true))

// brief is an event as lists show it. An event that has more is stored with
// its brief, so that a list only reads and counts what it shows.
type brief struct {
	Data jsontext.Value `json:"data"`
	// Omitted has the sizes of the fields that the data is without, or Dropped
	// if the event was stored without them.
	Omitted map[string]int `json:"omitted,omitempty"`
	Dropped map[string]int `json:"dropped,omitempty"`
	// Folds are those of the event's body.
	Folds []fold `json:"folds,omitempty"`
}

// briefOf returns what to store of the body of an event and its brief, or the
// body alone if lists show all of its data.
func briefOf(name string, body, data json.RawMessage) (json.RawMessage, []byte) {
	event := brief{Data: jsontext.Value(data)}
	if !event.shorten(name, false) {
		return body, nil
	}
	kept, folds := folded(body)
	event.Folds = folds
	shown, err := jsonv2.Marshal(event, lenient)
	if err != nil || len(shown) > maxBriefBytes {
		return body, nil
	}
	return kept, shown
}

// shorten leaves out what lists do not show, and reports whether there was
// any: the bytes of media, which has its size in their place, and the fields
// of a tool call that are still long. With drop, the media says that its bytes
// are nowhere else.
func (b *brief) shorten(name string, drop bool) bool {
	message := name == "message.delta" || name == "thought.delta"
	call := name == "tool.call" || name == "tool.update"
	if len(b.Data) <= BriefBytes || !message && !call {
		return false
	}
	short, omitted := false, map[string]int{}
	data, ok := edited(b.Data, func(field string, value jsontext.Value) jsontext.Value {
		switch {
		case message && field == "content":
			if piece, ok := sized(value, drop); ok {
				short = true
				return piece
			}
		case call && len(value) > BriefBytes && slices.Contains([]string{"input", "output", "content", "meta"}, field):
			short = true
			var shown jsontext.Value
			whole := false
			if field == "content" {
				shown, whole = briefContent(value, drop)
			}
			if !whole {
				omitted[field] = len(value)
			}
			return shown
		}
		return value
	})
	if !ok || !short {
		return false
	}
	b.Data, b.Omitted = data, omitted
	return true
}

// briefContent returns what lists show of the content of a tool call, and
// whether only the bytes of its media are missing. If its other blocks are
// long, it has the media alone, and nothing if there is too much of that.
func briefContent(content jsontext.Value, drop bool) (jsontext.Value, bool) {
	all, media, whole := []byte{'['}, []byte{'['}, content.Kind() == '['
	for n, block := range blocksOf(content) {
		short, ok := sized(block, drop)
		if ok {
			media = append(append(media, short...), ',')
		} else {
			short = block
		}
		if n == briefBlocks || len(media) > BriefBytes {
			return nil, false
		}
		if whole = whole && len(all)+len(short) < BriefBytes; whole {
			all = append(append(all, short...), ',')
		}
	}
	if !whole {
		all = media
	}
	if len(all) == 1 {
		return nil, false
	}
	all[len(all)-1] = ']'
	return all, whole
}

// blocksOf returns the blocks of a content, which in a message is one. Each
// is valid until the next.
func blocksOf(content jsontext.Value) iter.Seq2[int, jsontext.Value] {
	return func(yield func(int, jsontext.Value) bool) {
		if content.Kind() != '[' {
			yield(0, content)
			return
		}
		d := jsontext.NewDecoder(bytes.NewBuffer(content), lenient)
		if _, err := d.ReadToken(); err != nil {
			return
		}
		for n := 0; d.PeekKind() != ']'; n++ {
			block, err := d.ReadValue()
			if err != nil || !yield(n, block) {
				return
			}
		}
	}
}

// sized returns the block with the size of the file that it holds in place
// of the file's bytes, and with drop, that they were not kept.
func sized(block jsontext.Value, drop bool) (jsontext.Value, bool) {
	media, ok := turnrecord.MediaOf(json.RawMessage(block))
	if !ok {
		return nil, false
	}
	short, ok := edited(block, func(field string, value jsontext.Value) jsontext.Value {
		switch field {
		case "data", "size", "dropped":
			return nil
		case "resource":
			resource, _ := edited(value, func(field string, value jsontext.Value) jsontext.Value {
				if field == "text" || field == "blob" {
					return nil
				}
				return value
			})
			return resource
		}
		return value
	})
	if !ok {
		return nil, false
	}
	short = fmt.Appendf(short[:len(short)-1], `,"size":%d`, len(media.Data))
	if drop {
		short = append(short, `,"dropped":true`...)
	}
	return append(short, '}'), true
}

// shortened returns the body of an event with what lists show of its data,
// and the sizes of the long fields that are gone, or nil if it has nothing to
// leave out.
func shortened(name string, body json.RawMessage) json.RawMessage {
	var event brief
	kept, ok := edited(jsontext.Value(body), func(field string, value jsontext.Value) jsontext.Value {
		if field == "data" {
			event.Data = value
			event.shorten(name, true)
			return event.Data
		}
		return value
	})
	if !ok || event.Omitted == nil {
		return nil
	}
	if len(event.Omitted) == 0 {
		return json.RawMessage(kept)
	}
	sizes, err := json.Marshal(event.Omitted)
	if err != nil {
		return nil
	}
	kept = append(append(kept[:len(kept)-1], `,"dropped":`...), sizes...)
	return json.RawMessage(append(kept, '}'))
}

// edited returns the object with what edit returns for the value of each of
// its members, and without those for which it returns none.
func edited(object jsontext.Value, edit func(field string, value jsontext.Value) jsontext.Value) (jsontext.Value, bool) {
	d := jsontext.NewDecoder(bytes.NewBuffer(object), lenient)
	if start, err := d.ReadToken(); err != nil || start.Kind() != '{' {
		return nil, false
	}
	kept := []byte{'{'}
	for d.PeekKind() == '"' {
		name, err := d.ReadToken()
		if err != nil {
			return nil, false
		}
		field := name.String()
		value, err := d.ReadValue()
		if err != nil {
			return nil, false
		}
		if value = edit(field, value); value == nil {
			continue
		}
		if len(kept) > 1 {
			kept = append(kept, ',')
		}
		kept, _ = jsontext.AppendQuote(kept, field)
		kept = append(append(kept, ':'), value...)
	}
	_, err := d.ReadToken()
	return append(kept, '}'), err == nil
}

// Media returns the nth file in the content of the event, counted from 1 as
// in the lists that show its size.
func (e WorkEvent) Media(n int) (turnrecord.Media, bool) {
	var data struct{ Content jsontext.Value }
	if json.Unmarshal(e.Data, &data) != nil {
		return turnrecord.Media{}, false
	}
	for at, block := range blocksOf(data.Content) {
		if at == briefBlocks {
			break
		}
		media, ok := turnrecord.MediaOf(json.RawMessage(block))
		if !ok {
			continue
		}
		if n--; n == 0 {
			return media, true
		}
	}
	return turnrecord.Media{}, false
}
