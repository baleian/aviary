package driver

import "encoding/json"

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
