import { expect, test } from "vitest";

import type { Item } from "../../../client/api";
import { blocks } from "./blocks";

test("where a subagent began does not part the steps around it", () => {
  const read = { type: "tool_call", id: "t1", title: "Read a.go" } as Item;
  const run = { type: "tool_call", id: "t2", title: "go test" } as Item;
  const began: Item = { type: "subagent", id: "worker" };
  expect(blocks([read, began, run], false, new Set())).toEqual([[read, run]]);
});
