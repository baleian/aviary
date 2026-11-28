import { BASIC_FUNCTIONS } from "@a2ui/web_core/catalogs/basic/v1";
import { Catalog } from "@a2ui/web_core/v1_0";
import { BASIC } from "./basic.tsx";
import { CHAT_PARTS } from "./chat.tsx";
import { DATA_PARTS } from "./data.tsx";

// The basic catalog of A2UI, drawn as the console looks.
export const BASIC_ID =
  "https://a2ui.org/specification/v1_0/catalogs/basic/catalog.json";

// The catalog that agents draw with: the basic components and the components
// that show data.
export const AGENT = "urn:aviary:a2ui:v1";

// The catalog of the surfaces that the console draws itself, with the parts
// of a conversation too. An agent cannot draw with it, so nothing that an
// agent draws looks like a request of the console or a message of a person.
export const CONSOLE = "urn:aviary:a2ui:chat:v1";

const AGENT_PARTS = [...BASIC, ...DATA_PARTS];

// What the surfaces of agents may be drawn with.
export const AGENT_CATALOGS = [
  new Catalog(AGENT, "1.0", AGENT_PARTS, BASIC_FUNCTIONS),
  new Catalog(BASIC_ID, "1.0", BASIC, BASIC_FUNCTIONS),
];

// What the surfaces of the console are drawn with.
export const CONSOLE_CATALOGS = [
  new Catalog(CONSOLE, "1.0", [...AGENT_PARTS, ...CHAT_PARTS], BASIC_FUNCTIONS),
];
