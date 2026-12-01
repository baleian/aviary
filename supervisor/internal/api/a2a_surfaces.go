package api

import (
	"encoding/json"
	"slices"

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
	// says what it shows of A2UI, by version.
	a2uiShown = "a2uiRendererCapabilities"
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
