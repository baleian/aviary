package store

import (
	"bytes"
	"encoding/json/jsontext"
	"hash/maphash"
	"iter"
)

// A fold is a long string in the output of a tool call that its content has
// too, and that is not stored again: its place, that of the one in the
// content, and its length. Places count in the body of the event as it came.
type fold struct {
	At  int `json:"at"`
	Of  int `json:"of"`
	Len int `json:"len"`
}

// folded returns the body of an event without the long strings of its output
// that its content has too, and where they were. A harness gives a picture as
// what a call returned and again as what it shows. The body stays JSON with
// the content whole, for a release that does not know of folds.
func folded(body []byte) ([]byte, []fold) {
	fields := members(body, members(body, span{0, len(body)})["data"])
	seed, shown := maphash.MakeSeed(), map[uint64]int{}
	for at, text := range longStrings(body, fields["content"]) {
		shown[maphash.Bytes(seed, text)] = at
	}
	var folds []fold
	var kept []byte
	from := 0
	for at, text := range longStrings(body, fields["output"]) {
		hash := maphash.Bytes(seed, text)
		of, ok := shown[hash]
		if !ok || !bytes.HasPrefix(body[of:], text) {
			continue
		}
		folds = append(folds, fold{at, of, len(text)})
		kept = append(kept, body[from:at]...)
		from = at + len(text)
	}
	if folds == nil {
		return body, nil
	}
	return append(kept, body[from:]...), folds
}

// unfolded returns the body as it came.
func unfolded(kept []byte, folds []fold) []byte {
	if len(folds) == 0 {
		return kept
	}
	size := len(kept)
	for _, f := range folds {
		size += f.Len
	}
	body := make([]byte, size)
	at := 0
	for _, f := range folds {
		kept = kept[copy(body[at:f.At], kept):]
		at = f.At + f.Len
	}
	copy(body[at:], kept)
	for _, f := range folds {
		copy(body[f.At:f.At+f.Len], body[f.Of:])
	}
	return body
}

// A span is a part of an event's body.
type span struct{ from, to int }

// members returns the values of the members of an object in the body.
func members(body []byte, object span) map[string]span {
	d := jsontext.NewDecoder(bytes.NewBuffer(body[object.from:object.to]), lenient)
	if start, err := d.ReadToken(); err != nil || start.Kind() != '{' {
		return nil
	}
	found := map[string]span{}
	for d.PeekKind() == '"' {
		name, err := d.ReadToken()
		if err != nil {
			return nil
		}
		field := name.String()
		value, err := d.ReadValue()
		if err != nil {
			return nil
		}
		to := object.from + int(d.InputOffset())
		found[field] = span{to - len(value), to}
	}
	return found
}

// longStrings returns the long strings in the part of the body with their
// places: each without the quotes, and without the head of a data URL.
func longStrings(body []byte, in span) iter.Seq2[int, []byte] {
	return func(yield func(int, []byte) bool) {
		for at := in.from; ; {
			length := bytes.IndexByte(body[at:in.to], '"')
			if length < 0 {
				return
			}
			text := body[at : at+length]
			at += length + 1
			// What is between two strings begins with one of these, and a quote
			// after a backslash does not end one.
			if length <= BriefBytes || bytes.IndexByte([]byte("[]{}:, \t\r\n"), text[0]) >= 0 || text[length-1] == '\\' {
				continue
			}
			if bytes.HasPrefix(text, []byte("data:")) {
				text = text[bytes.IndexByte(text, ',')+1:]
			}
			if len(text) > BriefBytes && !yield(at-1-len(text), text) {
				return
			}
		}
	}
}
