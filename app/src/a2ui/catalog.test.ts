import { expect, test } from "vitest";
import told from "../../../runner/a2ui/catalog.json?raw";
import { CATALOGS } from "./catalog.ts";
import { CATALOG } from "./shown.ts";

interface Document {
  catalogId?: string;
  components: Record<string, { properties?: object; allOf?: object[] }>;
  functions: Record<string, unknown>;
}

// The names of what a component of the document takes.
function properties(component: Document["components"][string]): string[] {
  const parts = [component, ...(component.allOf ?? [])] as {
    properties?: object;
  }[];
  return parts.flatMap((part) => Object.keys(part.properties ?? {})).sort();
}

test("draws the catalog that agents are told of: each of its components, with what it takes, and its functions", () => {
  const agents = JSON.parse(told) as Document;
  const app = CATALOGS[0]!.toJson() as unknown as Document;
  expect(agents.catalogId).toBe(CATALOG);
  expect(Object.keys(app.components).sort()).toEqual(
    Object.keys(agents.components).sort(),
  );
  for (const [name, component] of Object.entries(agents.components)) {
    expect(properties(app.components[name]!), name).toEqual(
      properties(component),
    );
  }
  expect(Object.keys(app.functions).sort()).toEqual(
    Object.keys(agents.functions).sort(),
  );
});
