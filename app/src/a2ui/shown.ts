// The A2UI catalog that agents draw with, which the server names on the
// cards of the agents that draw.
export const CATALOG = "urn:aviary:a2ui:v1";

// What the app tells an agent that it shows, with every message that it
// sends: the agents' catalog, in A2UI 1.0. It is apart from the catalog, so
// that the app reads the renderer only with the first surface.
export const SHOWN = {
  a2uiRendererCapabilities: { "1.0": { supportedCatalogIds: [CATALOG] } },
};
