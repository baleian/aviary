package api

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"

	"aviary/supervisor/store"
)

// The surfaces that an agent draws go over A2A as the A2A extension of A2UI
// 1.0 has it: each A2UI message as the data of a part of the A2UI type.
const (
	a2uiExtension = "https://a2ui.org/a2a-extension/a2ui/v1.0"
	a2uiType      = "application/a2ui+json"
	// a2uiShown is the key of a message's metadata under which its sender
	// says what it shows of A2UI, by version, and a2uiData the key under
	// which it gives the data of its surfaces.
	a2uiShown = "a2uiRendererCapabilities"
	a2uiData  = "a2uiRendererDataModel"
	// agentCatalog is the A2UI catalog that agents draw with.
	agentCatalog = "urn:aviary:a2ui:v1"
)

// a2uiSupport is how an agent's card declares the extension.
var a2uiSupport = a2a.AgentExtension{
	URI:         a2uiExtension,
	Description: "Draws surfaces in A2UI 1.0 for a client that shows the agents' catalog.",
	Params:      map[string]any{"supportedCatalogIds": []any{agentCatalog}},
}

// shows reports whether the sender of the message shows the surfaces that an
// agent draws: its metadata says, for A2UI 1.0, that it shows the catalog
// that agents draw with.
func shows(message *a2a.Message) bool {
	versions, _ := message.Metadata[a2uiShown].(map[string]any)
	shown, _ := versions["1.0"].(map[string]any)
	catalogs, _ := shown["supportedCatalogIds"].([]any)
	return slices.Contains(catalogs, any(agentCatalog))
}

// drawn returns the part that carries the A2UI message. The part says what
// it is both as A2A 1.0 and as the extension have it.
func drawn(message json.RawMessage) *a2a.Part {
	var data any
	// The message is one of the Supervisor's own records.
	_ = json.Unmarshal(message, &data)
	part := a2a.NewDataPart(data)
	part.MediaType = a2uiType
	part.SetMeta("mimeType", a2uiType)
	return part
}

// surfaceOf returns the agent's message that draws on a surface: the A2UI
// messages, a part each, in order. key tells the message from the others of
// its turn.
func surfaceOf(turn store.Turn, task *a2a.Task, key string, messages []json.RawMessage) *a2a.Message {
	parts := make([]*a2a.Part, len(messages))
	for i, message := range messages {
		parts[i] = drawn(message)
	}
	said := a2a.NewMessageForTask(a2a.MessageRoleAgent, task, parts...)
	said.Extensions = []string{a2uiExtension}
	// The same message has the same ID, however often it is read.
	said.ID = uuid.NewSHA1(turn.ID, []byte(key)).String()
	return said
}

// acting returns the action that the part reports, if the part carries an
// A2UI message of a person's action on a surface.
func acting(part *a2a.Part) (map[string]any, bool) {
	if part.MediaType != a2uiType && part.Metadata["mimeType"] != a2uiType {
		return nil, false
	}
	message, _ := part.Data().(map[string]any)
	action, acts := message["action"].(map[string]any)
	return action, acts
}

// said is a person's answer on a surface: the text, the action of the button
// pressed, if any, and the surface's data if the person changed it.
type said struct {
	Text   string          `json:"text"`
	Action *pressed        `json:"action,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
}

// pressed is a surface button's action, with its context.
type pressed struct {
	Name    string          `json:"name"`
	Context json.RawMessage `json:"context,omitempty"`
}

// object reports whether the JSON value is an object, or absent.
func object(value json.RawMessage) bool {
	return len(value) == 0 || value[0] == '{'
}

// heard returns the answer that the message gives on the surface that the
// call waits on, as the turn records it: the message's text, the action that
// it reports with an A2UI message, and the surface's data as its metadata
// has it. If the message gives none, heard returns the status that asks
// again and says why.
func (a *asked) heard(task *a2a.Task, message *a2a.Message) (json.RawMessage, *a2a.TaskStatus, error) {
	again := func(why string) (json.RawMessage, *a2a.TaskStatus, error) {
		asks := a2a.NewMessageForTask(a2a.MessageRoleAgent, task, a.parts("The answer was not taken: "+why+". ")...)
		at := a.at()
		return nil, &a2a.TaskStatus{State: a2a.TaskStateInputRequired, Message: asks, Timestamp: &at}, nil
	}
	answer := said{Text: strings.TrimSpace(textOf(message))}
	for _, part := range message.Parts {
		action, acts := acting(part)
		if !acts {
			continue
		}
		name, _ := action["name"].(string)
		switch surface, _ := action["surfaceId"].(string); {
		case answer.Action != nil:
			return again("it has more than one action")
		case surface != a.surface:
			return again("its action is of another surface")
		case name == "":
			return again("its action has no name")
		}
		answer.Action = &pressed{Name: name}
		if context, given := action["context"]; given {
			encoded, err := json.Marshal(context)
			if err != nil {
				return nil, nil, err
			}
			if answer.Action.Context = encoded; !object(encoded) {
				return again("the context of its action is not an object")
			}
		}
		// A button says what its press means, or else is known by its
		// action.
		if answer.Text == "" {
			if answer.Text, _ = action["userMessage"].(string); answer.Text == "" {
				answer.Text = name
			}
		}
	}
	if answer.Text == "" {
		return again("it has neither text nor an action")
	}
	model, _ := message.Metadata[a2uiData].(map[string]any)
	surfaces, _ := model["surfaces"].(map[string]any)
	if data, changed := surfaces[a.surface].(map[string]any); changed {
		encoded, err := json.Marshal(data)
		if err != nil {
			return nil, nil, err
		}
		answer.Data = encoded
	}
	encoded, err := json.Marshal(answer)
	return encoded, nil, err
}

// answerOf returns the user's message that answers on a surface: what the
// person said, and the action of the button pressed, if any, as an A2UI
// message. at is the message's place in its task's history.
func answerOf(turn store.Turn, task *a2a.Task, at int, surface, text string, action *pressed) *a2a.Message {
	var parts []*a2a.Part
	if text != "" {
		parts = append(parts, a2a.NewTextPart(text))
	}
	if action != nil {
		parts = append(parts, actionPart(surface, *action))
	}
	answer := a2a.NewMessageForTask(a2a.MessageRoleUser, task, parts...)
	// The same answer has the same message, however often it is read.
	answer.ID = uuid.NewSHA1(turn.ID, []byte("answer "+strconv.Itoa(at))).String()
	return answer
}

// actionPart returns the part that reports the action of a button on the
// surface, as an A2UI message.
func actionPart(surface string, action pressed) *a2a.Part {
	acted := map[string]any{"name": action.Name, "surfaceId": surface, "context": json.RawMessage("{}")}
	if len(action.Context) > 0 {
		acted["context"] = action.Context
	}
	// The parts of the action are JSON already.
	encoded, _ := json.Marshal(map[string]any{"version": "1.0", "action": acted})
	return drawn(encoded)
}
