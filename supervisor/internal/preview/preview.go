// Package preview cuts the texts in what a turn said and did, as the
// database keeps a preview of it, and stands in for the strings that a
// runner moved out of a turn's tool events.
package preview

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// MovedValue is the field of an object that stands for a string that the
// runner moved out of a tool event: {"aviary_value": <reference>, "size":
// <bytes>, "head": <its first bytes>}.
const MovedValue = "aviary_value"

// joinedValue is the field of an object that stands for a string joined from
// pieces, some of which the runner moved out of their events:
// {"aviary_joined": [<piece>, ...]}, each piece a string or the object of a
// moved string.
const joinedValue = "aviary_joined"

// Moved is a string that the runner moved out of a tool event.
type Moved struct {
	Reference string `json:"aviary_value"`
	Size      int    `json:"size"`
	Head      string `json:"head"`
}

// Joined is a string that its pieces make, in order, such as a tool's output
// that a harness tells in pieces. A piece is a string, or the object of a
// string that the runner moved out of its event. The zero value has no
// pieces.
type Joined struct {
	// pieces holds the pieces up to the last moved one, and text the
	// strings that follow it.
	pieces []json.RawMessage
	text   strings.Builder
	added  bool
}

// Add adds the next piece. It returns an error, and adds nothing, if the
// piece is neither a string nor the object of a moved string.
func (j *Joined) Add(piece json.RawMessage) error {
	var text string
	if json.Unmarshal(piece, &text) == nil {
		j.text.WriteString(text)
		j.added = true
		return nil
	}
	var moved Moved
	if json.Unmarshal(piece, &moved) != nil || !moved.valid() {
		return errors.New("a piece is neither a string nor a moved string")
	}
	j.pieces = append(j.pieces, j.flushed()...)
	j.pieces = append(j.pieces, piece)
	j.added = true
	return nil
}

// Value returns the JSON value of the string, or nil if it has no pieces:
// the string, if no piece was moved, and the moved string, if it is the only
// piece. Otherwise it is an object that stands for the string, which Cut,
// Resolve and Flatten take as they take a moved string.
func (j *Joined) Value() json.RawMessage {
	if !j.added {
		return nil
	}
	pieces := slices.Clip(j.pieces)
	if j.text.Len() > 0 || len(pieces) == 0 {
		text, _ := encode(j.text.String())
		pieces = append(pieces, text)
	}
	if len(pieces) == 1 {
		return pieces[0]
	}
	joined, _ := encode(map[string][]json.RawMessage{joinedValue: pieces})
	return joined
}

// flushed returns the strings that follow the last moved piece as a piece,
// and forgets them, or nothing if there are none.
func (j *Joined) flushed() []json.RawMessage {
	if j.text.Len() == 0 {
		return nil
	}
	text, _ := encode(j.text.String())
	j.text.Reset()
	return []json.RawMessage{text}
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

// piece is a piece of a string that an object stands for: a text, or a
// moved string.
type piece struct {
	text  string
	moved *Moved
}

// piecesOf returns the pieces of the string that the JSON object stands for,
// if it is the object of a moved string, or of a string joined from pieces
// of which at least one is moved.
func piecesOf(object json.RawMessage) ([]piece, bool) {
	var moved Moved
	if json.Unmarshal(object, &moved) == nil && moved.valid() {
		return []piece{{moved: &moved}}, true
	}
	var joined struct {
		Pieces []json.RawMessage `json:"aviary_joined"`
	}
	if !bytes.Contains(object, []byte(`"`+joinedValue+`"`)) || json.Unmarshal(object, &joined) != nil {
		return nil, false
	}
	pieces := make([]piece, len(joined.Pieces))
	found := false
	for i, each := range joined.Pieces {
		if json.Unmarshal(each, &pieces[i].text) == nil {
			continue
		}
		var moved Moved
		if json.Unmarshal(each, &moved) != nil || !moved.valid() {
			return nil, false
		}
		pieces[i].moved, found = &moved, true
	}
	return pieces, found
}

// cut returns the start of the string that the pieces make, up to the end
// of the head of its first moved piece, cut to its first longest bytes if it
// is longer and longest is above 0, and followed by how many bytes of the
// string it lacks.
func cut(pieces []piece, longest int) string {
	var head strings.Builder
	size, known := 0, true
	for _, each := range pieces {
		text, length := each.text, len(each.text)
		if each.moved != nil {
			text, length = each.moved.Head, each.moved.Size
		}
		if known {
			head.WriteString(text)
			known = each.moved == nil
		}
		size += length
	}
	text := head.String()
	end := len(text)
	if longest > 0 && longest < end {
		end = boundary(text, longest)
	}
	return text[:end] + "... [" + strconv.Itoa(size-end) + " more bytes cut]"
}

// held names the fields of a turn's items and messages whose strings hold
// what was said and done. Other fields, such as types, IDs, statuses and the
// bytes of files, are never cut.
var held = map[string]bool{"text": true, "input": true, "output": true, "content": true, "meta": true, "data": true}

// Cut returns the JSON value with each string in a field that held names,
// at any depth, cut to its first longest bytes if it is longer, at a
// character's boundary, and followed by how many bytes were cut, as in
// "abc... [12 more bytes cut]". A moved string becomes its head, cut so too,
// and followed by how many bytes of the string it lacks. A joined string
// becomes its start, up to the end of the head of its first moved piece, cut
// and followed so too. It reports whether it cut a string. Everything else
// stays as it was, in the same order. A longest of 0 or less cuts nothing.
func Cut(value json.RawMessage, longest int) (json.RawMessage, bool, error) {
	if longest <= 0 || len(value) == 0 {
		return value, false, nil
	}
	var didCut bool
	out, err := walk(value, false, visitor{
		text: func(text string, isHeld bool) string {
			if !isHeld {
				return text
			}
			cutText, isCut := Text(text, longest)
			didCut = didCut || isCut
			return cutText
		},
		moved: func(pieces []piece) (any, error) {
			didCut = true
			return cut(pieces, longest), nil
		},
	})
	if err != nil {
		return nil, false, fmt.Errorf("cut the texts of a value: %w", err)
	}
	return out, didCut, nil
}

// Preview returns the JSON value as a turn's preview keeps it: with its
// texts cut as Cut cuts them, except that the picture of each ACP image
// block, {"type": "image", "data": <base64>, "mimeType"}, that is longer
// than longest becomes the thumbnail that thumbnail makes of the whole
// picture, if it makes one: {"type": "image", "mimeType": "image/jpeg",
// "data": <base64>, "thumbnail": true}. fetch returns the strings that the
// runner moved out of the turn's events. It reports whether the preview
// lacks anything of the value. A longest of 0 or less cuts nothing.
func Preview(value json.RawMessage, longest int, fetch func(reference string) (string, bool, error), thumbnail func(picture string) (string, bool)) (json.RawMessage, bool, error) {
	if longest <= 0 || len(value) == 0 {
		return value, false, nil
	}
	var didCut bool
	out, err := walk(value, false, visitor{
		text: func(text string, isHeld bool) string {
			if !isHeld {
				return text
			}
			cutText, isCut := Text(text, longest)
			didCut = didCut || isCut
			return cutText
		},
		moved: func(pieces []piece) (any, error) {
			didCut = true
			return cut(pieces, longest), nil
		},
		picture: func(data json.RawMessage) (any, error) {
			picture, found, err := pictureOf(data, longest, fetch)
			if err != nil || !found {
				return nil, err
			}
			small, made := thumbnail(picture)
			if !made {
				return nil, nil
			}
			didCut = true
			return thumbnailBlock{Type: "image", MimeType: "image/jpeg", Data: small, Thumbnail: true}, nil
		},
	})
	if err != nil {
		return nil, false, fmt.Errorf("make a preview of a value: %w", err)
	}
	return out, didCut, nil
}

// pictureOf returns the picture that an image block's data holds, whole,
// with its moved pieces as fetch returns them, if it is longer than longest
// and no longer than maxPictureBytes. It returns false for a picture that
// is shorter or longer, or of which fetch does not find a moved piece.
func pictureOf(data json.RawMessage, longest int, fetch func(reference string) (string, bool, error)) (string, bool, error) {
	var picture string
	if json.Unmarshal(data, &picture) == nil {
		return picture, len(picture) > longest && len(picture) <= maxPictureBytes, nil
	}
	pieces, found := piecesOf(data)
	if !found {
		return "", false, nil
	}
	size := 0
	for _, each := range pieces {
		size += len(each.text)
		if each.moved != nil {
			size += each.moved.Size
		}
	}
	if size <= longest || size > maxPictureBytes {
		return "", false, nil
	}
	var whole strings.Builder
	for _, each := range pieces {
		if each.moved == nil {
			whole.WriteString(each.text)
			continue
		}
		text, found, err := fetch(each.moved.Reference)
		if err != nil || !found {
			return "", false, err
		}
		whole.WriteString(text)
	}
	return whole.String(), true, nil
}

// Resolve returns the JSON value with each moved or joined string whole,
// with the moved strings as fetch returns them. A string with a moved piece
// that fetch does not find becomes its start, up to the end of that piece's
// head, followed by how many bytes it lacks.
func Resolve(value json.RawMessage, fetch func(reference string) (string, bool, error)) (json.RawMessage, error) {
	if !hasMoved(value) {
		return value, nil
	}
	return walk(value, false, visitor{
		moved: func(pieces []piece) (any, error) {
			var whole strings.Builder
			for i, each := range pieces {
				if each.moved == nil {
					whole.WriteString(each.text)
					continue
				}
				text, found, err := fetch(each.moved.Reference)
				switch {
				case err != nil:
					return nil, err
				case !found:
					return cut(append([]piece{{text: whole.String()}}, pieces[i:]...), 0), nil
				}
				whole.WriteString(text)
			}
			return whole.String(), nil
		},
	})
}

// Flatten returns the JSON value with each moved string as its head, and
// each joined string as its start, up to the end of the head of its first
// moved piece, followed by how many bytes it lacks.
func Flatten(value json.RawMessage) (json.RawMessage, error) {
	if !hasMoved(value) {
		return value, nil
	}
	return walk(value, false, visitor{
		moved: func(pieces []piece) (any, error) { return cut(pieces, 0), nil },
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
		moved: func(pieces []piece) (any, error) {
			for _, each := range pieces {
				if each.moved != nil {
					references = append(references, each.moved.Reference)
				}
			}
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
	// moved returns a value in place of the object of a moved or a joined
	// string, given the string's pieces, or nil to leave the object as it
	// is.
	moved func(pieces []piece) (any, error)
	// picture returns a value in place of an ACP image block, given its
	// data, or nil to walk the block as any other object.
	picture func(data json.RawMessage) (any, error)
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
		if visit.picture != nil && bytes.Contains(value, []byte(`"image"`)) {
			var block struct {
				Type string          `json:"type"`
				Data json.RawMessage `json:"data"`
			}
			if json.Unmarshal(value, &block) == nil && block.Type == "image" && len(block.Data) > 0 {
				instead, err := visit.picture(block.Data)
				if err != nil {
					return nil, err
				}
				if instead != nil {
					return encode(instead)
				}
			}
		}
		if visit.moved != nil && hasMoved(value) {
			if pieces, found := piecesOf(value); found {
				instead, err := visit.moved(pieces)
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
