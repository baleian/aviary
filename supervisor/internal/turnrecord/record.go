// Package turnrecord assembles a turn from runner events and accepted answers.
package turnrecord

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"maps"
)

// Runner events that make up the items of a turn.
const (
	messageDelta      = "message.delta"
	thoughtDelta      = "thought.delta"
	toolCall          = "tool.call"
	toolUpdate        = "tool.update"
	planUpdate        = "plan.update"
	mcpUnsupported    = "mcp.unsupported"
	subagentStarted   = "subagent.started"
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
	itemSubagent       = "subagent"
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
	saved     int
	savedBody int // Index in the retained buffer, never a storage offset.
	savedEnd  int64
	released  int
	edits     map[int]bool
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

// Item is a verified, complete item at its one-based position in the turn.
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
	messageID     json.RawMessage
	text          []byte
	blocks        []json.RawMessage
	blockEnd      int64
	discarded     int64
	changedFields map[string]bool
	// fields is set for all other kinds. stored tells of the values that only
	// the database still has, and writing of those that the last write had.
	fields  map[string]json.RawMessage
	stored  map[string]Stored
	writing map[string]Stored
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
	ToolItem     int
	ToolID       string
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
	case subagentStarted:
		kind = itemSubagent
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
		boundary := eventType == toolCall || final(fields["status"])
		return Delta{ToolItem: call.seq, ToolID: id, ToolBoundary: boundary}, nil
	case itemPlan:
		if r.plan == nil {
			r.plan = r.begin(itemPlan)
		}
		if r.changed(r.plan) || !r.plan.holds(fields) {
			r.plan.fields, r.plan.stored = fields, nil
			r.edited(r.plan)
		}
	case itemMcpUnsupported, itemSubagent:
		r.begin(kind).fields = fields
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
		last.blockEnd = 0
	} else {
		last.text = append(last.text, said.Text...)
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

// final reports whether the status is that of a tool call that has ended.
func final(status json.RawMessage) bool {
	return sameValue(status, json.RawMessage(`"completed"`)) || sameValue(status, json.RawMessage(`"failed"`))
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
	if it.seq > r.saved {
		maps.Copy(it.fields, fields)
		return
	}
	for name, value := range fields {
		if !it.has(name, value) {
			it.fields[name] = value
			delete(it.stored, name)
			r.edited(it, name)
		}
	}
}

// has reports whether the value is what the item has in the field, also if
// only the database still has it.
func (it *item) has(name string, value json.RawMessage) bool {
	if held, ok := it.fields[name]; ok {
		return sameValue(held, value)
	}
	if _, ok := it.stored[name]; !ok {
		return false
	}
	c := Change{Fields: make(map[string]Field)}
	if err := c.add(it.kind, name, value); err != nil {
		return false
	}
	if _, media := it.stored[blockData]; name == "content" && media != (c.Fields[blockData].Data != nil) {
		return false
	}
	for name, field := range c.Fields {
		if !it.stored[name].is(field) {
			return false
		}
	}
	return true
}

// holds reports whether the item has these fields and no others.
func (it *item) holds(fields map[string]json.RawMessage) bool {
	n := len(it.fields)
	for name := range it.stored {
		if name != blockData {
			n++
		}
	}
	if n != len(fields) {
		return false
	}
	for name, value := range fields {
		if !it.has(name, value) {
			return false
		}
	}
	return true
}

func (r *Record) changed(it *item) bool {
	return it.seq > r.saved || r.edits[it.seq]
}

func (r *Record) edited(it *item, fields ...string) {
	if it.seq > r.saved {
		return
	}
	r.edits[it.seq] = true
	for _, name := range fields {
		if it.changedFields == nil {
			it.changedFields = make(map[string]bool)
		}
		it.changedFields[name] = true
	}
}

func (it *item) bodyLen() int {
	if it.blocks != nil {
		return len(it.blocks)
	}
	return len(it.text)
}

// MarkSaved acknowledges the current items after their transaction commits,
// before adding the next event.
func (r *Record) MarkSaved() {
	for seq := range r.edits {
		r.items[seq-1].changedFields = nil
	}
	r.saved = len(r.items)
	if r.saved > 0 {
		last := r.items[r.saved-1]
		r.savedBody = last.bodyLen()
		r.savedEnd = last.discarded + int64(len(last.text))
		if last.blocks != nil {
			// Writers already counted the framed bytes in ChangedItems.
			// A reader can mark a prefix without preparing a write.
			if last.blockEnd == 0 {
				last.blockEnd = last.discarded
				for _, block := range last.blocks {
					line, _ := splitBlock(block)
					last.blockEnd += int64(len(line) + 1)
				}
			}
			r.savedEnd = last.blockEnd
		}
	}
	if r.edits == nil {
		r.edits = make(map[int]bool)
	} else {
		clear(r.edits)
	}
}

// Release is MarkSaved for a writer. Of what the database has, it keeps only
// what a later change needs: the heads of the items, what tells a value that
// comes again, the messages of the surfaces, and where the last text ends.
func (r *Record) Release() {
	for seq := range r.edits {
		r.items[seq-1].release()
	}
	for _, it := range r.items[r.saved:] {
		it.release()
	}
	r.MarkSaved()
	for r.released < r.saved-1 {
		i := r.released
		switch r.items[i].kind {
		case itemMessage, itemThought:
			r.items[i] = nil
		}
		r.released++
	}
	if r.savedBody > 0 {
		last := r.items[r.saved-1]
		last.discarded = r.savedEnd
		r.savedBody = 0
		last.text = nil
		if last.blocks != nil {
			last.blocks = []json.RawMessage{}
		}
	}
}

// release leaves the values of the last write to the database.
func (it *item) release() {
	if len(it.writing) != 0 && it.stored == nil {
		it.stored = make(map[string]Stored, len(it.writing))
	}
	if _, ok := it.writing["content"]; ok {
		delete(it.stored, blockData)
	}
	for name, stored := range it.writing {
		it.stored[name] = stored
		if !inHeader(name) {
			delete(it.fields, name)
		}
	}
	it.writing = nil
}

// Items returns the items of the events so far.
func (r *Record) Items() ([]json.RawMessage, error) {
	encoded := make([]json.RawMessage, len(r.items))
	for i, item := range r.items {
		if item == nil || item.discarded != 0 || len(item.stored) != 0 {
			return nil, errors.New("turn already released")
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
		return encodeText(i.kind, string(i.text))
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

func encodeText(kind, text string) (json.RawMessage, error) {
	return json.Marshal(struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}{kind, text})
}

// Snapshot includes the message identities needed to resume assembly.
func (r *Record) Snapshot() ([]Item, error) {
	bodies, err := r.Items()
	if err != nil {
		return nil, err
	}
	var items []Item
	for i, body := range bodies {
		items = append(items, Item{Seq: i + 1, Item: body, MessageID: string(r.items[i].messageID)})
	}
	return items, nil
}
