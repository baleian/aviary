import { Catalog } from "@a2ui/web_core";
import { BASIC_FUNCTIONS } from "@a2ui/web_core/catalogs/basic/v1";
import { BASIC } from "./basic.tsx";
import { DATA } from "./data.tsx";

// The A2UI catalog that agents draw with, which the server names on the
// cards of the agents that draw.
export const CATALOG = "urn:aviary:a2ui:v1";

// The catalog's components and functions, drawn in the app's style.
export const CATALOGS = [
  new Catalog(CATALOG, "1.0", [...BASIC, ...DATA], BASIC_FUNCTIONS),
];

// What the app tells an agent that it shows, with every message that it
// sends: the agents' catalog, in A2UI 1.0.
export const SHOWN = {
  a2uiRendererCapabilities: { "1.0": { supportedCatalogIds: [CATALOG] } },
};
