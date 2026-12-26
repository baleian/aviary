// Package turnrecord assembles a turn from runner events and accepted answers.
package turnrecord

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"

	v1 "aviary/api/v1"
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

// BodyPiece is the runner event that has a part of a body. It comes before the
// event that names the body, and no client sees it.
const BodyPiece = "body"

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
		edits: map[int]bool{}, tools: map[string]*item{}, surfaces: map[string]*item{},
		requests: map[string]*Request{},
	}
}

type item struct {
	seq  int
	kind string
	// messageID is set for messages and thoughts, and either said or content,
	// the blocks that are not text.
	messageID json.RawMessage
	said      *speech
	content   *Value
	// fields is set for all other kinds. stored tells the values that only
	// the database still has from others.
	fields  map[string]Value
	stored  map[string][sha256.Size]byte
	changed map[string]bool
	// bodies are what the values name that the next save has to write.
	bodies []Body
	// messages and asked are set for surfaces.
	messages []json.RawMessage
	asked    bool
}

// speech is the text of a message or a thought. It only grows. A writer lets
// go of what is saved, but for the beginning.
type speech struct {
	body string
	head []byte
	// text is what follows the first gone bytes. The first saved bytes are
	// stored.
	text        []byte
	gone, saved int64
}

func (s *speech) end() int64 { return s.gone + int64(len(s.text)) }

func (s *speech) add(text string) {
	if s.end() == int64(len(s.head)) {
		s.head = append(s.head, text[:min(len(text), Inline+1-len(s.head))]...)
		if len(s.head) > Inline {
			s.head = bytes.Clone(headOf(s.head))
		}
	}
	s.text = append(s.text, text...)
}

// value returns what an item has of the text, and where the bytes before end
// are.
func (s *speech) value(shown []byte, end int64) Value {
	v := Value{JSON: quoted(shown)}
	if end > 0 {
		v.Bodies = []v1.Body{{At: "/text", ID: s.body, End: end}}
	}
	return v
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
	// Names reports whether the event names bodies, which a client can read
	// once they are saved.
	Names bool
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

// Add applies the runner event with the sequence number and returns any new
// content or request transition. Events unrelated to the record have no effect.
func (r *Record) Add(seq uint64, eventType, data string) (Delta, error) {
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
	event, bodies, err := EventBodies([]byte(data))
	if err != nil {
		return Delta{}, err
	}
	fields, err := valuesOf(event, bodies)
	if err != nil {
		return Delta{}, err
	}
	for name, value := range fields {
		if len(value.JSON) > maxValue && !cuts(kind, name) {
			return Delta{}, fmt.Errorf("%w: %s has %d bytes", ErrConflict, name, len(value.JSON))
		}
	}
	var delta Delta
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
			call.fields = map[string]Value{}
			r.tools[id] = call
		}
		r.merge(call, fields)
		delta.ToolBoundary = eventType == toolCall || final(fields["status"])
	case itemPlan:
		if r.plan == nil {
			r.plan = r.begin(itemPlan)
		}
		if !r.plan.holds(fields) {
			r.plan.fields, r.plan.stored = fields, nil
			r.edited(r.plan)
		}
	case itemMcpUnsupported, itemSubagent:
		r.begin(kind).fields = fields
	case itemApproval:
		delta, err = r.ask(seq, eventType, data, fields)
	case itemSurface:
		delta, err = r.draw(seq, eventType, fields)
	default:
		delta, err = r.say(seq, kind, fields)
	}
	delta.Names = len(bodies) > 0
	return delta, err
}

// say adds a message or thought delta, and returns the text or the block
// that it adds. It extends the last item if that is the same message or
// thought, of text or of blocks as the delta is, and starts a new item
// otherwise.
func (r *Record) say(seq uint64, kind string, fields map[string]Value) (Delta, error) {
	var said Delta
	if piece, found := fields["text"]; found {
		if err := json.Unmarshal(piece.JSON, &said.Text); err != nil {
			return Delta{}, err
		}
	}
	block, found := fields["content"]
	if found && string(block.JSON) != "null" {
		said.Text, said.Block = "", block.JSON
	}
	if said.Text == "" && said.Block == nil {
		return Delta{}, nil
	}
	messageID := json.RawMessage(fields["message_id"].JSON)
	if len(messageID) > 0 && messageID[0] != '"' && string(messageID) != "null" {
		return Delta{}, errors.New("invalid message ID")
	}
	var last *item
	if len(r.items) > 0 {
		last = r.items[len(r.items)-1]
	}
	if last == nil || last.kind != kind || !bytes.Equal(last.messageID, messageID) || !last.takes(said.Block != nil) {
		last = r.begin(kind)
		last.messageID = messageID
		said.Begins = true
	}
	if said.Block != nil {
		last.append(block)
	} else {
		if last.said == nil {
			last.said = &speech{body: strconv.FormatUint(seq, 10) + saidSuffix}
		}
		last.said.add(said.Text)
	}
	r.edited(last)
	said.Thought = kind == itemThought
	return said, nil
}

// takes reports whether the message goes on with a block, or else with text.
// So that no item grows without end, one has only so many blocks.
func (it *item) takes(block bool) bool {
	if block {
		return it.content != nil && len(it.content.JSON) < Inline
	}
	return it.said != nil
}

// append adds a block to the content, where its bodies get another place.
func (it *item) append(block Value) {
	var blocks []json.RawMessage
	if it.content == nil {
		it.content = &Value{}
	} else {
		_ = json.Unmarshal(it.content.JSON, &blocks)
	}
	n := len(blocks)
	it.content.JSON, _ = json.Marshal(append(blocks, block.JSON))
	for _, b := range block.Bodies {
		b.At = "/content/" + strconv.Itoa(n) + b.At[len("/content"):]
		it.content.Bodies = append(it.content.Bodies, b)
	}
}

func (r *Record) begin(kind string) *item {
	began := &item{seq: len(r.items) + 1, kind: kind}
	r.items = append(r.items, began)
	return began
}

// final reports whether the status is that of a tool call that has ended.
func final(status Value) bool {
	return string(status.JSON) == `"completed"` || string(status.JSON) == `"failed"`
}

func itemID(fields map[string]Value) (string, error) {
	id, err := jsontext.AppendUnquote(nil, fields["id"].JSON)
	if err != nil || len(id) == 0 || fields["id"].Bodies != nil {
		return "", errors.New("missing or invalid item ID")
	}
	return string(id), nil
}

// merge gives the item the values that it does not have. The runner writes
// the same value in the same way each time.
func (r *Record) merge(it *item, fields map[string]Value) {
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
func (it *item) has(name string, value Value) bool {
	if held, ok := it.fields[name]; ok {
		return held.is(value)
	}
	stored, ok := it.stored[name]
	return ok && stored == value.digest()
}

// holds reports whether the item has these fields and no others.
func (it *item) holds(fields map[string]Value) bool {
	if len(it.fields)+len(it.stored) != len(fields) {
		return false
	}
	for name, value := range fields {
		if !it.has(name, value) {
			return false
		}
	}
	return true
}

func (r *Record) edited(it *item, fields ...string) {
	if it.seq > r.saved {
		return
	}
	r.edits[it.seq] = true
	for _, name := range fields {
		if it.changed == nil {
			it.changed = make(map[string]bool)
		}
		it.changed[name] = true
	}
}

// ChangedItems returns what the next save has to write of the items.
func (r *Record) ChangedItems() ([]Change, error) {
	changes := make([]Change, 0, len(r.edits)+len(r.items)-r.saved)
	for _, seq := range slices.Sorted(maps.Keys(r.edits)) {
		change, err := r.items[seq-1].change(true)
		if err != nil {
			return nil, err
		}
		changes = append(changes, change)
	}
	for _, it := range r.items[r.saved:] {
		change, err := it.change(false)
		if err != nil {
			return nil, err
		}
		changes = append(changes, change)
	}
	return changes, nil
}

func (it *item) change(edit bool) (Change, error) {
	c := Change{Seq: it.seq, MessageID: string(it.messageID), Fields: make(map[string]Value), Bodies: it.bodies}
	c.Partial = edit && (it.kind == itemToolCall || it.kind == itemApproval || it.kind == itemSurface)
	header := map[string]json.RawMessage{"type": json.RawMessage(`"` + it.kind + `"`)}
	switch {
	case it.said != nil:
		s := it.said
		c.Fields["text"] = s.value(s.head, s.end())
		if rest := s.text[s.saved-s.gone:]; len(rest) > 0 {
			c.Bodies = append(slices.Clip(c.Bodies), Body{ID: s.body, Start: s.saved, Data: rest})
		}
	case it.content != nil:
		c.Fields["content"] = *it.content
	}
	for name, value := range it.fields {
		switch {
		case name == "type":
		case inHeader(name):
			header[name] = value.JSON
		case !c.Partial || it.changed[name]:
			c.Fields[name] = value
		}
	}
	if it.asked {
		header["asked"] = json.RawMessage("true")
	}
	var err error
	c.Header, err = json.Marshal(header)
	return c, err
}

// MarkSaved acknowledges the current items after their transaction commits,
// before adding the next event.
func (r *Record) MarkSaved() {
	for seq := range r.edits {
		r.items[seq-1].marked()
	}
	for _, it := range r.items[r.saved:] {
		it.marked()
	}
	clear(r.edits)
	r.saved = len(r.items)
}

func (it *item) marked() {
	it.changed, it.bodies = nil, nil
	if it.said != nil {
		it.said.saved = it.said.end()
	}
}

// Release is MarkSaved for a writer. Of what the database has, it keeps only
// what a later change needs: the heads of the items, what tells a value that
// comes again, the messages of the surfaces, and the last message.
func (r *Record) Release() {
	for seq := range r.edits {
		r.items[seq-1].release()
	}
	for _, it := range r.items[r.saved:] {
		it.release()
	}
	r.MarkSaved()
	for ; r.released < r.saved-1; r.released++ {
		switch r.items[r.released].kind {
		case itemMessage, itemThought:
			r.items[r.released] = nil
		}
	}
}

func (it *item) release() {
	for name, value := range it.fields {
		if name == "type" || inHeader(name) {
			continue
		}
		if it.stored == nil {
			it.stored = make(map[string][sha256.Size]byte)
		}
		it.stored[name] = value.digest()
		delete(it.fields, name)
	}
	if s := it.said; s != nil {
		s.gone, s.text = s.end(), nil
	}
}

// Items returns the items of the events so far.
func (r *Record) Items() ([]Item, error) {
	items := make([]Item, len(r.items))
	for i, it := range r.items {
		if it == nil || len(it.stored) != 0 {
			return nil, errors.New("turn already released")
		}
		change, err := it.change(false)
		if err != nil {
			return nil, err
		}
		if s := it.said; s != nil && s.gone == 0 {
			change.Fields["text"] = s.value(s.text, s.saved)
		}
		if items[i], err = Assemble(it.seq, change.MessageID, change.Header, change.Fields); err != nil {
			return nil, err
		}
	}
	return items, nil
}
