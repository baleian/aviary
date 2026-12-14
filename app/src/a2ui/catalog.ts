import { Catalog } from "@a2ui/web_core";
import { BASIC_FUNCTIONS } from "@a2ui/web_core/catalogs/basic/v1";
import { BASIC } from "./basic.tsx";
import { DATA } from "./data.tsx";
import { CATALOG } from "./shown.ts";

// The catalog's components and functions, drawn in the app's style.
export const CATALOGS = [
  new Catalog(CATALOG, "1.0", [...BASIC, ...DATA], BASIC_FUNCTIONS),
];
