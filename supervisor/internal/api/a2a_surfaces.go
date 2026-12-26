package api

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"

	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

// The surfaces that an agent draws go over A2A as the A2A extension of A2UI
// 1.0 has it.
const a2uiExtension = "https://a2ui.org/a2a-extension/a2ui/v1.0"

// a2uiSupport is how the card of an agent that draws surfaces declares the
// extension, with the catalog that agents draw with.
var a2uiSupport = a2a.AgentExtension{
	URI:         a2uiExtension,
	Description: "Draws surfaces in A2UI 1.0 for a client that shows the agents' catalog.",
	Params:      map[string]any{"supportedCatalogIds": []any{driver.AgentCatalog}},
}

// maxReply is the most of an answer on a surface. The runner tells of it in a
// single event.
const maxReply = 1 << 20

// The media type and renderer metadata used by the A2UI extension.
const (
	a2uiType         = "application/a2ui+json"
	a2uiCapabilities = "a2uiRendererCapabilities"
	a2uiData         = "a2uiRendererDataModel"
)

// actionsIn returns the A2UI actions that the message reports: those of the
// A2UI messages of its parts of the A2UI type, which hold a list of them.
func actionsIn(message *a2a.Message) []map[string]any {
	var actions []map[string]any
	for _, part := range message.Parts {
		if part.MediaType != a2uiType && part.Metadata["mimeType"] != a2uiType {
			continue
		}
		messages, _ := part.Data().([]any)
		for _, each := range messages {
			sent, _ := each.(map[string]any)
			if action, acts := sent["action"].(map[string]any); acts {
				actions = append(actions, action)
			}
		}
	}
	return actions
}

// textOf returns the text of the message's text parts.
func textOf(message *a2a.Message) string {
	var texts []string
	for _, part := range message.Parts {
		if text, isText := part.Content.(a2a.Text); isText {
			texts = append(texts, string(text))
		}
	}
	return strings.TrimSpace(strings.Join(texts, "\n"))
}

func surfaceData(message *a2a.Message) map[string]any {
	model, _ := message.Metadata[a2uiData].(map[string]any)
	surfaces, _ := model["surfaces"].(map[string]any)
	return surfaces
}

// said is a person's answer on a surface, as the call that waits on it
// returns it: what they wrote or the text of the button that they pressed,
// the button's action, and the surface's data as they left it.
type said struct {
	Text   string         `json:"text"`
	Action *pressed       `json:"action,omitempty"`
	Data   map[string]any `json:"data,omitempty"`
}

// pressed is the action of a button on a surface, with its context.
type pressed struct {
	Name    string         `json:"name"`
	Context map[string]any `json:"context,omitempty"`
}

// heard returns the answer that the message gives on the surface on which a
// call waits, as the call returns it: the message's text, the action on the
// surface that an A2UI message of it reports, and the surface's data as the
// message's metadata has it. An answer with an action but no text takes the
// action's name. If the message gives no answer, heard returns the status
// that asks again and says why.
func (a *asked) heard(task *a2a.Task, message *a2a.Message) (json.RawMessage, *a2a.TaskStatus, error) {
	again := func(why string) (json.RawMessage, *a2a.TaskStatus, error) {
		asks := a2a.NewMessageForTask(a2a.MessageRoleAgent, task, a.parts("The answer was not taken: "+why+". ")...)
		return nil, &a2a.TaskStatus{State: a2a.TaskStateInputRequired, Message: asks}, nil
	}
	answer := said{Text: textOf(message)}
	answer.Data, _ = surfaceData(message)[a.surface].(map[string]any)
	actions := actionsIn(message)
	switch {
	case len(actions) > 1:
		return again("it has more than one action")
	case len(actions) == 1:
		action := actions[0]
		name, _ := action["name"].(string)
		if surface, _ := action["surfaceId"].(string); surface != a.surface || name == "" {
			return again("its action is not one of the surface's")
		}
		context, _ := action["context"].(map[string]any)
		answer.Action = &pressed{Name: name, Context: context}
	}
	if answer.Text == "" {
		if answer.Action == nil {
			return again("it has neither text nor an action of the surface")
		}
		answer.Text = answer.Action.Name
	}
	encoded, err := json.Marshal(answer)
	if len(encoded) > maxReply {
		return again("it is larger than 1 MiB")
	}
	return encoded, nil, err
}

// drawn returns the agent's message that draws on a surface: a part of the
// A2UI type with the A2UI messages, which the part says it is both as A2A
// 1.0 and as the extension have it. key tells the message from the others of
// its turn, so that the same message has the same ID however often it is
// read.
func drawn(turn store.Turn, task *a2a.Task, key string, messages []json.RawMessage) *a2a.Message {
	said := a2a.NewMessageForTask(a2a.MessageRoleAgent, task, drawing(messages))
	said.Extensions = []string{a2uiExtension}
	said.ID = uuid.NewSHA1(turn.ID, []byte(key)).String()
	return said
}

func drawing(messages []json.RawMessage) *a2a.Part {
	data := make([]any, 0, len(messages))
	for _, message := range messages {
		var value any
		// The messages are the Supervisor's own records.
		_ = json.Unmarshal(message, &value)
		data = append(data, value)
	}
	part := a2a.NewDataPart(data)
	part.MediaType = a2uiType
	part.SetMeta("mimeType", a2uiType)
	return part
}

func hasDrawing(task *a2a.Task, turn store.Turn, id string) bool {
	messageID := uuid.NewSHA1(turn.ID, []byte("surface "+id)).String()
	for _, m := range task.History {
		if m.Role == a2a.MessageRoleAgent && m.ID == messageID {
			return true
		}
	}
	return false
}

// drawnIn returns the parts that draw the surface: its messages, or a link to
// them.
func drawnIn(base string, item turnrecord.Item) []*a2a.Part {
	var surface struct{ Messages []json.RawMessage }
	// The items are the Supervisor's own records.
	_ = json.Unmarshal(item.Item, &surface)
	if len(surface.Messages) > 0 {
		return []*a2a.Part{drawing(surface.Messages)}
	}
	return links(base, item, "messages")
}

func (v *turnView) surfaceMessage(task *a2a.Task, base string, item turnrecord.Item) *a2a.Message {
	var surface struct{ ID string }
	_ = json.Unmarshal(item.Item, &surface)
	m := a2a.NewMessageForTask(a2a.MessageRoleAgent, task, drawnIn(base, item)...)
	if m.Parts[0].MediaType == a2uiType {
		m.Extensions = []string{a2uiExtension}
	}
	m.ID = uuid.NewSHA1(v.turn.ID, []byte("surface "+surface.ID)).String()
	return m
}

// Keep one off-page result directly usable by an A2UI renderer.
// For several, return a versioned list of files in creation order.
func (v *turnView) resultSurfaces(task *a2a.Task, base string) *a2a.Message {
	c := v.card
	if c.SingleSurface != nil {
		return v.surfaceMessage(task, base, *c.SingleSurface)
	}
	link := base + "/messages?after=" + strconv.Itoa(c.NextItem) + "&revision=" + strconv.FormatInt(c.Revision, 10)
	index := &a2a.Part{Content: a2a.URL(link), MediaType: "application/json", Filename: "surfaces.json"}
	m := a2a.NewMessageForTask(a2a.MessageRoleAgent, task, index)
	m.ID = uuid.NewSHA1(v.turn.ID, []byte(surfaceArtifact)).String()
	return m
}

// acted checks the action that the message reports on a surface of an
// earlier task, if it reports one: the press of a button that outlasts its
// turn. The message names the task, alone, in referenceTaskIds: an ended
// task of the message's context, whose turn drew the surface and did not wait
// on it.
func (h a2aHandler) acted(ctx context.Context, message *a2a.Message, session uuid.UUID) error {
	actions := actionsIn(message)
	if len(actions) == 0 {
		return nil
	}
	invalid := func(why string) error { return a2a.NewError(a2a.ErrInvalidParams, why) }
	surface, _ := actions[0]["surfaceId"].(string)
	name, _ := actions[0]["name"].(string)
	switch {
	case len(actions) > 1:
		return invalid("the message reports more than one action")
	case surface == "" || name == "":
		return invalid("an action has a name and a surfaceId")
	case session == uuid.Nil || len(message.ReferenceTasks) != 1:
		return invalid("a message that reports an action names the task of its surface, alone, in referenceTaskIds")
	}
	turn, _, err := h.turnOf(ctx, message.ReferenceTasks[0])
	switch {
	case errors.Is(err, errNoTask):
		return invalid("referenceTaskIds names no task of the agent")
	case err != nil:
		return err
	case turn.SessionID != session || turn.EndedAt == nil:
		return invalid("referenceTaskIds names an ended task of the message's context")
	}
	asked, err := h.store.SurfaceAsked(ctx, turn.ID, surface)
	if errors.Is(err, store.ErrNotFound) {
		return invalid("the task drew no surface " + strconv.Quote(surface))
	}
	if err != nil {
		return err
	}
	if asked {
		return invalid("the task waited on the surface, which takes no answer once its task has ended")
	}
	return nil
}
