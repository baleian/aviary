// @vitest-environment node
import { expect, test } from "vitest";
import { Api, type Item, type Turn } from "../../../client/api.ts";
import {
  type Change,
  changedIn,
  changedTurns,
  reviewChanges,
  changeOf,
  shownBy,
} from "./change.ts";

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

// A change of a file that a tool call made: the text before and the text
// after, the line at which they begin if the harness tells lines, and how
// the call went if it did not complete.
interface Edit {
  path: string;
  old: string | null;
  new: string;
  line?: number;
  status?: string;
}

// A turn whose tool calls changed files.
function turn(...edits: Edit[]): Turn {
  return {
    id: "a-turn",
    seq: 1,
    state: "completed",
    created_at: "2026-12-01T09:00:00Z",
    message: { messageId: "m", role: "ROLE_USER", parts: [] },
    items: edits.map((edit, index): Item => ({
      type: "tool_call",
      id: `t${index}`,
      kind: "edit",
      status: edit.status ?? "completed",
      locations: [{ path: edit.path, line: edit.line }],
      content: [
        {
          type: "diff",
          path: edit.path,
          old_text: edit.old,
          new_text: edit.new,
        },
      ],
    })),
  };
}

test("gathers the files that a turn changed, in the order in which it changed them", () => {
  const files = changedIn(
    turn(
      { path: "a.go", old: null, new: "one\n" },
      { path: "b.go", old: null, new: "new\n" },
      { path: "a.go", old: "one", new: "one\ntwo", line: 1 },
    ),
  );
  expect(
    files.map(({ path, added, removed }) => [path, added, removed]),
  ).toEqual([
    ["a.go", 2, 0],
    ["b.go", 1, 0],
  ]);
});

test("tells a file that a turn wrote and then changed as the file that the turn left", () => {
  const [file] = changedIn(
    turn(
      { path: "a.md", old: null, new: "one\ntwo\nthree\nfour\n" },
      { path: "a.md", old: "two\nthree", new: "two\n3\nand more", line: 2 },
    ),
  );
  expect(told(file!)).toEqual([
    ["1+one", "2+two", "3+3", "4+and more", "5+four"],
  ]);
  // A file that is written anew is the file that was written.
  const [written] = changedIn(
    turn(
      { path: "a.md", old: "two", new: "2", line: 2 },
      { path: "a.md", old: null, new: "all\nnew\n" },
    ),
  );
  expect(told(written!)).toEqual([["1+all", "2+new"]]);
});

test("puts the changes of lines of a file in the order of the file, with the numbers that the lines have in the end", () => {
  const [file] = changedIn(
    turn(
      {
        path: "numbers",
        old: lines(28, 32),
        new: lines(28, 32, { 30: "thirty" }),
        line: 28,
      },
      // A change above another moves it down by the line that it puts in.
      {
        path: "numbers",
        old: lines(3, 7),
        new: lines(3, 7, { 5: "five\nand a half" }),
        line: 3,
      },
    ),
  );
  expect(file).toMatchObject({ added: 3, removed: 2 });
  expect(told(file!)).toEqual([
    ["3 3", "4 4", "5-5", "5+five", "6+and a half", "7 6", "8 7"],
    ["29 28", "30 29", "30-30", "31+thirty", "32 31", "33 32"],
  ]);
});

test("tells changes of lines that touch as one change", () => {
  const [file] = changedIn(
    turn(
      {
        path: "numbers",
        old: lines(4, 10),
        new: lines(4, 10, { 7: "seven" }),
        line: 4,
      },
      {
        path: "numbers",
        old: lines(8, 14),
        new: lines(8, 14, { 11: "eleven" }),
        line: 8,
      },
      // A change of what a change left is the change from what was before.
      {
        path: "numbers",
        old: lines(6, 8, { 7: "seven" }),
        new: lines(6, 8, { 7: "VII" }),
        line: 6,
      },
    ),
  );
  expect(told(file!)).toEqual([
    [
      "4 4",
      "5 5",
      "6 6",
      "7-7",
      "7+VII",
      "8 8",
      "9 9",
      "10 10",
      "11-11",
      "11+eleven",
      "12 12",
      "13 13",
      "14 14",
    ],
  ]);
});

test("keeps a change apart, without its place, from lines that are not what it left", () => {
  const [file] = changedIn(
    turn(
      { path: "a.go", old: "a\nb\nc", new: "a\nB\nc", line: 4 },
      // Something else changed the file between the two.
      { path: "a.go", old: "x\ny", new: "x\nY", line: 5 },
    ),
  );
  expect(file!.parts.map((part) => part.at)).toEqual([5, undefined]);
  expect(file).toMatchObject({ added: 2, removed: 2 });
});

test("tells a text that was replaced in what an earlier change left as one change with it", () => {
  // A harness that tells only the text that it replaced.
  const [file] = changedIn(
    turn(
      {
        path: "cli.py",
        old: "store = Store()\nif add:",
        new: "store = Store()\ntry:\n    go()\nexcept KeyError as exc:\n    print(exc)\nif add:",
      },
      { path: "cli.py", old: "print(exc)", new: "print(exc.args[0])" },
    ),
  );
  expect(told(file!)).toEqual([
    [
      " store = Store()",
      "+try:",
      "+    go()",
      "+except KeyError as exc:",
      "+    print(exc.args[0])",
      " if add:",
    ],
  ]);
});

test("tells a text that has what earlier changes left in it as one change with them", () => {
  const [file] = changedIn(
    turn(
      { path: "a.go", old: "x := 1", new: "x := 2" },
      {
        path: "a.go",
        old: "func f() {\n\tx := 2\n}",
        new: "func f() {\n\tx := 3\n}",
      },
    ),
  );
  expect(told(file!)).toEqual([
    [" func f() {", "-\tx := 1", "+\tx := 3", " }"],
  ]);
});

test("keeps the changes of a file apart whose places are not known", () => {
  const [file] = changedIn(
    turn(
      { path: "a.go", old: "return 1\n", new: "return 2\n" },
      { path: "a.go", old: "x := 1\n", new: "x := 2\n" },
    ),
  );
  expect(file).toMatchObject({ added: 2, removed: 2 });
  expect(told(file!)).toEqual([
    ["-return 1", "+return 2"],
    ["-x := 1", "+x := 2"],
  ]);
});

test("looks for whole lines in what earlier changes left, if a change is of whole lines", () => {
  const [file] = changedIn(
    turn(
      {
        path: "probe.txt",
        old: "line 24\nline 25\nline 26\n",
        new: "line 24\ntwenty-five\nline 26\n",
      },
      // Not the end of the line that the change before left.
      { path: "probe.txt", old: "five\n", new: "5\n" },
      {
        path: "probe.txt",
        old: "twenty-five\nline 26\n",
        new: "25\nline 26\n",
      },
    ),
  );
  expect(told(file!)).toEqual([
    [" line 24", "-line 25", "+25", " line 26"],
    ["-five", "+5"],
  ]);
});

test("counts no change of a call that did not complete", () => {
  expect(
    changedIn(
      turn(
        { path: "a.go", old: "", new: "one\n", status: "failed" },
        { path: "b.go", old: "", new: "two\n", status: "pending" },
      ),
    ),
  ).toEqual([]);
});

test("lists turns with edits most recent first, skipping unfinished and failed calls", () => {
  const first = turn({ path: "a.go", old: null, new: "one\n" });
  const second = turn({ path: "b.go", old: null, new: "two\n" });
  const talked = turn();
  const pending = turn({
    path: "c.go",
    old: null,
    new: "three",
    status: "pending",
  });
  const failed = turn({
    path: "d.go",
    old: null,
    new: "four",
    status: "failed",
  });
  const changes = changedTurns([first, second, talked, pending, failed]);
  expect(changes).toEqual([second, first]);
  expect(changedIn(changes[0]!).map((file) => file.path)).toEqual(["b.go"]);
  expect(changedTurns([talked])).toEqual([]);
});

test("review the first edit beyond item 32 with its exact content and locations", async () => {
  const first: Turn = {
    ...turn(),
    revision: 7,
    items: Array.from({ length: 32 }, (_, i) => ({
      type: "tool_call",
      status: "completed",
      id: String(i),
    })),
    next_item: 32,
  };
  first.excerpts = [
    {
      turn_id: first.id,
      item: 1,
      generation: 1,
      field: "content",
      format: "blocks",
      end: 8192,
      no_diff: true,
    },
  ];
  expect(changedTurns([{ ...first, next_item: undefined }])).toEqual([]);
  const content =
    JSON.stringify({
      type: "diff",
      path: "a.go",
      old_text: "one",
      new_text: "two",
    }) + "\n";
  const locations = JSON.stringify([{ path: "a.go", line: 71 }]);
  const ref = { turn_id: first.id, item: 33, generation: 2 };
  const last = {
    items: [{ type: "tool_call" as const, id: "33", status: "completed" }],
    revision: 7,
    excerpts: [
      {
        ...ref,
        field: "content",
        format: "blocks" as const,
        end: content.length,
      },
      {
        ...ref,
        field: "locations",
        format: "json" as const,
        end: locations.length,
      },
    ],
  };
  const api = new Api("https://api.example.com", async (input) => {
    const url = new URL(String(input));
    if (url.pathname.endsWith("/items")) {
      expect(url.searchParams.get("after")).toBe("32");
      return Response.json(last);
    }
    expect(url.searchParams.get("item")).toBe("33");
    return new Response(
      url.searchParams.get("field") === "content" ? content : locations,
    );
  });
  expect(changedTurns([first])).toEqual([first]);
  expect(
    changedTurns([
      {
        ...turn(),
        ...last,
        excerpts: last.excerpts.map((ref) => ({ ...ref, item: 1 })),
      },
    ]),
  ).toHaveLength(1);
  const files = await reviewChanges(
    api,
    "s",
    first,
    new AbortController().signal,
  );
  expect(told(files[0]!)).toEqual([["71-one", "71+two"]]);
  const stale = new Api("https://api.example.com", async () =>
    Response.json({ ...last, revision: 8 }),
  );
  await expect(
    reviewChanges(stale, "s", first, new AbortController().signal),
  ).rejects.toThrow(/turn changed/);
});
