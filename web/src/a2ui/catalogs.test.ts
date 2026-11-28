import { expect, it } from "vitest";
import { AGENT_CATALOGS } from "./catalogs.ts";

// agent-catalogs.json holds the catalogs that agents draw with, as A2UI
// catalog documents, for what reads A2UI outside the console: the runner
// checks with them what agents draw. `npm test -- -u catalogs` writes it
// again after a component changes.
it("keeps the documents of the catalogs that agents draw with", async () => {
  const documents = AGENT_CATALOGS.map((catalog) => catalog.toJson());
  await expect(`${JSON.stringify(documents, null, 2)}\n`).toMatchFileSnapshot(
    "agent-catalogs.json",
  );
});
