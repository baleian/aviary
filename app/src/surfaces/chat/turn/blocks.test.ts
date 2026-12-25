import { expect, test } from "vitest";

import type { Item, Work } from "../../../client/api";
import { atWork, blocks, placed } from "./blocks";

const call = (id: string): Item => ({ type: "tool_call", id });
const gave = (id: string): Item => ({ type: "subagent", id });
const said = (text: string): Item => ({ type: "message", text });
const told = (...items: Item[]) => blocks(items, true, new Set());

test("the subagents that began one after another are together between the steps", () => {
  const all = told(call("a"), gave("x"), gave("y"), call("b"), gave("z"));
  expect(all).toEqual([
    [call("a")],
    { type: "subagents", items: [gave("x"), gave("y")] },
    [call("b")],
    { type: "subagents", items: [gave("z")] },
  ]);
});

test("the agent is past the steps after which it spoke or gave others work", () => {
  const at = (...items: Item[]) => atWork(told(...items));
  expect(at(said("Hi."), call("a"))).toBe(1);
  expect(at(call("a"), said("Hi."))).toBe(-1);
  expect(at(call("a"), gave("x"))).toBe(-1);
  expect(at(call("a"), gave("x"), call("b"))).toBe(2);
});

test("finds the work that each subagent got where it began, in order, and the rest", () => {
  const work = (id: string, subagent_id: string) =>
    ({ id, subagent_id }) as Work;
  const [first, other, again, inner] = [
    work("1", "x"),
    work("2", "y"),
    work("3", "x"),
    work("4", "of y"),
  ];
  const items = [gave("x"), said("Once more."), gave("x"), gave("new")];
  const { at, rest } = placed(items, [first!, other!, again!, inner!]);
  expect(items.map((item) => at.get(item))).toEqual([
    first,
    undefined,
    again,
    undefined,
  ]);
  expect(rest).toEqual([other, inner]);
});
