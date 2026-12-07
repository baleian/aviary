// Package preview cuts the texts in what a turn said and did, as the
// database keeps a preview of it, and stands in for the strings that a
// runner moved out of a turn's tool events.
package preview

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"unicode/utf8"
)

// MovedValue is the field of an object that stands for a string that the
// runner moved out of a tool event: {"aviary_value": <reference>, "size":
// <bytes>, "head": <its first bytes>}.
const MovedValue = "aviary_value"

// Moved is a string that the runner moved out of a tool event.
type Moved struct {
	Reference string `json:"aviary_value"`
	Size      int    `json:"size"`
	Head      string `json:"head"`
}

// valid reports whether the object is one that a runner makes, which names
// a string of the same turn: its reference is a number from 1, and its head
// is no longer than the string. A tool's output may hold any object, and an
// object that is not valid is left as it is.
func (m Moved) valid() bool {
	if m.Reference == "" || len(m.Reference) > 9 || m.Reference[0] == '0' || len(m.Head) > m.Size {
		return false
	}
	for _, digit := range m.Reference {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}

// cut returns the moved string's head, cut to its first longest bytes if it
// is longer and longest is above 0, followed by how many bytes of the string
// it lacks.
func (m Moved) cut(longest int) string {
	end := len(m.Head)
	if longest > 0 && longest < end {
		end = boundary(m.Head, longest)
	}
	return m.Head[:end] + "... [" + strconv.Itoa(m.Size-end) + " more bytes cut]"
}

// held names the fields of a turn's items and messages whose strings hold
// what was said and done. Other fields, such as types, IDs, statuses and the
// bytes of files, are never cut.
var held = map[string]bool{"text": true, "input": true, "output": true, "content": true, "meta": true, "data": true}

// Cut returns the JSON value with each string in a field that held names,
// at any depth, cut to its first longest bytes if it is longer, at a
// character's boundary, and followed by how many bytes were cut, as in
// "abc... [12 more bytes cut]". A moved string becomes its head, cut so too,
// and followed by how many bytes of the string it lacks. It reports whether
// it cut a string. Everything else stays as it was, in the same order. A
// longest of 0 or less cuts nothing.
func Cut(value json.RawMessage, longest int) (json.RawMessage, bool, error) {
	if longest <= 0 || len(value) == 0 {
		return value, false, nil
	}
	var cut bool
	out, err := walk(value, false, visitor{
		text: func(text string, isHeld bool) string {
			if !isHeld {
				return text
			}
			cutText, didCut := Text(text, longest)
			cut = cut || didCut
			return cutText
		},
		moved: func(moved Moved) (any, error) {
			cut = true
			return moved.cut(longest), nil
		},
	})
	if err != nil {
		return nil, false, fmt.Errorf("cut the texts of a value: %w", err)
	}
	return out, cut, nil
}

// Resolve returns the JSON value with each moved string whole, as fetch
// returns it. A moved string that fetch does not find becomes its head,
// followed by how many bytes it lacks.
func Resolve(value json.RawMessage, fetch func(reference string) (string, bool, error)) (json.RawMessage, error) {
	if !hasMoved(value) {
		return value, nil
	}
	return walk(value, false, visitor{
		moved: func(moved Moved) (any, error) {
			whole, found, err := fetch(moved.Reference)
			switch {
			case err != nil:
				return nil, err
			case !found:
				return moved.cut(0), nil
			}
			return whole, nil
		},
	})
}

// Flatten returns the JSON value with each moved string as its head,
// followed by how many bytes it lacks.
func Flatten(value json.RawMessage) (json.RawMessage, error) {
	if !hasMoved(value) {
		return value, nil
	}
	return walk(value, false, visitor{
		moved: func(moved Moved) (any, error) { return moved.cut(0), nil },
	})
}

// References returns the references of the moved strings in the JSON value,
// in order.
func References(value json.RawMessage) ([]string, error) {
	if !hasMoved(value) {
		return nil, nil
	}
	var references []string
	_, err := walk(value, false, visitor{
		moved: func(moved Moved) (any, error) {
			references = append(references, moved.Reference)
			return nil, nil
		},
	})
	return references, err
}

// hasMoved reports whether the JSON value may have a moved string.
func hasMoved(value json.RawMessage) bool {
	return bytes.Contains(value, []byte(`"`+MovedValue+`"`))
}

// Text returns the text cut to its first longest bytes, at a character's
// boundary, and followed by how many bytes were cut, and whether it cut it.
func Text(text string, longest int) (string, bool) {
	if longest <= 0 || len(text) <= longest {
		return text, false
	}
	end := boundary(text, longest)
	return text[:end] + "... [" + strconv.Itoa(len(text)-end) + " more bytes cut]", true
}

// boundary returns the end of the text's first longest bytes, at a
// character's boundary.
func boundary(text string, longest int) int {
	end := longest
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return end
}

// visitor says what walk does with what it meets. A nil function leaves
// what it would get as it is.
type visitor struct {
	// text returns a string in place of the string, which is in a field
	// that held names if isHeld.
	text func(text string, isHeld bool) string
	// moved returns a value in place of the object of a moved string, or
	// nil to leave the object as it is.
	moved func(moved Moved) (any, error)
}

// walk returns the JSON value as the visitor has it, with everything else
// as it was, in the same order. isHeld reports whether the value is in a
// field that held names.
func walk(value json.RawMessage, isHeld bool, visit visitor) (json.RawMessage, error) {
	value = bytes.TrimSpace(value)
	if len(value) == 0 {
		return nil, fmt.Errorf("no value")
	}
	var out bytes.Buffer
	switch value[0] {
	case '{':
		if visit.moved != nil && hasMoved(value) {
			var moved Moved
			if json.Unmarshal(value, &moved) == nil && moved.valid() {
				instead, err := visit.moved(moved)
				if err != nil || instead == nil {
					return value, err
				}
				return encode(instead)
			}
		}
		decoder := json.NewDecoder(bytes.NewReader(value))
		if _, err := decoder.Token(); err != nil {
			return nil, err
		}
		out.WriteByte('{')
		for first := true; decoder.More(); first = false {
			key, err := decoder.Token()
			if err != nil {
				return nil, err
			}
			name, isName := key.(string)
			if !isName {
				return nil, fmt.Errorf("a key is not a string")
			}
			var field json.RawMessage
			if err := decoder.Decode(&field); err != nil {
				return nil, err
			}
			walked, err := walk(field, isHeld || held[name], visit)
			if err != nil {
				return nil, err
			}
			if !first {
				out.WriteByte(',')
			}
			encodedName, _ := encode(name)
			out.Write(encodedName)
			out.WriteByte(':')
			out.Write(walked)
		}
		if _, err := decoder.Token(); err != nil {
			return nil, err
		}
		out.WriteByte('}')
	case '[':
		var items []json.RawMessage
		if err := json.Unmarshal(value, &items); err != nil {
			return nil, err
		}
		out.WriteByte('[')
		for i, item := range items {
			walked, err := walk(item, isHeld, visit)
			if err != nil {
				return nil, err
			}
			if i > 0 {
				out.WriteByte(',')
			}
			out.Write(walked)
		}
		out.WriteByte(']')
	case '"':
		if visit.text == nil {
			return value, nil
		}
		var text string
		if err := json.Unmarshal(value, &text); err != nil {
			return nil, err
		}
		return encode(visit.text(text, isHeld))
	default:
		if !json.Valid(value) {
			return nil, fmt.Errorf("not JSON")
		}
		return value, nil
	}
	return out.Bytes(), nil
}

// encode returns the value as JSON, without escaping HTML.
func encode(value any) (json.RawMessage, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	// Encode ends the value with a newline.
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}
