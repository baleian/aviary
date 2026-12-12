// @vitest-environment node
import { expect, test } from "vitest";
import { type Change, changeOf, shownBy } from "./change.ts";

// The lines of a file of numbers, from one line to another, as a harness
// that tells lines tells them: each line is its number unless it changed.
const lines = (
  from: number,
  to: number,
  changed: Record<number, string> = {},
) =>
  Array.from(
    { length: to - from + 1 },
    (_, at) => changed[from + at] ?? `${from + at}`,
  ).join("\n");

// The lines of the parts of a change, each with its number if it has one.
const told = ({ parts }: Change) =>
  parts.map((part) =>
    part.lines.map(({ sign, number, text }) => `${number ?? ""}${sign}${text}`),
  );

test("tells the change of lines of a file, with the numbers that they have in the file", () => {
  const change = changeOf(
    {
      type: "diff",
      path: "numbers",
      old_text: lines(4, 16),
      new_text: lines(4, 16, { 10: "ten\nand a half" }),
    },
    4,
  );
  expect(change).toMatchObject({ added: 2, removed: 1 });
  expect(told(change)).toEqual([
    [
      "7 7",
      "8 8",
      "9 9",
      "10-10",
      "10+ten",
      "11+and a half",
      "12 11",
      "13 12",
      "14 13",
    ],
  ]);
  expect(change.parts[0]!.at).toBe(7);
});

test("tells the parts of a file that changed apart", () => {
  const { parts } = changeOf(
    {
      type: "diff",
      path: "numbers",
      old_text: lines(1, 40),
      new_text: lines(1, 40, { 5: "five", 30: "thirty" }),
    },
    1,
  );
  expect(parts.map((part) => part.at)).toEqual([2, 27]);
});

test("tells a text that was replaced somewhere in a file without numbers", () => {
  const change = changeOf({
    type: "diff",
    path: "a.go",
    old_text: "\tx := 1\n\treturn x",
    new_text: "\tx := 2\n\treturn x",
  });
  expect(told(change)).toEqual([["-\tx := 1", "+\tx := 2", " \treturn x"]]);
  expect(change.parts[0]!.at).toBeUndefined();
});

test("tells a new file as lines put in", () => {
  const change = changeOf({
    type: "diff",
    path: "new",
    old_text: null,
    new_text: "a\nb\n",
  });
  expect(change).toMatchObject({ added: 2, removed: 0 });
  expect(told(change)).toEqual([["1+a", "2+b"]]);
});

test("gives each change of a file that a call shows the line that the call tells for it", () => {
  const diff = (old_text: string) => ({
    type: "diff",
    path: "a.go",
    old_text,
    new_text: "",
  });
  const shown = shownBy({
    content: [
      diff("first"),
      { type: "text", text: "Done" },
      { ...diff("other"), path: "b.go" },
      diff("second"),
    ],
    locations: [
      { path: "a.go", line: 3 },
      { path: "b.go" },
      { path: "a.go", line: 40 },
    ],
  });
  expect(shown.map(({ content, line }) => [content.old_text, line])).toEqual([
    ["first", 3],
    ["other", undefined],
    ["second", 40],
  ]);
});
