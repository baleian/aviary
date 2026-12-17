package events

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
)

// Runner events that make up the items of a turn.
const (
	messageDelta      = "message.delta"
	thoughtDelta      = "thought.delta"
	toolCall          = "tool.call"
	toolUpdate        = "tool.update"
	planUpdate        = "plan.update"
	mcpUnsupported    = "mcp.unsupported"
	approvalRequested = "approval.requested"
	approvalResolved  = "approval.resolved"
	surfaceUpdate     = "surface.update"
	surfaceWaiting    = "surface.waiting"
	surfaceAnswered   = "surface.answered"
	surfaceCancelled  = "surface.cancelled"
)

// SurfaceUpdate tells an A2UI message that the agent drew on a surface.
// SurfaceWaiting reports that a call of the turn's harness waits on a
// surface for a person's answer. SurfaceAnswered and SurfaceCancelled report
// that it no longer waits: the harness has the answer, or the call ended
// without one.
const (
	SurfaceUpdate    = surfaceUpdate
	SurfaceWaiting   = surfaceWaiting
	SurfaceAnswered  = surfaceAnswered
	SurfaceCancelled = surfaceCancelled
)

// ApprovalRequested reports that the turn's harness asks a person, and waits
// for the answer. ApprovalResolved reports that the request no longer waits:
// the harness has its answer, or the request was cancelled.
const (
	ApprovalRequested = approvalRequested
	ApprovalResolved  = approvalResolved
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

// Record returns the record of the turn's events so far, and the position of
// the last of them, after which Read returns the events that follow.
func (s *Streams) Record(ctx context.Context, turnID uuid.UUID) (*Record, string, error) {
	turn := NewRecord()
	after := Start
	for {
		batch, err := s.log.Read(ctx, turnID, after, 0)
		if err != nil {
			return nil, "", err
		}
		if len(batch) == 0 {
			return turn, after, nil
		}
		for _, event := range batch {
			if event.Type == TurnRewound {
				turn = NewRecord()
			}
			// Skip events that cannot be decoded, so that the rest of the
			// turn can still be read.
			if _, err := turn.Add(event.Type, event.Data); err != nil {
				slog.WarnContext(ctx, "skip invalid turn event", "turn", turnID, "event", event.ID, "error", err)
			}
		}
		after = batch[len(batch)-1].ID
	}
}

// Record is what the events of a turn amount to: the turn's items in the
// order in which each item began, and the requests of its harness for a
// person: its approval requests and the calls that wait on a surface.
// An item is a JSON object with a type:
//
//   - message and thought hold the text of consecutive deltas, or the
//     content blocks of consecutive deltas that are not text, in content.
//   - tool_call holds the fields of the tool.call event, as updated by
//     tool.update events.
//   - plan holds the entries of the last plan.update.
//   - mcp_unsupported holds the fields of an mcp.unsupported event.
//   - approval holds the fields of approval.requested, the message of the
//     answer that stands as answer, who sent it as answered_by, and, once
//     the harness has the answer, the fields of approval.resolved.
//   - surface holds the id of a surface that the agent drew, its A2UI
//     messages in order as messages, and asked if a call waited on it. The
//     data that a person leaves on the surface with an answer follows its
//     messages as an updateDataModel message.
//   - answer holds a person's answer on a surface, once the harness has it:
//     the surface, the request, the text and the action of
//     surface.answered, the message of the answer as answer, and who sent it
//     as answered_by.
type Record struct {
	items []*item
	// New items are the suffix after saved. Only edits to older items
	// need tracking, so readers never have to build this index.
	saved int
	edits map[int]bool
	// tools, approvals and surfaces index their items by ID.
	tools     map[string]*item
	approvals map[string]*item
	surfaces  map[string]*item
	plan      *item
	asked     []*Asked
	requests  map[string]*Asked
}

func NewRecord() *Record {
	return &Record{
		tools: map[string]*item{}, approvals: map[string]*item{}, surfaces: map[string]*item{},
		requests: map[string]*Asked{},
	}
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

// Asked is a request of a turn's harness for a person: an approval request,
// or a call that waits on a surface.
type Asked struct {
	// ID is the ID that the runner gave the request within its turn.
	ID string
	// Request is the request as the runner reported it: for an approval
	// request, the tool call that the harness asks about and the options that
	// it accepts.
	Request json.RawMessage
	// Surface is the surface on which a call waits, or empty for an approval
	// request.
	Surface string
	// Answer is the ID of the option that a person chose, or empty if no
	// one has answered.
	Answer string
	// Reply is a person's answer on the surface, as the call returns it, or
	// nil if no one has answered.
	Reply json.RawMessage
	// Message and By keep the answer and its sender until the harness
	// confirms it. A surface has no answer item until then.
	Message json.RawMessage
	By      *Person
	// Resolved reports whether the request no longer waits: the harness has
	// its answer, or the request was cancelled.
	Resolved bool
}

// Answered reports whether a person has answered the request.
func (a Asked) Answered() bool {
	return a.Answer != "" || a.Reply != nil
}

// replied is the data of a SurfaceReplied event: the request, the reply that
// the call returns, the message that answered, as its sender sent it, and who
// sent it, if callers sign in.
type replied struct {
	Request string          `json:"request"`
	Reply   json.RawMessage `json:"reply"`
	Message json.RawMessage `json:"message,omitempty"`
	By      *Person         `json:"by,omitempty"`
}

// answered is the data of an ApprovalAnswered event: the option, the message
// that chose it, as its sender sent it, and who sent it, if callers sign in.
type answered struct {
	ID       string          `json:"id"`
	OptionID string          `json:"option_id"`
	Message  json.RawMessage `json:"message,omitempty"`
	By       *Person         `json:"by,omitempty"`
}

// Delta is the text, or the content block that is not text, that an event
// adds to what the agent says or thinks in a turn.
type Delta struct {
	Text  string
	Block json.RawMessage
	// Begins reports whether the text begins an item. Otherwise it continues
	// the turn's last item.
	Begins bool
	// Thought reports whether the agent thinks the text, rather than says it.
	Thought bool
}

// Asked returns the turn's requests for a person, oldest first.
func (r *Record) Asked() []Asked {
	asked := make([]Asked, len(r.asked))
	for i, each := range r.asked {
		asked[i] = *each
	}
	return asked
}

func (r *Record) addRequest(a Asked) *Asked {
	r.asked = append(r.asked, &a)
	r.requests[a.ID] = &a
	return &a
}

func (a *Asked) resolve() {
	a.Resolved = true
	a.Message, a.By = nil, nil
}

func (a *Asked) showAnswer(it *item) {
	if a.Message != nil {
		it.fields["answer"] = a.Message
	}
	if a.By != nil {
		// The person is made of plain values.
		it.fields["answered_by"], _ = json.Marshal(a.By)
	}
}

// Add adds the next event of the turn, and returns the text that it adds to
// what the agent says or thinks, if any. Events that tell neither an item
// nor a request for a person are ignored.
func (r *Record) Add(eventType, data string) (Delta, error) {
	var kind string
	switch eventType {
	case SurfaceReplied:
		var reply replied
		if err := json.Unmarshal([]byte(data), &reply); err != nil {
			return Delta{}, err
		}
		if reply.Reply == nil {
			return Delta{}, errors.New("a surface.replied event without a reply")
		}
		// The first answer stands.
		if asked := r.requests[reply.Request]; asked != nil && asked.Surface != "" && !asked.Answered() && !asked.Resolved {
			asked.Reply, asked.Message, asked.By = reply.Reply, reply.Message, reply.By
		}
		return Delta{}, nil
	case ApprovalAnswered:
		var answer answered
		if err := json.Unmarshal([]byte(data), &answer); err != nil {
			return Delta{}, err
		}
		// The first answer stands, and its message and sender go with the
		// request.
		if asked := r.requests[answer.ID]; asked != nil && asked.Surface == "" && !asked.Answered() && !asked.Resolved {
			asked.Answer, asked.Message, asked.By = answer.OptionID, answer.Message, answer.By
			if shown := r.approvals[answer.ID]; shown != nil && (asked.Message != nil || asked.By != nil) {
				asked.showAnswer(shown)
				r.edited(shown)
			}
		}
		return Delta{}, nil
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
	case approvalRequested, approvalResolved:
		kind = itemApproval
	case surfaceUpdate, surfaceWaiting, surfaceAnswered, surfaceCancelled:
		kind = itemSurface
	default:
		return Delta{}, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(data), &fields); err != nil {
		return Delta{}, err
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
		return Delta{}, r.ask(eventType, data, fields)
	case itemSurface:
		return Delta{}, r.draw(eventType, data, fields)
	default:
		return r.say(kind, fields)
	}
	return Delta{}, nil
}

// draw adds an event of a surface: a message that the agent drew on it, to
// the surface's item, which begins with the first; a call that waits on it,
// as a request; or the end of the wait, with or without a person's answer.
func (r *Record) draw(eventType, data string, fields map[string]json.RawMessage) error {
	id, err := itemID(fields)
	if err != nil {
		return err
	}
	var request string
	if eventType != surfaceUpdate {
		if err := json.Unmarshal(fields["request"], &request); err != nil || request == "" {
			return fmt.Errorf("a %s event without a request", eventType)
		}
	}
	surface := r.surfaces[id]
	switch eventType {
	case surfaceUpdate:
		message, given := fields["message"]
		if !given {
			return errors.New("a surface.update event without a message")
		}
		if surface == nil {
			surface = r.begin(itemSurface)
			surface.fields = map[string]json.RawMessage{"id": fields["id"]}
			r.surfaces[id] = surface
		}
		surface.messages = append(surface.messages, message)
		r.edited(surface)
	case surfaceWaiting:
		if surface == nil {
			return fmt.Errorf("a call waits on surface %q, which the turn did not draw", id)
		}
		if asked := r.requests[request]; asked != nil && asked.Surface != id {
			return fmt.Errorf("request %q already belongs to another call", request)
		}
		if !surface.asked {
			surface.asked = true
			r.edited(surface)
		}
		if r.requests[request] == nil {
			r.addRequest(Asked{ID: request, Request: json.RawMessage(data), Surface: id})
		}
	case surfaceAnswered, surfaceCancelled:
		asked := r.requests[request]
		if asked == nil || asked.Surface != id {
			return fmt.Errorf("a %s event of request %q, on which no call waited", eventType, request)
		}
		if asked.Resolved {
			return nil
		}
		if eventType == surfaceCancelled {
			asked.resolve()
			return nil
		}
		// The surface keeps the data that the person left on it.
		if left, given := fields["data"]; given && surface != nil {
			set, err := json.Marshal(map[string]any{
				"version":         "1.0",
				"updateDataModel": map[string]any{"surfaceId": id, "path": "/", "value": left},
			})
			if err != nil {
				return err
			}
			surface.messages = append(surface.messages, set)
			r.edited(surface)
		}
		answer := r.begin(itemAnswer)
		answer.fields = map[string]json.RawMessage{"surface": fields["id"], "request": fields["request"]}
		for _, name := range []string{"text", "action"} {
			if value, given := fields[name]; given {
				answer.fields[name] = value
			}
		}
		asked.showAnswer(answer)
		asked.resolve()
	}
	return nil
}

// ask adds an event of an approval request: the request, or its resolution,
// which is merged into the request's item.
func (r *Record) ask(eventType, data string, fields map[string]json.RawMessage) error {
	id, err := itemID(fields)
	if err != nil {
		return err
	}
	asked := r.requests[id]
	if asked != nil && asked.Surface != "" {
		return fmt.Errorf("request %q already belongs to a surface", id)
	}
	shown, found := r.approvals[id]
	if !found {
		shown = r.begin(itemApproval)
		shown.fields = map[string]json.RawMessage{}
		r.approvals[id] = shown
	}
	r.merge(shown, fields)
	if asked == nil {
		asked = r.addRequest(Asked{ID: id})
	}
	if eventType == approvalRequested {
		asked.Request = json.RawMessage(data)
	} else {
		asked.resolve()
	}
	return nil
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
	return string(id), err
}

// Storage can change whitespace, key order and string escapes. Compare the
// JSON without converting numbers to floating point.
func sameValue(a, b json.RawMessage) bool {
	if bytes.Equal(a, b) {
		return true
	}
	if len(a) == 0 || len(b) == 0 || a[0] != b[0] {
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

// ItemChange replaces the item at Seq, its one-based position in the record.
type ItemChange struct {
	Seq  int
	Item json.RawMessage
	// MessageID is the runner's JSON message_id, empty when omitted.
	// It determines whether a later delta continues this item.
	MessageID string
}

// ChangedItems returns the latest value of each item added or edited since
// MarkSaved, in the order the items began. Reading them does not clear them.
func (r *Record) ChangedItems() ([]ItemChange, error) {
	changes := make([]ItemChange, 0, len(r.edits)+len(r.items)-r.saved)
	for _, seq := range slices.Sorted(maps.Keys(r.edits)) {
		changes = append(changes, ItemChange{Seq: seq})
	}
	for _, it := range r.items[r.saved:] {
		changes = append(changes, ItemChange{Seq: it.seq})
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

// Items returns the items of the events so far.
func (r *Record) Items() ([]json.RawMessage, error) {
	encoded := make([]json.RawMessage, len(r.items))
	for i, item := range r.items {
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
