package events

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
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
)

// Runner events that a reader of a turn's events may tell apart.
const (
	// ApprovalRequested reports that the turn's harness asks a person, and
	// waits for the answer.
	ApprovalRequested = approvalRequested
	// SurfaceUpdate carries the next A2UI message of a surface that the
	// agent draws: the surface's id and the message.
	SurfaceUpdate = surfaceUpdate
	// SurfaceWaiting reports that a call of the agent waits until a person
	// answers on a surface.
	SurfaceWaiting = surfaceWaiting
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

// Items returns the turn's items, assembled from its events: see Record.
func (s *Streams) Items(ctx context.Context, turnID uuid.UUID) ([]json.RawMessage, error) {
	turn, _, err := s.Record(ctx, turnID)
	if err != nil {
		return nil, err
	}
	return turn.Items()
}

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
			// Skip events that cannot be decoded, so that the turn can still
			// end.
			if _, err := turn.Add(event.Type, event.Data); err != nil {
				slog.WarnContext(ctx, "skip invalid turn event", "turn", turnID, "event", event.ID, "error", err)
			}
		}
		after = batch[len(batch)-1].ID
	}
}

// Record is what the events of a turn amount to: the turn's place in the
// queue, and its items in the order in which each item began. An item is a
// JSON object with a type:
//
//   - message and thought hold the text of consecutive deltas.
//   - tool_call holds the fields of the tool.call event, as updated by
//     tool.update events.
//   - plan holds the entries of the last plan.update.
//   - mcp_unsupported holds the fields of an mcp.unsupported event.
//   - approval holds the fields of approval.requested and, once the harness
//     has the answer, those of approval.resolved.
//   - surface holds the id of a surface that the agent drew, its A2UI
//     messages in order, and asked if one of the agent's calls waited on
//     it. The data that a person leaves on the surface with an answer is
//     added to its messages as a data model update.
//   - answer holds a person's answer on a surface: surface, text, the
//     button's action if any, and by.
type Record struct {
	// position is the place in the queue that the turn's last TurnQueued
	// event told, or 0 if none told one.
	position int
	items    []*item
	// tools, approvals and surfaces index their items by ID.
	tools     map[string]*item
	approvals map[string]*item
	surfaces  map[string]*item
	plan      *item
}

func NewRecord() *Record {
	return &Record{tools: map[string]*item{}, approvals: map[string]*item{}, surfaces: map[string]*item{}}
}

type item struct {
	kind string
	// messageID and text are set for messages and thoughts.
	messageID string
	text      strings.Builder
	// fields is set for all other kinds.
	fields map[string]json.RawMessage
	// messages and asked are set for surfaces.
	messages []json.RawMessage
	asked    bool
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

// Position returns the place in the queue that the events told last, which
// is the turn's place while it waits there, or 0 if they told none.
func (r *Record) Position() int {
	return r.position
}

// Add adds the next event of the turn, and returns the text that it adds to
// what the agent says or thinks, if any. Events that tell neither the turn's
// place in the queue nor an item are ignored.
func (r *Record) Add(eventType, data string) (Delta, error) {
	var kind string
	switch eventType {
	case TurnQueued:
		var queued struct {
			Position int `json:"position"`
		}
		if err := json.Unmarshal([]byte(data), &queued); err != nil {
			return Delta{}, err
		}
		r.position = queued.Position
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
	case surfaceUpdate, surfaceWaiting, surfaceAnswered:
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
		id := string(fields["id"])
		call, found := r.tools[id]
		if !found {
			call = r.begin(itemToolCall)
			call.fields = map[string]json.RawMessage{}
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
		// The resolution is merged into the request's item.
		id := string(fields["id"])
		asked, found := r.approvals[id]
		if !found {
			asked = r.begin(itemApproval)
			asked.fields = map[string]json.RawMessage{}
			r.approvals[id] = asked
		}
		maps.Copy(asked.fields, fields)
	case itemSurface:
		return Delta{}, r.draw(eventType, fields)
	default:
		return r.say(kind, fields)
	}
	return Delta{}, nil
}

// draw adds an event of a surface: one of its messages, a call that waits on
// it, or a person's answer there.
func (r *Record) draw(eventType string, fields map[string]json.RawMessage) error {
	var id string
	if err := json.Unmarshal(fields["id"], &id); err != nil {
		return err
	}
	surface, found := r.surfaces[id]
	if !found {
		surface = r.begin(itemSurface)
		surface.fields = map[string]json.RawMessage{"id": fields["id"]}
		r.surfaces[id] = surface
	}
	switch eventType {
	case surfaceUpdate:
		surface.messages = append(surface.messages, fields["message"])
	case surfaceWaiting:
		surface.asked = true
	case surfaceAnswered:
		if data, given := fields["data"]; given {
			set, err := json.Marshal(map[string]any{
				"version":         "1.0",
				"updateDataModel": map[string]any{"surfaceId": id, "path": "/", "value": data},
			})
			if err != nil {
				return err
			}
			surface.messages = append(surface.messages, set)
		}
		answer := r.begin(itemAnswer)
		answer.fields = map[string]json.RawMessage{"surface": fields["id"]}
		for _, name := range []string{"text", "action", "by"} {
			if value, given := fields[name]; given {
				answer.fields[name] = value
			}
		}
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
			fields["type"] = json.RawMessage(`"` + item.kind + `"`)
			if item.kind == itemSurface {
				messages, err := json.Marshal(append([]json.RawMessage{}, item.messages...))
				if err != nil {
					return nil, err
				}
				fields["messages"] = messages
				if item.asked {
					fields["asked"] = json.RawMessage("true")
				}
			}
			object = fields
		}
		var err error
		if encoded[i], err = json.Marshal(object); err != nil {
			return nil, err
		}
	}
	return encoded, nil
}
