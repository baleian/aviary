package turnrecord

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"maps"
	"strconv"
)

// ErrConflict means two observations cannot belong to the same turn record.
var ErrConflict = errors.New("conflicting turn record")

func conflict(id string) error {
	return fmt.Errorf("%w: request %q", ErrConflict, id)
}

// Request identifies an approval or one wait on a surface. Multiple waits
// may share a surface item. Only open approvals need a separate question.
type Request struct {
	ID string
	// Seq is that of the runner event that opened it.
	Seq      uint64
	ItemSeq  int
	Surface  string
	Question json.RawMessage
	Answer
	AnswerMessageID string
	Resolved        bool
	Cancelled       bool
}

func (q Request) Answered() bool {
	return q.AnswerMessageID != "" || q.OptionID != "" || q.Reply != nil
}

// Waiting means the person still needs to answer.
func (q Request) Waiting() bool { return !q.Resolved && !q.Answered() }

// Pending means the answer was accepted but the runner has not confirmed it.
func (q Request) Pending() bool { return !q.Resolved && q.Answered() }

// tool returns the ID of the tool call that an open approval is about.
func (q Request) tool() string {
	var question struct {
		ToolCall struct{ ID string } `json:"tool_call"`
	}
	_ = json.Unmarshal(q.Question, &question)
	return question.ToolCall.ID
}

// OnlyWaits reports whether the turn does nothing but wait for a person: what
// it asks has no answer yet, and every tool call that it told of has ended,
// other than those that it asks about. Only a final status tells that a call
// does not run: pending is also what a harness means that tells none.
func (r *Record) OnlyWaits() bool {
	waits := false
	asked := make(map[string]bool)
	for _, q := range r.asked {
		if q.Pending() {
			return false
		}
		if q.Waiting() {
			waits = true
			asked[q.tool()] = true
		}
	}
	for id, call := range r.tools {
		if !asked[id] && !final(call.fields["status"]) {
			return false
		}
	}
	return waits
}

// AnswerKind is the metric label for the choice that ended a wait.
func (q Request) AnswerKind(choice string) string {
	if q.Surface != "" {
		return "answered"
	}
	var question struct{ Options []struct{ ID, Kind string } }
	_ = json.Unmarshal(q.Question, &question)
	for _, option := range question.Options {
		if option.ID == choice {
			return option.Kind
		}
	}
	return ""
}

func (q *Request) resolve(cancelled bool) Delta {
	q.Resolved, q.Cancelled = true, cancelled
	q.Question, q.OptionID, q.Reply = nil, "", nil
	// A cancelled surface has no public answer item. Keep the original
	// message and sender as evidence of acceptance.
	if !cancelled || q.Surface == "" {
		q.Message, q.By = nil, nil
	}
	return requestDelta(*q)
}

func (r *Record) ask(seq uint64, eventType, data string, fields map[string]Value) (Delta, error) {
	id, err := itemID(fields)
	if err != nil {
		return Delta{}, err
	}
	q := r.requests[id]
	if eventType == ApprovalRequested {
		if q != nil {
			if q.Surface == "" && sameJSON(q.Question, json.RawMessage(data)) {
				return Delta{}, nil
			}
			return Delta{}, conflict(id)
		}
		for _, key := range []string{"type", "outcome", "option_id", "answer", "answered_by"} {
			if fields[key].JSON != nil {
				return Delta{}, fmt.Errorf("unexpected %s on approval request", key)
			}
		}
		shown := r.begin(itemApproval)
		shown.fields = fields
		q = r.addRequest(Request{ID: id, Seq: seq, ItemSeq: shown.seq, Question: json.RawMessage(data)})
		return requestDelta(*q), nil
	}
	if q == nil || q.Surface != "" {
		return Delta{}, conflict(id)
	}
	var outcome, option string
	if json.Unmarshal(fields["outcome"].JSON, &outcome) != nil {
		return Delta{}, conflict(id)
	}
	switch outcome {
	case "selected":
		if json.Unmarshal(fields["option_id"].JSON, &option) != nil || option == "" || q.Pending() && q.OptionID != option {
			return Delta{}, conflict(id)
		}
	case "cancelled":
		if fields["option_id"].JSON != nil {
			return Delta{}, conflict(id)
		}
	default:
		return Delta{}, conflict(id)
	}
	shown := r.items[q.ItemSeq-1]
	if q.Resolved {
		if !shown.fields["outcome"].is(fields["outcome"]) || !shown.fields["option_id"].is(fields["option_id"]) {
			return Delta{}, conflict(id)
		}
		return Delta{}, nil
	}
	shown.fields["outcome"] = fields["outcome"]
	if option != "" {
		shown.fields["option_id"] = fields["option_id"]
	}
	r.edited(shown)
	return q.resolve(outcome == "cancelled"), nil
}

func (r *Record) draw(seq uint64, eventType string, fields map[string]Value) (Delta, error) {
	id, err := itemID(fields)
	if err != nil {
		return Delta{}, err
	}
	surface := r.surfaces[id]
	if eventType == SurfaceUpdate {
		message := fields["message"].JSON
		if message == nil {
			return Delta{}, errors.New("a surface.update event without a message")
		}
		if surface == nil {
			surface = r.begin(itemSurface)
			surface.fields = map[string]Value{"id": fields["id"]}
			r.surfaces[id] = surface
		}
		return Delta{}, r.drawOn(surface, seq, message)
	}
	var request string
	requestID := fields["request"]
	if err := json.Unmarshal(requestID.JSON, &request); err != nil || request == "" || surface == nil {
		return Delta{}, fmt.Errorf("invalid %s on surface %q", eventType, id)
	}
	q := r.requests[request]
	if eventType == SurfaceWaiting {
		if q != nil {
			if q.Surface == id && !q.Resolved {
				return Delta{}, nil
			}
			return Delta{}, conflict(request)
		}
		if !surface.asked {
			surface.asked = true
			r.edited(surface)
		}
		q = r.addRequest(Request{ID: request, Seq: seq, ItemSeq: surface.seq, Surface: id})
		return requestDelta(*q), nil
	}
	if q == nil || q.Surface != id {
		return Delta{}, conflict(request)
	}
	if eventType == SurfaceCancelled {
		if q.Resolved {
			if q.Cancelled {
				return Delta{}, nil
			}
			return Delta{}, conflict(request)
		}
		return q.resolve(true), nil
	}
	if q.Resolved {
		return Delta{}, conflict(request)
	}
	reply := make(map[string]json.RawMessage, len(fields))
	for name, value := range fields {
		if name != "id" && name != "request" {
			reply[name] = value.JSON
		}
	}
	if err := validateReply(reply); err != nil {
		return Delta{}, err
	}
	if q.Pending() {
		accepted, err := surfaceReply(q.Reply)
		if err != nil || !maps.EqualFunc(accepted, reply, sameJSON) {
			return Delta{}, conflict(request)
		}
	}
	// The surface keeps the data that the person left on it.
	if left, given := reply["data"]; given {
		set, err := json.Marshal(map[string]any{
			"version":         "1.0",
			"updateDataModel": map[string]any{"surfaceId": id, "path": "/", "value": left},
		})
		if err != nil {
			return Delta{}, err
		}
		if err := r.drawOn(surface, seq, set); err != nil {
			return Delta{}, err
		}
	}
	answer := r.begin(itemAnswer)
	answer.fields = map[string]Value{"surface": surface.fields["id"], "request": requestID}
	delete(reply, "data")
	for name, value := range reply {
		answer.keep(seq, name, value)
	}
	q.show(answer, q.Seq)
	return q.resolve(false), nil
}

// drawOn adds a message to those that draw the surface.
func (r *Record) drawOn(surface *item, seq uint64, message json.RawMessage) error {
	surface.messages = append(surface.messages, message)
	all, err := json.Marshal(surface.messages)
	if err != nil {
		return err
	}
	// Only the last version is stored.
	surface.bodies = nil
	surface.keep(seq, "messages", all)
	r.edited(surface, "messages")
	return nil
}

// keep gives the item a value that no runner cut. The value takes its name and
// the number of the event for its body, if it needs one.
func (it *item) keep(seq uint64, name string, raw json.RawMessage) {
	value, body := kept(strconv.FormatUint(seq, 10), name, raw)
	it.fields[name] = value
	delete(it.stored, name)
	if body != nil {
		it.bodies = append(it.bodies, *body)
	}
}

// Storage and clients can change whitespace, key order and string escapes.
// Compare the JSON without converting numbers to floating point.
func sameJSON(a, b json.RawMessage) bool {
	if bytes.Equal(a, b) {
		return true
	}
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	left, err := jsontext.AppendFormat(nil, a, jsontext.ReorderRawObjects(true))
	if err != nil {
		return false
	}
	right, err := jsontext.AppendFormat(nil, b, jsontext.ReorderRawObjects(true))
	return err == nil && bytes.Equal(left, right)
}

func surfaceReply(raw json.RawMessage) (map[string]json.RawMessage, error) {
	var reply map[string]json.RawMessage
	if err := json.Unmarshal(raw, &reply); err != nil {
		return nil, err
	}
	return reply, validateReply(reply)
}

func validateReply(reply map[string]json.RawMessage) error {
	var text string
	if json.Unmarshal(reply["text"], &text) != nil || text == "" {
		return errors.New("missing surface reply text")
	}
	for key, value := range reply {
		switch key {
		case "text":
		case "action", "data":
			if value[0] != '{' {
				return fmt.Errorf("invalid surface %s", key)
			}
		default:
			return fmt.Errorf("unexpected surface reply field %q", key)
		}
	}
	return nil
}
