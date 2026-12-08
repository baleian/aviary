// @vitest-environment node
import { expect, test } from "vitest";
import type { Item, Turn } from "../../client/api.ts";
import { changedIn, changeOf } from "./change.ts";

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

// A turn whose tool calls changed the files: each a path, the text before
// and the text after, and how the call went if it did not complete.
function turn(...edits: [string, string | null, string, string?][]): Turn {
  return {
    id: "a-turn",
    seq: 1,
    state: "completed",
    created_at: "2026-12-01T09:00:00Z",
    message: { messageId: "m", role: "ROLE_USER", parts: [] },
    items: edits.map(
      ([path, old_text, new_text, status = "completed"], index): Item => ({
        type: "tool_call",
        id: `t${index}`,
        kind: "edit",
        status,
        content: [{ type: "diff", path, old_text, new_text }],
      }),
    ),
  };
}

test("gathers the files that turns changed, each with its changes", () => {
  const files = changedIn([
    turn(["a.go", "one\n", "one\ntwo\n"], ["b.go", null, "new\n"]),
    // The second change of a file goes on from the first: one change.
    turn(["a.go", "one\ntwo\n", "one\ntwo\nthree\n"]),
  ]);
  expect(
    files.map(({ path, added, removed }) => [path, added, removed]),
  ).toEqual([
    ["a.go", 2, 0],
    ["b.go", 1, 0],
  ]);
  expect(files[0]!.changes).toHaveLength(1);
});

test("keeps the changes of a file apart that do not follow from one another", () => {
  // A harness that tells only the lines that it replaced.
  const [file] = changedIn([
    turn(
      ["a.go", "return 1\n", "return 2\n"],
      ["a.go", "x := 1\n", "x := 2\n"],
    ),
  ]);
  expect(file).toMatchObject({ added: 2, removed: 2 });
  expect(file!.changes).toHaveLength(2);
});

test("counts no change of a call that did not complete", () => {
  expect(
    changedIn([
      turn(["a.go", "", "one\n", "failed"], ["b.go", "", "two\n", "pending"]),
    ]),
  ).toEqual([]);
});
