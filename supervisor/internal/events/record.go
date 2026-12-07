package events

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"strings"

	"github.com/google/uuid"

	"aviary/supervisor/internal/preview"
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
)

// ApprovalRequested reports that the turn's harness asks a person, and waits
// for the answer. ApprovalResolved reports that the request no longer waits:
// the harness has its answer, or the request was cancelled.
const (
	ApprovalRequested = approvalRequested
	ApprovalResolved  = approvalResolved
)

// outputDelta is the field of a tool.update event with the next piece of the
// call's output.
const outputDelta = "output_delta"

// Item types.
const (
	itemMessage        = "message"
	itemThought        = "thought"
	itemToolCall       = "tool_call"
	itemPlan           = "plan"
	itemMcpUnsupported = "mcp_unsupported"
	itemApproval       = "approval"
)

// Record returns the record of the turn's events so far, and the position of
// the last of them, after which Read returns the events that follow.
func (s *Streams) Record(ctx context.Context, turnID uuid.UUID) (*Record, string, error) {
	all, err := s.All(ctx, turnID)
	if err != nil {
		return nil, "", err
	}
	after := Start
	if len(all) > 0 {
		after = all[len(all)-1].ID
	}
	return RecordOf(ctx, turnID, all), after, nil
}

// All returns the turn's events that the log holds, oldest first.
func (s *Streams) All(ctx context.Context, turnID uuid.UUID) ([]Event, error) {
	var all []Event
	after := Start
	for {
		batch, err := s.log.Read(ctx, turnID, after, 0)
		if err != nil {
			return nil, err
		}
		if len(batch) == 0 {
			return all, nil
		}
		all = append(all, batch...)
		after = batch[len(batch)-1].ID
	}
}

// RecordOf returns the record that the turn's events amount to. The events
// after the last TurnRewound make it.
func RecordOf(ctx context.Context, turnID uuid.UUID, all []Event) *Record {
	turn := NewRecord()
	for _, event := range all {
		if event.Type == TurnRewound {
			turn = NewRecord()
		}
		// Skip events that cannot be decoded, so that the rest of the turn
		// can still be read.
		if _, err := turn.Add(event.Type, event.Data); err != nil {
			slog.WarnContext(ctx, "skip invalid turn event", "turn", turnID, "event", event.ID, "error", err)
		}
	}
	return turn
}

// Record is what the events of a turn amount to: the turn's items in the
// order in which each item began, and the approval requests of its harness.
// An item is a JSON object with a type:
//
//   - message and thought hold the text of consecutive deltas.
//   - tool_call holds the fields of the tool.call event, as updated by
//     tool.update events. Unless the harness gives the call an output, its
//     output is the output_delta pieces of its updates, joined.
//   - plan holds the entries of the last plan.update.
//   - mcp_unsupported holds the fields of an mcp.unsupported event.
//   - approval holds the fields of approval.requested, the message of the
//     answer that stands as answer, who sent it as answered_by, and, once
//     the harness has the answer, the fields of approval.resolved.
type Record struct {
	items []*item
	// tools and approvals index their items by ID.
	tools     map[string]*item
	approvals map[string]*item
	asked     []*Asked
	plan      *item
}

func NewRecord() *Record {
	return &Record{tools: map[string]*item{}, approvals: map[string]*item{}}
}

type item struct {
	kind string
	// messageID and text are set for messages and thoughts.
	messageID string
	text      strings.Builder
	// fields is set for all other kinds.
	fields map[string]json.RawMessage
	// pieces is the output of a tool call that its updates tell in pieces.
	pieces preview.Joined
}

// Asked is an approval request of a turn's harness.
type Asked struct {
	// ID is the ID that the runner gave the request within its turn.
	ID string
	// Request is the request as the runner reported it: the tool call that
	// the harness asks about and the options that it accepts.
	Request json.RawMessage
	// Answer is the ID of the option that a person chose, or empty if no
	// one has answered.
	Answer string
	// Resolved reports whether the request no longer waits: the harness has
	// its answer, or the request was cancelled.
	Resolved bool
}

// answered is the data of an ApprovalAnswered event: the option, the message
// that chose it, as its sender sent it, and who sent it, if callers sign in.
type answered struct {
	ID       string          `json:"id"`
	OptionID string          `json:"option_id"`
	Message  json.RawMessage `json:"message,omitempty"`
	By       *Person         `json:"by,omitempty"`
}

// Delta is the text that an event adds to what the agent says or thinks in
// a turn.
type Delta struct {
	Text string
	// Begins reports whether the text begins an item. Otherwise it continues
	// the turn's last item.
	Begins bool
	// Thought reports whether the agent thinks the text, rather than says it.
	Thought bool
}

// Asked returns the approval requests of the turn's harness, oldest first.
func (r *Record) Asked() []Asked {
	asked := make([]Asked, len(r.asked))
	for i, each := range r.asked {
		asked[i] = *each
	}
	return asked
}

// request returns the approval request with the ID, or nil if the events
// told none.
func (r *Record) request(id string) *Asked {
	for _, each := range r.asked {
		if each.ID == id {
			return each
		}
	}
	return nil
}

// Add adds the next event of the turn, and returns the text that it adds to
// what the agent says or thinks, if any. Events that tell neither an item
// nor an approval request are ignored.
func (r *Record) Add(eventType, data string) (Delta, error) {
	var kind string
	switch eventType {
	case ApprovalAnswered:
		var answer answered
		if err := json.Unmarshal([]byte(data), &answer); err != nil {
			return Delta{}, err
		}
		// The first answer stands, and its message and sender go with the
		// request.
		if asked := r.request(answer.ID); asked != nil && asked.Answer == "" {
			asked.Answer = answer.OptionID
			key, _ := json.Marshal(answer.ID)
			if shown := r.approvals[string(key)]; shown != nil {
				if answer.Message != nil {
					shown.fields["answer"] = answer.Message
				}
				if answer.By != nil {
					// The person is made of plain values.
					shown.fields["answered_by"], _ = json.Marshal(answer.By)
				}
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
	default:
		return Delta{}, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(data), &fields); err != nil {
		return Delta{}, err
	}
	switch kind {
	case itemToolCall:
		// An update holds only the fields that changed, and the next piece
		// of the call's output, if the harness tells it in pieces.
		id := string(fields["id"])
		call, found := r.tools[id]
		if !found {
			call = &item{kind: itemToolCall, fields: map[string]json.RawMessage{}}
		}
		if piece, told := fields[outputDelta]; told {
			if err := call.pieces.Add(piece); err != nil {
				return Delta{}, err
			}
			delete(fields, outputDelta)
		}
		if !found {
			r.items = append(r.items, call)
			r.tools[id] = call
		}
		maps.Copy(call.fields, fields)
	case itemPlan:
		if r.plan == nil {
			r.plan = r.begin(itemPlan)
		}
		r.plan.fields = fields
	case itemMcpUnsupported:
		r.begin(itemMcpUnsupported).fields = fields
	case itemApproval:
		return Delta{}, r.ask(eventType, data, fields)
	default:
		return r.say(kind, fields)
	}
	return Delta{}, nil
}

// ask adds an event of an approval request: the request, or its resolution,
// which is merged into the request's item.
func (r *Record) ask(eventType, data string, fields map[string]json.RawMessage) error {
	var id string
	if err := json.Unmarshal(fields["id"], &id); err != nil {
		return err
	}
	key := string(fields["id"])
	shown, found := r.approvals[key]
	if !found {
		shown = r.begin(itemApproval)
		shown.fields = map[string]json.RawMessage{}
		r.approvals[key] = shown
	}
	maps.Copy(shown.fields, fields)
	asked := r.request(id)
	if asked == nil {
		asked = &Asked{ID: id}
		r.asked = append(r.asked, asked)
	}
	if eventType == approvalRequested {
		asked.Request = json.RawMessage(data)
	} else {
		asked.Resolved = true
	}
	return nil
}

// say adds a message or thought delta, and returns the text that it adds.
// It extends the last item if that is the same message or thought, and
// starts a new item otherwise.
func (r *Record) say(kind string, fields map[string]json.RawMessage) (Delta, error) {
	var said Delta
	if piece, found := fields["text"]; found {
		if err := json.Unmarshal(piece, &said.Text); err != nil {
			return Delta{}, err
		}
	}
	if said.Text == "" {
		return Delta{}, nil
	}
	messageID := string(fields["message_id"])
	var last *item
	if len(r.items) > 0 {
		last = r.items[len(r.items)-1]
	}
	if last == nil || last.kind != kind || last.messageID != messageID {
		last = r.begin(kind)
		last.messageID = messageID
		said.Begins = true
	}
	last.text.WriteString(said.Text)
	said.Thought = kind == itemThought
	return said, nil
}

func (r *Record) begin(kind string) *item {
	began := &item{kind: kind}
	r.items = append(r.items, began)
	return began
}

// Items returns the items of the events so far.
func (r *Record) Items() ([]json.RawMessage, error) {
	encoded := make([]json.RawMessage, len(r.items))
	for i, item := range r.items {
		var object any
		switch item.kind {
		case itemMessage, itemThought:
			object = struct {
				Type string `json:"type"`
				Text string `json:"text"`
			}{item.kind, item.text.String()}
		default:
			fields := map[string]json.RawMessage{}
			maps.Copy(fields, item.fields)
			// An output that the harness gives stands in place of the
			// pieces.
			if _, given := fields["output"]; !given {
				if output := item.pieces.Value(); output != nil {
					fields["output"] = output
				}
			}
			fields["type"] = json.RawMessage(`"` + item.kind + `"`)
			object = fields
		}
		var err error
		if encoded[i], err = json.Marshal(object); err != nil {
			return nil, err
		}
	}
	return encoded, nil
}
