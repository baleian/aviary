import { expect, it } from "vitest";
import { AGENT_CATALOGS } from "./catalogs.ts";

// agent-catalogs.json holds the catalogs that agents draw with, as the JSON
// Schemas that check their components, for what reads A2UI outside the
// console. `npm test -- -u catalogs` writes it again after a component
// changes.
it("keeps the schemas of the catalogs that agents draw with", async () => {
  const schemas = AGENT_CATALOGS.map((catalog) => catalog.validationSchema);
  await expect(`${JSON.stringify(schemas, null, 2)}\n`).toMatchFileSnapshot(
    "agent-catalogs.json",
  );
});
