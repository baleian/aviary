import { MessageProcessor, type ProcessableMessage } from "@a2ui/web_core";
import { expect, it } from "vitest";
import { AGENT, AGENT_CATALOGS } from "./catalogs.ts";
import { documents } from "./documents.ts";

// agent-catalogs.json holds the catalog that agents draw with, as an A2UI
// catalog document in a list, for what reads A2UI outside the console: the
// runner checks with it what agents draw, and tells agents how to. `npm test
// -- -u catalogs` writes it again after a component or the instructions
// change.
it("keeps the document of the catalog that agents draw with", async () => {
  await expect(`${JSON.stringify(documents(), null, 2)}\n`).toMatchFileSnapshot(
    "agent-catalogs.json",
  );
});

it("draws the examples that the catalog of agents gives them", () => {
  const agent = documents().find((document) => document.catalogId === AGENT);
  const examples = [
    ...String(agent?.instructions).matchAll(/```json\n([\s\S]*?)\n```/g),
  ].map((found) => JSON.parse(found[1]) as ProcessableMessage[]);
  expect(examples.length).toBeGreaterThanOrEqual(3);
  for (const example of examples) {
    const processor = new MessageProcessor(AGENT_CATALOGS);
    expect(() => processor.processMessages(example)).not.toThrow();
    expect(processor.model.surfacesMap.size).toBe(1);
  }
});
