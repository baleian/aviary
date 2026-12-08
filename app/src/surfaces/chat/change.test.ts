// @vitest-environment node
import { expect, test } from "vitest";
import { changeOf } from "./change.ts";

// The numbers from one to the count, a line each.
const lines = (count: number, changed: Record<number, string> = {}) =>
  Array.from({ length: count }, (_, at) => changed[at + 1] ?? `${at + 1}`)
    .join("\n")
    .concat("\n");

test("tells the change of a file as the lines taken out and put in, with those around them", () => {
  const change = changeOf({
    type: "diff",
    path: "numbers",
    old_text: lines(20),
    new_text: lines(20, { 10: "ten\nand a half" }),
  });
  expect(change).toMatchObject({ added: 2, removed: 1 });
  expect(change.parts).toHaveLength(1);
  expect(
    change.parts[0]!.lines.map(
      ({ sign, number, text }) => sign + number + text,
    ),
  ).toEqual([
    " 77",
    " 88",
    " 99",
    "-1010",
    "+10ten",
    "+11and a half",
    " 1211",
    " 1312",
    " 1413",
  ]);
});

test("tells the parts of a file that changed apart", () => {
  const { parts } = changeOf({
    type: "diff",
    path: "numbers",
    old_text: lines(40),
    new_text: lines(40, { 5: "five", 30: "thirty" }),
  });
  expect(parts.map((part) => part.at)).toEqual([2, 27]);
});

test("tells a new file as lines put in", () => {
  const change = changeOf({
    type: "diff",
    path: "new",
    old_text: null,
    new_text: "a\nb\n",
  });
  expect(change).toMatchObject({ added: 2, removed: 0 });
  expect(change.parts[0]!.lines).toEqual([
    { sign: "+", number: 1, text: "a" },
    { sign: "+", number: 2, text: "b" },
  ]);
});
