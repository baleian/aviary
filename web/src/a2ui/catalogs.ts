import { BASIC_FUNCTIONS } from "@a2ui/web_core/catalogs/basic/v1";
import { Catalog } from "@a2ui/web_core/v1_0";
import { BASIC } from "./basic.tsx";
import { CHAT_PARTS } from "./chat.tsx";
import { DATA_PARTS } from "./data.tsx";

// The basic catalog of A2UI, drawn as the console looks.
export const BASIC_ID =
  "https://a2ui.org/specification/v1_0/catalogs/basic/catalog.json";

// The catalog of the console: the basic components, the parts of a
// conversation, and the components that show data.
export const CHAT = "urn:aviary:a2ui:v1";

export const CATALOGS = [
  new Catalog(
    CHAT,
    "1.0",
    [...BASIC, ...CHAT_PARTS, ...DATA_PARTS],
    BASIC_FUNCTIONS,
  ),
  new Catalog(BASIC_ID, "1.0", BASIC, BASIC_FUNCTIONS),
];
