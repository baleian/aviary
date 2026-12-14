package driver

import (
	"encoding/json"

	"aviary/supervisor/internal/sandbox"
)

// AgentCatalog is the A2UI catalog that agents draw with.
const AgentCatalog = "urn:aviary:a2ui:v1"

// ownServer is the name of the MCP server that the runner gives the harness
// of an agent that draws surfaces.
const ownServer = "aviary"

// Shows reports whether the sender of the message shows the surfaces that
// agents draw: whether the A2UI renderer capabilities that it sends, for A2UI
// 1.0, name the agents' catalog. As the A2A extension of A2UI has it, they
// are in the message's metadata, or else in that of one of its data parts.
func Shows(message json.RawMessage) bool {
	type metadata struct {
		Capabilities *struct {
			Version struct {
				Catalogs []string `json:"supportedCatalogIds"`
			} `json:"1.0"`
		} `json:"a2uiRendererCapabilities"`
	}
	var sent struct {
		Metadata metadata `json:"metadata"`
		Parts    []struct {
			Data     json.RawMessage `json:"data"`
			Metadata metadata        `json:"metadata"`
		} `json:"parts"`
	}
	if json.Unmarshal(message, &sent) != nil {
		return false
	}
	said := []metadata{sent.Metadata}
	for _, part := range sent.Parts {
		if part.Data != nil {
			said = append(said, part.Metadata)
		}
	}
	for _, each := range said {
		if each.Capabilities != nil {
			for _, catalog := range each.Capabilities.Version.Catalogs {
				if catalog == AgentCatalog {
					return true
				}
			}
			return false
		}
	}
	return false
}

// a2uiType is the media type of a part that carries A2UI messages.
const a2uiType = "application/a2ui+json"

// actionOf returns the action of a button on a surface of an earlier turn
// that the message reports, if it reports one: in an A2UI message of a part
// of the A2UI type.
func actionOf(message json.RawMessage) *sandbox.Action {
	var sent struct {
		Parts []struct {
			Data      json.RawMessage `json:"data"`
			MediaType string          `json:"mediaType"`
			Metadata  struct {
				MimeType string `json:"mimeType"`
			} `json:"metadata"`
		} `json:"parts"`
	}
	if json.Unmarshal(message, &sent) != nil {
		return nil
	}
	for _, part := range sent.Parts {
		if part.MediaType != a2uiType && part.Metadata.MimeType != a2uiType {
			continue
		}
		var said []struct {
			Action *struct {
				Name    string         `json:"name"`
				Surface string         `json:"surfaceId"`
				Context map[string]any `json:"context"`
			} `json:"action"`
		}
		if json.Unmarshal(part.Data, &said) != nil {
			continue
		}
		for _, each := range said {
			if each.Action != nil {
				return &sandbox.Action{Surface: each.Action.Surface, Name: each.Action.Name, Context: each.Action.Context}
			}
		}
	}
	return nil
}
