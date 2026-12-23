import type { NodeViewProps, ReactComponentImplementation } from "@a2ui/react";
import { Catalog } from "@a2ui/web_core";
import { BASIC_FUNCTIONS } from "@a2ui/web_core/catalogs/basic/v1";
import { createElement } from "react";
import { BASIC } from "./basic.tsx";
import { DATA } from "./data.tsx";
import { Contained } from "./parts.tsx";
import { CATALOG } from "./shown.ts";

function contained({
  view,
  ...component
}: ReactComponentImplementation): ReactComponentImplementation {
  return {
    ...component,
    view:
      view &&
      ((props: NodeViewProps) =>
        createElement(Contained, null, createElement(view, props))),
  };
}

// The catalog's components and functions, drawn in the app's style.
export const CATALOGS = [
  new Catalog(
    CATALOG,
    "1.0",
    [...BASIC, ...DATA].map(contained),
    BASIC_FUNCTIONS,
  ),
];
