package api

import (
	"github.com/a2aproject/a2a-go/v2/a2a"

	"aviary/supervisor/internal/driver"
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
