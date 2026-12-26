package turnrecord

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	v1 "aviary/api/v1"
)

const (
	// Inline is the most JSON of a value that is stored with its item. A
	// runner sends what is longer ahead of the value, in bodies.
	Inline = 4 << 10
	// headBytes is what an item has of a longer text.
	headBytes = 1 << 10
	// maxValue is the most JSON of a value that an event may have. It is more
	// than a runner leaves in one, and keeps a page of items small.
	maxValue = 64 << 10
	// saidSuffix tells the body of a message or a thought, which can grow.
	saidSuffix = ".said"
)

// Value is a field of an item: its JSON, and where the rest of it is.
type Value struct {
	// The bytes are kept as they came. PostgreSQL's own JSON has no NUL.
	JSON   []byte    `json:"value"`
	Bodies []v1.Body `json:"bodies,omitempty"`
}

func (v Value) is(other Value) bool {
	return bytes.Equal(v.JSON, other.JSON) && slices.Equal(v.Bodies, other.Bodies)
}

// digest tells the value from another once the database alone has it.
func (v Value) digest() [sha256.Size]byte {
	bodies, _ := json.Marshal(v.Bodies)
	h := sha256.New()
	fmt.Fprintf(h, "%d ", len(v.JSON))
	h.Write(v.JSON)
	h.Write(bodies)
	return [sha256.Size]byte(h.Sum(nil))
}

// Body is a part of a body, to be stored from Start on.
type Body struct {
	ID    string
	Start int64
	Data  []byte
}

// PieceOf returns the part of a body that a runner's event has.
func PieceOf(data []byte) (Body, error) {
	var piece struct {
		Body  string
		Start int64
		Text  string
	}
	if json.Unmarshal(data, &piece) != nil || !validID(piece.Body) || strings.ContainsRune(piece.Body, '.') || piece.Start < 0 || piece.Text == "" {
		return Body{}, fmt.Errorf("%w: piece of a body", ErrConflict)
	}
	return Body{ID: piece.Body, Start: piece.Start, Data: []byte(piece.Text)}, nil
}

func validID(id string) bool {
	return id != "" && len(id) <= 64 && !strings.ContainsFunc(id, func(c rune) bool {
		return c != '.' && (c < '0' || c > '9') && (c < 'a' || c > 'z')
	})
}

// valuesOf takes an event or an item apart into the values of its fields.
func valuesOf(data []byte, bodies []v1.Body) (map[string]Value, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		return nil, fmt.Errorf("%w: missing fields", ErrConflict)
	}
	values := make(map[string]Value, len(fields))
	for name, value := range fields {
		var compact bytes.Buffer
		if err := json.Compact(&compact, value); err != nil {
			return nil, err
		}
		values[name] = Value{JSON: compact.Bytes()}
	}
	for _, b := range bodies {
		value, ok := values[b.Field()]
		if !ok || inHeader(b.Field()) || b.At[0] != '/' || strings.ContainsRune(b.At, 0) ||
			!validID(b.ID) || b.End <= 0 || b.SHA256 != "" && !validID(b.SHA256) {
			return nil, fmt.Errorf("%w: body %q at %q", ErrConflict, b.ID, b.At)
		}
		value.Bodies = append(value.Bodies, b)
		values[b.Field()] = value
	}
	return values, nil
}

// cuts reports whether the Supervisor itself takes what is long out of the
// field of a runner's event: a text that goes on, and all that is drawn or
// answered on a surface. No other field may have more than maxValue.
func cuts(kind, field string) bool {
	switch kind {
	case itemMessage, itemThought:
		return field == "text"
	case itemSurface:
		return field != "id" && field != "request"
	}
	return false
}

// EventBodies returns the data of a runner's event, and the bodies that it
// names beside it.
func EventBodies(data []byte) (json.RawMessage, []v1.Body, error) {
	if !bytes.Contains(data, []byte(`"bodies"`)) {
		return data, nil, nil
	}
	var fields map[string]json.RawMessage
	var bodies []v1.Body
	if err := json.Unmarshal(data, &fields); err != nil || fields["bodies"] == nil {
		return data, nil, err
	}
	if json.Unmarshal(fields["bodies"], &bodies) != nil {
		return nil, nil, fmt.Errorf("%w: bodies of an event", ErrConflict)
	}
	delete(fields, "bodies")
	rest, err := json.Marshal(fields)
	return rest, bodies, err
}

// kept returns the value as an item has it, and the body that takes what is
// longer. Values of the Supervisor itself need this: a runner's come cut.
func kept(id, name string, value json.RawMessage) (Value, *Body) {
	if len(value) <= Inline {
		return Value{JSON: value}, nil
	}
	ref := v1.Body{At: "/" + name, ID: id + "." + name, End: int64(len(value)), JSON: true}
	if value[0] != '"' {
		return Value{JSON: []byte("null"), Bodies: []v1.Body{ref}}, &Body{ID: ref.ID, Data: value}
	}
	text, err := jsontext.AppendUnquote(nil, value)
	if err != nil {
		return Value{JSON: value}, nil
	}
	ref.JSON, ref.End = false, int64(len(text))
	return Value{JSON: quoted(headOf(text)), Bodies: []v1.Body{ref}}, &Body{ID: ref.ID, Data: text}
}

// headOf returns the beginning of a text that has a body of its own.
func headOf(text []byte) []byte {
	head := text[:min(headBytes, len(text))]
	for i := 0; i < utf8.UTFMax-1 && !utf8.Valid(head); i++ {
		head = head[:len(head)-1]
	}
	return head
}

func quoted(text []byte) []byte {
	value, _ := jsontext.AppendQuote(nil, text)
	return value
}

// Change is what a save writes of an item.
type Change struct {
	Seq       int
	MessageID string
	Header    json.RawMessage
	Fields    map[string]Value
	Partial   bool   // Fields that it does not name stay as they are.
	Bodies    []Body // What the values name that no runner sent.
}

// inHeader reports whether the field is written with every change of its item.
func inHeader(name string) bool {
	switch name {
	case "", "id", "status", "kind", "started_at", "ended_at", "outcome", "option_id", "surface", "request", "asked":
		return true
	}
	return strings.ContainsRune(name, 0)
}

// Item is an item of a turn as clients see it.
type Item struct {
	Seq  int
	Item json.RawMessage
	// Bodies tell where the rest of its long values is.
	Bodies []v1.Body
	// MessageID is the runner's JSON message_id, empty when omitted.
	// It determines whether a later delta continues this item.
	MessageID string
}

// Assemble returns the item that is stored as a header and the values of its
// other fields.
func Assemble(seq int, messageID string, header []byte, fields map[string]Value) (Item, error) {
	item := Item{Seq: seq, MessageID: messageID}
	var shown map[string]json.RawMessage
	if json.Unmarshal(header, &shown) != nil || shown["type"] == nil {
		return Item{}, ErrConflict
	}
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		if shown[name] != nil || !json.Valid(fields[name].JSON) {
			return Item{}, ErrConflict
		}
		shown[name] = fields[name].JSON
		item.Bodies = append(item.Bodies, fields[name].Bodies...)
	}
	var all bytes.Buffer
	encoder := json.NewEncoder(&all)
	encoder.SetEscapeHTML(false) // The bytes tell a value from another.
	if err := encoder.Encode(shown); err != nil {
		return Item{}, err
	}
	item.Item = bytes.TrimSpace(all.Bytes())
	return item, nil
}

// Kind returns the item's type.
func (i Item) Kind() string {
	var item struct{ Type string }
	_ = json.Unmarshal(i.Item, &item)
	return item.Type
}

// IsSurface reports whether the item is a surface. Its messages have to be
// whole for Restore to go on with it.
func (i Item) IsSurface() bool {
	return bytes.Contains(i.Item, []byte(`"type":"surface"`)) && i.Kind() == itemSurface
}

// Told returns the item as an event would tell of it, with its bodies.
func (i Item) Told() json.RawMessage {
	if i.Bodies == nil {
		return i.Item
	}
	bodies, _ := json.Marshal(i.Bodies)
	told := append(bytes.TrimSuffix(bytes.Clone(i.Item), []byte("}")), `,"bodies":`...)
	return append(append(told, bodies...), '}')
}

// Whole returns the item with all of its values.
func (i Item) Whole(read func(id string, end int64) ([]byte, error)) (Item, error) {
	var err error
	i.Item, err = v1.Whole(i.Item, i.Bodies, func(b v1.Body) ([]byte, error) { return read(b.ID, b.End) })
	i.Bodies = nil
	return i, err
}

// whole reports whether the item has all of the text that the body has. A
// message or a thought names its body also then: it can still grow.
func (i Item) whole(b v1.Body) bool {
	return b.At == "/text" && !b.JSON && b.End <= Inline && strings.HasSuffix(b.ID, saidSuffix)
}

// Continues reports whether Restore can go on from the items: the text that
// was said last can still grow, and so can each surface.
func Continues(items []Item) bool {
	for n, item := range items {
		if item.Bodies == nil {
			continue
		}
		if item.IsSurface() || n == len(items)-1 && slices.ContainsFunc(item.Bodies, func(b v1.Body) bool {
			return strings.HasSuffix(b.ID, saidSuffix) && !item.whole(b)
		}) {
			return false
		}
	}
	return true
}

// Excerpts returns the values of the item that are not whole, and that of its
// text if it is a message or a thought.
func (i Item) Excerpts(turn string) (excerpts []v1.Excerpt, source *v1.Excerpt) {
	for _, b := range i.Bodies {
		e := v1.Excerpt{TurnID: turn, Item: i.Seq, Body: b}
		if b.At == "/text" && strings.HasSuffix(b.ID, saidSuffix) {
			source = &e
		}
		if !i.whole(b) {
			excerpts = append(excerpts, e)
		}
	}
	return excerpts, source
}
