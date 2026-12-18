// Package turnrecord assembles a turn from runner events and accepted answers.
package turnrecord

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"maps"
	"slices"
	"strings"
)

// Runner events that make up the items of a turn.
const (
	messageDelta      = "message.delta"
	thoughtDelta      = "thought.delta"
	toolCall          = "tool.call"
	toolUpdate        = "tool.update"
	planUpdate        = "plan.update"
	mcpUnsupported    = "mcp.unsupported"
	ApprovalRequested = "approval.requested"
	ApprovalResolved  = "approval.resolved"
	SurfaceUpdate     = "surface.update"
	SurfaceWaiting    = "surface.waiting"
	SurfaceAnswered   = "surface.answered"
	SurfaceCancelled  = "surface.cancelled"
)

// Item types.
const (
	itemMessage        = "message"
	itemThought        = "thought"
	itemToolCall       = "tool_call"
	itemPlan           = "plan"
	itemMcpUnsupported = "mcp_unsupported"
	itemApproval       = "approval"
	itemSurface        = "surface"
	itemAnswer         = "answer"
)

// Record keeps items in the order they began and requests in the order
// the runner opened them. Later events can edit earlier items in place.
type Record struct {
	items []*item
	// New items are the suffix after saved. Only edits to older items
	// need tracking, so readers never have to build this index.
	saved    int
	released int
	edits    map[int]bool
	// Tools and surfaces can be updated after other items have begun.
	tools    map[string]*item
	surfaces map[string]*item
	plan     *item
	asked    []*Request
	requests map[string]*Request
}

func New() *Record {
	return &Record{
		tools: map[string]*item{}, surfaces: map[string]*item{},
		requests: map[string]*Request{},
	}
}

// Item is one item at its original, one-based position in the turn.
type Item struct {
	Seq  int
	Item json.RawMessage
	// MessageID is the runner's JSON message_id, empty when omitted.
	// It determines whether a later delta continues this item.
	MessageID string
}

type item struct {
	seq  int
	kind string
	// messageID is set for messages and thoughts, and either text or blocks,
	// the content blocks that are not text.
	messageID json.RawMessage
	text      strings.Builder
	blocks    []json.RawMessage
	// fields is set for all other kinds.
	fields map[string]json.RawMessage
	// messages and asked are set for surfaces.
	messages []json.RawMessage
	asked    bool
}

// Delta describes new content and transitions that require a checkpoint.
type Delta struct {
	Text  string
	Block json.RawMessage
	// Begins reports whether the text begins an item. Otherwise it continues
	// the turn's last item.
	Begins bool
	// Thought reports whether the agent thinks the text, rather than says it.
	Thought bool
	// ToolBoundary marks a call or a terminal status, including edits to old calls.
	ToolBoundary bool
	// Request is set when the runner opens or resolves a request.
	Request *Request
}

// Requests returns the turn's requests for a person, oldest first.
func (r *Record) Requests() []Request {
	asked := make([]Request, len(r.asked))
	for i, each := range r.asked {
		asked[i] = *each
	}
	return asked
}

func (r *Record) addRequest(a Request) *Request {
	r.asked = append(r.asked, &a)
	r.requests[a.ID] = &a
	return &a
}

func requestDelta(a Request) Delta {
	return Delta{Request: &a}
}

// Add applies a runner event and returns any new content or request transition.
// Events unrelated to the record have no effect.
func (r *Record) Add(eventType, data string) (Delta, error) {
	var kind string
	switch eventType {
	case messageDelta:
		kind = itemMessage
	case thoughtDelta:
		kind = itemThought
	case toolCall, toolUpdate:
		kind = itemToolCall
	case planUpdate:
		kind = itemPlan
	case mcpUnsupported:
		kind = itemMcpUnsupported
	case ApprovalRequested, ApprovalResolved:
		kind = itemApproval
	case SurfaceUpdate, SurfaceWaiting, SurfaceAnswered, SurfaceCancelled:
		kind = itemSurface
	default:
		return Delta{}, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(data), &fields); err != nil {
		return Delta{}, err
	}
	if fields == nil {
		return Delta{}, errors.New("missing event fields")
	}
	switch kind {
	case itemToolCall:
		// An update holds only the fields that changed.
		id, err := itemID(fields)
		if err != nil {
			return Delta{}, err
		}
		call, found := r.tools[id]
		if !found {
			call = r.begin(itemToolCall)
			call.fields = map[string]json.RawMessage{}
			r.tools[id] = call
		}
		r.merge(call, fields)
		status := fields["status"]
		return Delta{ToolBoundary: eventType == toolCall || sameValue(status, json.RawMessage(`"completed"`)) ||
			sameValue(status, json.RawMessage(`"failed"`))}, nil
	case itemPlan:
		if r.plan == nil {
			r.plan = r.begin(itemPlan)
		}
		if r.changed(r.plan) || !maps.EqualFunc(r.plan.fields, fields, sameValue) {
			r.plan.fields = fields
			r.edited(r.plan)
		}
	case itemMcpUnsupported:
		r.begin(itemMcpUnsupported).fields = fields
	case itemApproval:
		return r.ask(eventType, data, fields)
	case itemSurface:
		return r.draw(eventType, fields)
	default:
		return r.say(kind, fields)
	}
	return Delta{}, nil
}

// say adds a message or thought delta, and returns the text or the block
// that it adds. It extends the last item if that is the same message or
// thought, of text or of blocks as the delta is, and starts a new item
// otherwise.
func (r *Record) say(kind string, fields map[string]json.RawMessage) (Delta, error) {
	var said Delta
	if piece, found := fields["text"]; found {
		if err := json.Unmarshal(piece, &said.Text); err != nil {
			return Delta{}, err
		}
	}
	if block, found := fields["content"]; found && string(block) != "null" {
		said.Text, said.Block = "", block
	}
	if said.Text == "" && said.Block == nil {
		return Delta{}, nil
	}
	messageID := fields["message_id"]
	if len(messageID) > 0 && messageID[0] != '"' && string(messageID) != "null" {
		return Delta{}, errors.New("invalid message ID")
	}
	var last *item
	if len(r.items) > 0 {
		last = r.items[len(r.items)-1]
	}
	if last == nil || last.kind != kind || !sameValue(last.messageID, messageID) || (last.blocks != nil) != (said.Block != nil) {
		last = r.begin(kind)
		last.messageID = messageID
		said.Begins = true
	}
	if said.Block != nil {
		last.blocks = append(last.blocks, said.Block)
	} else {
		last.text.WriteString(said.Text)
	}
	r.edited(last)
	said.Thought = kind == itemThought
	return said, nil
}

func (r *Record) begin(kind string) *item {
	began := &item{seq: len(r.items) + 1, kind: kind}
	r.items = append(r.items, began)
	return began
}

func itemID(fields map[string]json.RawMessage) (string, error) {
	id, err := jsontext.AppendUnquote(nil, fields["id"])
	if err != nil || len(id) == 0 {
		return "", errors.New("missing or invalid item ID")
	}
	return string(id), nil
}

// Storage can change whitespace, key order and string escapes. Compare the
// JSON without converting numbers to floating point.
func sameValue(a, b json.RawMessage) bool {
	if bytes.Equal(a, b) {
		return true
	}
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	if a[0] == '"' && !bytes.ContainsRune(a, '\\') && !bytes.ContainsRune(b, '\\') {
		return false
	}
	left, err := jsontext.AppendFormat(nil, a, jsontext.ReorderRawObjects(true))
	if err != nil {
		return false
	}
	right, err := jsontext.AppendFormat(nil, b, jsontext.ReorderRawObjects(true))
	return err == nil && bytes.Equal(left, right)
}

func (r *Record) merge(it *item, fields map[string]json.RawMessage) {
	if r.changed(it) {
		maps.Copy(it.fields, fields)
		return
	}
	for name, value := range fields {
		if !sameValue(it.fields[name], value) {
			it.fields[name] = value
			r.edited(it)
		}
	}
}

func (r *Record) changed(it *item) bool {
	return it.seq > r.saved || r.edits[it.seq]
}

func (r *Record) edited(it *item) {
	if it.seq <= r.saved {
		r.edits[it.seq] = true
	}
}

// ChangedItems returns the latest value of each item added or edited since
// MarkSaved, in the order the items began. Reading them does not clear them.
func (r *Record) ChangedItems() ([]Item, error) {
	changes := make([]Item, 0, len(r.edits)+len(r.items)-r.saved)
	for _, seq := range slices.Sorted(maps.Keys(r.edits)) {
		changes = append(changes, Item{Seq: seq})
	}
	for _, it := range r.items[r.saved:] {
		changes = append(changes, Item{Seq: it.seq})
	}
	for i, change := range changes {
		it := r.items[change.Seq-1]
		encoded, err := it.encode()
		if err != nil {
			return nil, err
		}
		changes[i].Item = encoded
		changes[i].MessageID = string(it.messageID)
	}
	return changes, nil
}

// MarkSaved acknowledges the current items after their transaction commits,
// before adding the next event.
func (r *Record) MarkSaved() {
	r.saved = len(r.items)
	if r.edits == nil {
		r.edits = make(map[int]bool)
	} else {
		clear(r.edits)
	}
}

// ReleaseSavedText drops committed message and thought bodies that can no
// longer be extended. The writer can still read ChangedItems and Requests,
// but full history and replay checks require a fresh snapshot.
func (r *Record) ReleaseSavedText() {
	for r.released < r.saved-1 {
		i := r.released
		switch r.items[i].kind {
		case itemMessage, itemThought:
			r.items[i] = nil
		}
		r.released++
	}
}

// Items returns the items of the events so far.
func (r *Record) Items() ([]json.RawMessage, error) {
	encoded := make([]json.RawMessage, len(r.items))
	for i, item := range r.items {
		if item == nil {
			return nil, errors.New("turn text already released")
		}
		var err error
		if encoded[i], err = item.encode(); err != nil {
			return nil, err
		}
	}
	return encoded, nil
}

func (i *item) encode() (json.RawMessage, error) {
	if i.kind == itemMessage || i.kind == itemThought {
		if i.blocks != nil {
			return json.Marshal(struct {
				Type    string            `json:"type"`
				Content []json.RawMessage `json:"content"`
			}{i.kind, i.blocks})
		}
		return json.Marshal(struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}{i.kind, i.text.String()})
	}
	fields := map[string]json.RawMessage{}
	maps.Copy(fields, i.fields)
	fields["type"] = json.RawMessage(`"` + i.kind + `"`)
	if i.kind == itemSurface {
		messages, err := json.Marshal(i.messages)
		if err != nil {
			return nil, err
		}
		fields["messages"] = messages
		if i.asked {
			fields["asked"] = json.RawMessage("true")
		}
	}
	return json.Marshal(fields)
}
