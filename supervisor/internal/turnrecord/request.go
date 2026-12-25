package turnrecord

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
)

// ErrConflict means two observations cannot belong to the same turn record.
var ErrConflict = errors.New("conflicting turn record")

func conflict(id string) error {
	return fmt.Errorf("%w: request %q", ErrConflict, id)
}

// Request identifies an approval or one wait on a surface. Multiple waits
// may share a surface item. Only open approvals need a separate question.
type Request struct {
	ID       string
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

func (r *Record) ask(eventType, data string, fields map[string]json.RawMessage) (Delta, error) {
	id, err := itemID(fields)
	if err != nil {
		return Delta{}, err
	}
	q := r.requests[id]
	if eventType == ApprovalRequested {
		if q != nil {
			if q.Surface == "" && sameValue(q.Question, json.RawMessage(data)) {
				return Delta{}, nil
			}
			return Delta{}, conflict(id)
		}
		for _, key := range []string{"type", "outcome", "option_id", "answer", "answered_by"} {
			if fields[key] != nil {
				return Delta{}, fmt.Errorf("unexpected %s on approval request", key)
			}
		}
		shown := r.begin(itemApproval)
		shown.fields = fields
		q = r.addRequest(Request{ID: id, ItemSeq: shown.seq, Question: json.RawMessage(data)})
		return requestDelta(*q), nil
	}
	if q == nil || q.Surface != "" {
		return Delta{}, conflict(id)
	}
	var outcome, option string
	if json.Unmarshal(fields["outcome"], &outcome) != nil {
		return Delta{}, conflict(id)
	}
	switch outcome {
	case "selected":
		if json.Unmarshal(fields["option_id"], &option) != nil || option == "" || q.Pending() && q.OptionID != option {
			return Delta{}, conflict(id)
		}
	case "cancelled":
		if fields["option_id"] != nil {
			return Delta{}, conflict(id)
		}
	default:
		return Delta{}, conflict(id)
	}
	shown := r.items[q.ItemSeq-1]
	if q.Resolved {
		if !sameValue(shown.fields["outcome"], fields["outcome"]) || !sameValue(shown.fields["option_id"], fields["option_id"]) {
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

func (r *Record) draw(eventType string, fields map[string]json.RawMessage) (Delta, error) {
	id, err := itemID(fields)
	if err != nil {
		return Delta{}, err
	}
	surface := r.surfaces[id]
	if eventType == SurfaceUpdate {
		message := fields["message"]
		if message == nil {
			return Delta{}, errors.New("a surface.update event without a message")
		}
		if surface == nil {
			surface = r.begin(itemSurface)
			surface.fields = map[string]json.RawMessage{"id": fields["id"]}
			r.surfaces[id] = surface
		}
		surface.messages = append(surface.messages, message)
		r.edited(surface, "messages")
		return Delta{}, nil
	}
	var request string
	requestID := fields["request"]
	if err := json.Unmarshal(requestID, &request); err != nil || request == "" || surface == nil {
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
		q = r.addRequest(Request{ID: request, ItemSeq: surface.seq, Surface: id})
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
	reply := fields
	delete(reply, "id")
	delete(reply, "request")
	if err := validateReply(reply); err != nil {
		return Delta{}, err
	}
	if q.Pending() {
		accepted, err := surfaceReply(q.Reply)
		if err != nil || !maps.EqualFunc(accepted, reply, sameValue) {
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
		surface.messages = append(surface.messages, set)
		r.edited(surface, "messages")
	}
	answer := r.begin(itemAnswer)
	delete(reply, "data")
	reply["surface"], reply["request"] = surface.fields["id"], requestID
	answer.fields = reply
	q.show(answer.fields)
	return q.resolve(false), nil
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
