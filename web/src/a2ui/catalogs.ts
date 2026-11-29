import { BASIC_FUNCTIONS } from "@a2ui/web_core/catalogs/basic/v1";
import { Catalog } from "@a2ui/web_core";
import { BASIC } from "./basic.tsx";
import { CHAT_PARTS } from "./chat.tsx";
import { DATA_PARTS } from "./data.tsx";

// A2UI's basic catalog, drawn in the web UI's style.
export const BASIC_ID =
  "https://a2ui.org/specification/v1_0/catalogs/basic/catalog.json";

// The catalog that agents draw with: the basic components and the components
// that show data.
export const AGENT = "urn:aviary:a2ui:v1";

// The catalog of the surfaces that the web UI draws itself, which adds the
// parts of a conversation. Agents cannot draw with it, so nothing that an
// agent draws can look like a prompt of the web UI or a person's message.
export const CONSOLE = "urn:aviary:a2ui:chat:v1";

const AGENT_PARTS = [...BASIC, ...DATA_PARTS];

// The catalogs that agents' surfaces may use.
export const AGENT_CATALOGS = [
  new Catalog(AGENT, "1.0", AGENT_PARTS, BASIC_FUNCTIONS),
  new Catalog(BASIC_ID, "1.0", BASIC, BASIC_FUNCTIONS),
];

// The catalogs of the web UI's own surfaces.
export const CONSOLE_CATALOGS = [
  new Catalog(CONSOLE, "1.0", [...AGENT_PARTS, ...CHAT_PARTS], BASIC_FUNCTIONS),
];
