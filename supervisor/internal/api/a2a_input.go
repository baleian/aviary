package api

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aext/structuredinput"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/google/uuid"

	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

// asked is a request of a turn's harness that waits for a person's answer:
// an approval request, or a call that waits on a surface. The turn's task
// then requires input: its status asks with text for people, and, for an
// approval request, with the tool call as data and with a request of the
// Structured Input extension for the ID of one of the options, or, for a
// surface, with the surface as data.
type asked struct {
	ID       string          `json:"id"`
	ToolCall json.RawMessage `json:"tool_call"`
	Options  []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"options"`
	// surface is the surface on which a call waits, or empty for an
	// approval request.
	surface string
	// since is when the turn began to wait.
	since time.Time
	// input is the request as one for a structured input, and schema the
	// part that carries it.
	input  *structuredinput.Request
	schema *a2a.Part
}

// waitingIn returns the requests of the turn's record that wait for a
// person's answer, oldest first.
func waitingIn(record *turnrecord.Record) []turnrecord.Request {
	if record == nil {
		return nil
	}
	var waiting []turnrecord.Request
	for _, request := range record.Requests() {
		if request.Waiting() {
			waiting = append(waiting, request)
		}
	}
	return waiting
}

// askingFor returns the request of a turn that has waited since the time.
func askingFor(request turnrecord.Request, since time.Time) (*asked, error) {
	if request.Surface != "" {
		return &asked{ID: request.ID, surface: request.Surface, since: since}, nil
	}
	return asking(request.Question, since)
}

// asking returns the approval request, as its runner reported it, of a turn
// that has waited since the time.
func asking(request json.RawMessage, since time.Time) (*asked, error) {
	a := &asked{since: since}
	if err := json.Unmarshal(request, a); err != nil {
		return nil, err
	}
	option := &jsonschema.Schema{Type: "string"}
	for _, offered := range a.Options {
		option.OneOf = append(option.OneOf, &jsonschema.Schema{Const: jsonschema.Ptr[any](offered.ID), Title: offered.Name})
	}
	a.input = &structuredinput.Request{ID: a.ID, Schema: &jsonschema.Schema{
		Type: "object", Title: a.what(),
		Properties: map[string]*jsonschema.Schema{"option": option},
		Required:   []string{"option"},
	}}
	var err error
	a.schema, err = a.input.Part()
	return a, err
}

// what returns what the harness asks to do: the title of its tool call, or
// else the call's kind or ID.
func (a *asked) what() string {
	var call struct{ ID, Title, Kind string }
	// A request without a tool call is described as one.
	_ = json.Unmarshal(a.ToolCall, &call)
	switch {
	case call.Title != "":
		return call.Title
	case call.Kind != "":
		return call.Kind
	case call.ID != "":
		return "tool call " + call.ID
	}
	return "a tool call"
}

// parts returns the parts that ask, before the schema of the answer: the
// question for people after the preface, and the tool call, or the surface.
func (a *asked) parts(preface string) []*a2a.Part {
	if a.surface != "" {
		return []*a2a.Part{
			a2a.NewTextPart(preface + "Waiting for an answer on surface " + strconv.Quote(a.surface) + "."),
			a2a.NewDataPart(map[string]any{"surface": map[string]any{"id": a.surface, "request": a.ID}}),
		}
	}
	text := preface + "Permission required: " + a.what() + "."
	var names []string
	for _, offered := range a.Options {
		if offered.Name == "" {
			offered.Name = offered.ID
		}
		names = append(names, offered.Name)
	}
	if len(names) > 0 {
		text += "\nReply with one of: " + strings.Join(names, ", ") + "."
	}
	parts := []*a2a.Part{a2a.NewTextPart(text)}
	var call any
	if json.Unmarshal(a.ToolCall, &call) == nil && call != nil {
		parts = append(parts, a2a.NewDataPart(map[string]any{"toolCall": call}))
	}
	return parts
}

// status returns the status of the turn's task while the request waits.
func (a *asked) status(turn store.Turn, task *a2a.Task) a2a.TaskStatus {
	message := a2a.NewMessageForTask(a2a.MessageRoleAgent, task, a.parts("")...)
	if a.schema != nil {
		message.Parts = append(message.Parts, a.schema)
		message.Extensions = []string{structuredinput.URI}
	}
	// The same request has the same message, however often it is read.
	message.ID = a.messageID(turn)
	at := a.since
	return a2a.TaskStatus{State: a2a.TaskStateInputRequired, Message: message, Timestamp: &at}
}

func (a *asked) messageID(turn store.Turn) string {
	return uuid.NewSHA1(turn.ID, []byte("input "+a.ID)).String()
}

// chosen returns the ID of the option that the message chooses: with a
// structured input, or with text that is the ID or the name of an option. If
// the message chooses none, chosen returns the status that asks again and
// says why.
func (a *asked) chosen(ctx context.Context, task *a2a.Task, message *a2a.Message) (string, *a2a.TaskStatus, error) {
	read, err := new(structuredinput.Processor).Process(ctx, a.input, message)
	if err != nil {
		return "", nil, err
	}
	var why string
	switch read.Outcome {
	case structuredinput.OutcomeAccepted:
		var answer struct {
			Option string `json:"option"`
		}
		if err := read.Decode(&answer); err != nil {
			return "", nil, err
		}
		// A request without options has a schema that takes any.
		for _, offered := range a.Options {
			if answer.Option == offered.ID {
				return offered.ID, nil, nil
			}
		}
		why = "it is none of the options"
	case structuredinput.OutcomeInvalid:
		why = "it is not as the schema has it"
	case structuredinput.OutcomeIDMismatch:
		why = "it answers another request"
	case structuredinput.OutcomeMultipleInputs:
		why = "it has more than one answer"
	default:
		var typed []string
		for _, part := range message.Parts {
			if text, isText := part.Content.(a2a.Text); isText {
				typed = append(typed, string(text))
			}
		}
		chose := strings.TrimSpace(strings.Join(typed, " "))
		for _, offered := range a.Options {
			if read.Errors == nil && chose != "" && (strings.EqualFold(chose, offered.ID) || strings.EqualFold(chose, offered.Name)) {
				return offered.ID, nil, nil
			}
		}
		why = "it is none of the options"
	}
	again, err := read.NewRetryEvent(task, a.parts("The answer was not taken: "+why+". ")...)
	if err != nil {
		return "", nil, err
	}
	// A request that is asked again is as old as it was.
	at := a.since
	again.Status.Timestamp = &at
	return "", &again.Status, nil
}
