package v1

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

// Body tells where the rest of a long value is. The value itself has only
// what a list shows of it.
type Body struct {
	// At is the JSON Pointer of the value. A value comes before those
	// that are inside of it.
	At string `json:"at"`
	// ID names the body among those of the turn or of the background work.
	// The value has the first End bytes of it. A text can grow, which adds
	// to its body and leaves the bytes before End as they are.
	ID  string `json:"body"`
	End int64  `json:"end"`
	// SHA256 is that of these bytes, where the runner told it.
	SHA256 string `json:"sha256,omitempty"`
	// The text at At is no more than the beginning of the body, unless
	// Appends says that the body goes on after it, as after the head of a
	// data URL.
	Appends bool `json:"appends,omitempty"`
	// JSON says that the body is the JSON of the value, which is null here.
	JSON bool `json:"json,omitempty"`
	// Dropped says that there was no room to keep the body.
	Dropped bool `json:"dropped,omitempty"`
}

// Field returns the name of the member that the value is in.
func (b Body) Field() string {
	name, _, _ := strings.Cut(strings.TrimPrefix(b.At, "/"), "/")
	return unescape(name)
}

// Whole returns the JSON with all that it was given without. read returns the
// first End bytes of a body.
func Whole(value json.RawMessage, bodies []Body, read func(Body) ([]byte, error)) (json.RawMessage, error) {
	if len(bodies) == 0 {
		return value, nil
	}
	root, err := decoded(value)
	if err != nil {
		return nil, err
	}
	for _, b := range bodies {
		data, err := read(b)
		if err != nil {
			return nil, err
		}
		if root, err = replaced(root, strings.Split(b.At, "/")[1:], func(old any) (any, error) {
			if b.JSON {
				return decoded(data)
			}
			text, ok := old.(string)
			if !ok {
				return nil, errNoPlace
			}
			if !b.Appends {
				text = ""
			}
			return text + string(data), nil
		}); err != nil {
			return nil, err
		}
	}
	var whole bytes.Buffer
	encoder := json.NewEncoder(&whole)
	encoder.SetEscapeHTML(false)
	err = encoder.Encode(root)
	return bytes.TrimSpace(whole.Bytes()), err
}

func decoded(data []byte) (value any, err error) {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	err = d.Decode(&value)
	return value, err
}

var errNoPlace = errors.New("a body has no place in the value")

func replaced(in any, path []string, with func(old any) (any, error)) (any, error) {
	if len(path) == 0 {
		return with(in)
	}
	switch in := in.(type) {
	case map[string]any:
		name := unescape(path[0])
		next, err := replaced(in[name], path[1:], with)
		in[name] = next
		return in, err
	case []any:
		n, err := strconv.Atoi(path[0])
		if err != nil || n < 0 || n >= len(in) {
			return nil, errNoPlace
		}
		in[n], err = replaced(in[n], path[1:], with)
		return in, err
	}
	return nil, errNoPlace
}

func unescape(name string) string {
	return strings.ReplaceAll(strings.ReplaceAll(name, "~1", "/"), "~0", "~")
}

// Excerpt is a value of a turn that a page has only in part. Item counts
// from one. Zero is the turn itself: its message, or why it failed.
type Excerpt struct {
	TurnID string `json:"turn_id"`
	Item   int    `json:"item"`
	Body
	// Media says that the message of a turn has files, which its beginning
	// does not show.
	Media bool `json:"media,omitempty"`
}

// ItemPage continues the items of a single turn at the requested revision.
type ItemPage struct {
	Surfaces        []string          `json:"surfaces,omitempty"`
	SurfaceRequests []SurfaceRequest  `json:"surface_requests,omitempty"`
	Items           []json.RawMessage `json:"items"`
	// Sources tell how much of each message and thought is saved, also of
	// those that are whole.
	Sources  []Excerpt `json:"sources,omitempty"`
	Excerpts []Excerpt `json:"excerpts,omitempty"`
	NextItem int       `json:"next_item,omitempty"`
	Revision int64     `json:"revision"`
}
