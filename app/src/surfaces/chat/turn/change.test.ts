// @vitest-environment node
import { formatPatch, structuredPatch } from "diff";
import { expect, test } from "vitest";
import {
  Api,
  type Item,
  type ToolCall,
  type Turn,
} from "../../../client/api.ts";
import {
  type Change,
  changedIn,
  changedTurns,
  reviewChanges,
  changeOf,
  shownBy,
  sides,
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
      at: "/content/0/text",
      body: "1",
      end: 8192,
    },
    // Where a call was means nothing if it changed nothing.
    { turn_id: first.id, item: 1, at: "/locations", body: "2", end: 8192 },
  ];
  first.items![0] = {
    ...(first.items![0] as ToolCall),
    content: [{ type: "text", text: "A long result" }],
  };
  expect(changedTurns([{ ...first, next_item: undefined }])).toEqual([]);
  const texts = new Map([
    ["3", "one"],
    ["4", "two"],
    ["5", JSON.stringify([{ path: "a.go", line: 71 }])],
  ]);
  const long = (at: string, body: string, json?: boolean) => ({
    turn_id: first.id,
    item: 33,
    at,
    body,
    json,
    end: texts.get(body)!.length,
  });
  const last = {
    items: [
      {
        type: "tool_call" as const,
        id: "33",
        status: "completed" as const,
        content: [{ type: "diff", path: "a.go", old_text: "", new_text: "" }],
        locations: null as unknown as undefined,
      },
    ],
    revision: 7,
    excerpts: [
      long("/content/0/old_text", "3"),
      long("/content/0/new_text", "4"),
      long("/locations", "5", true),
    ],
  };
  const api = new Api("https://api.example.com", async (input) => {
    const url = new URL(String(input));
    if (url.pathname.endsWith("/items")) {
      expect(url.searchParams.get("after")).toBe("32");
      return Response.json(last);
    }
    const text = texts.get(url.pathname.split("/").at(-1)!)!;
    expect(url.search).toBe(`?end=${text.length}`);
    return new Response(text);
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

function patch(
  id: string,
  operation: string,
  text?: string,
  path = "/a",
): ToolCall {
  return {
    type: "tool_call",
    id,
    status: "completed",
    content: [
      {
        type: "diff",
        changes: [{ operation, path }],
        patch: text ? { format: "git_patch", text } : undefined,
      },
    ],
  };
}

test("uses reported operations with or without a matching git patch", () => {
  const t = turn();
  const path = "/home/workspace/app.ts";
  t.items = [
    patch(
      "write",
      "add",
      "diff --git /home/workspace/app.ts /home/workspace/app.ts\nnew file mode 100644\n--- /dev/null\n+++ /home/workspace/app.ts\n@@ -0,0 +1 @@\n+alpha\n",
      path,
    ),
    patch(
      "edit",
      "modify",
      "diff --git /home/workspace/app.ts /home/workspace/app.ts\n--- /home/workspace/app.ts\n+++ /home/workspace/app.ts\n@@ -1 +1 @@\n-alpha\n+beta\n",
      path,
    ),
    {
      type: "tool_call",
      id: "rename",
      status: "completed",
      content: [
        {
          type: "diff",
          changes: [
            { operation: "move", path: "/to", oldPath: "/from" },
            { operation: "modify", path: "/other" },
          ],
        },
      ],
    },
  ];
  expect(changedTurns([t])).toEqual([t]);
  const files = changedIn(t);
  expect(files).toMatchObject([
    {
      path,
      summary: "Added",
      added: 1,
      removed: 0,
      parts: [{ at: 1, lines: [{ sign: "+", text: "beta" }] }],
    },
    { path: "/to", summary: "Moved from /from", incomplete: true, parts: [] },
    { path: "/other", incomplete: true, parts: [] },
  ]);
});

test("keeps the file list authoritative when a patch is missing or malformed", () => {
  const shown = shownBy({
    content: [
      {
        type: "diff",
        changes: [{ path: "/file", operation: "modify" }],
        patch: {
          format: "git_patch",
          text: "--- /other\n+++ /other\n@@ -1 +1 @@\n-false\n+wrong\n",
        },
      },
    ],
  });
  expect(changeOf(shown[0]!.content)).toMatchObject({
    incomplete: true,
    summary: "Modified",
    parts: [],
  });
});

test("a missing patch invalidates only that file, even after the next edit", () => {
  const write = patch(
    "write",
    "add",
    "--- /dev/null\n+++ /a\n@@ -0,0 +1 @@\n+alpha\n",
  );
  const unknown = patch("unknown", "modify");
  const later = patch(
    "later",
    "modify",
    "--- /a\n+++ /a\n@@ -1 +1 @@\n-beta\n+gamma\n",
  );
  const other = patch(
    "other",
    "modify",
    "--- /b\n+++ /b\n@@ -7 +7 @@\n-x\n+y\n",
    "/b",
  );
  for (const items of [
    [write, unknown, other],
    [write, unknown, other, later],
  ]) {
    const files = changedIn({ ...turn(), items });
    expect(files).toMatchObject([
      {
        path: "/a",
        summary: "Added",
        incomplete: true,
        added: 0,
        removed: 0,
        parts: [],
      },
      { path: "/b", added: 1, removed: 1 },
    ]);
    expect(told(files[1]!)).toEqual([["7-x", "7+y"]]);
  }
  expect(told(changeOf(shownBy(later)[0]!.content))).toEqual([
    ["1-beta", "1+gamma"],
  ]);
});

test("a replacement before the last completed edit updates the review", () => {
  const first = patch("one", "modify", "--- /a\n+++ /a\n@@ -1 +1 @@\n-a\n+b\n");
  const last = patch(
    "two",
    "modify",
    "--- /b\n+++ /b\n@@ -1 +1 @@\n-x\n+y\n",
    "/b",
  );
  const review = (item: ToolCall) =>
    changedIn({ ...turn(), items: [item, last] });
  expect(told(review(first)[0]!)).toEqual([["1-a", "1+b"]]);
  const replaced = patch(
    "one",
    "modify",
    "--- /a\n+++ /a\n@@ -1 +1 @@\n-a\n+c\n",
  );
  expect(told(review(replaced)[0]!)).toEqual([["1-a", "1+c"]]);
});

test("keeps the original line numbers and end-of-file markers when drawing and merging patches", () => {
  const first = patch(
    "first",
    "modify",
    "--- /a\n+++ /a\n@@ -1 +1 @@\n-before\n\\ No newline at end of file\n+before\n",
  );
  const direct = changeOf(shownBy(first)[0]!.content);
  expect(direct).toMatchObject({ added: 1, removed: 1 });
  expect(told(direct)).toEqual([
    ["1-before", "\\ No newline at end of file", "1+before"],
  ]);
  const last = patch(
    "last",
    "modify",
    "--- /a\n+++ /a\n@@ -1 +1 @@\n-before\n+after\n",
  );
  expect(told(changedIn({ ...turn(), items: [first, last] })[0]!)).toEqual([
    ["1-before", "\\ No newline at end of file", "1+after"],
  ]);
  const many = patch(
    "many",
    "modify",
    "--- /a\n+++ /a\n@@ -1 +1,2 @@\n a\n+b\n@@ -8 +9 @@\n-c\n+d\n",
  );
  expect(told(changeOf(shownBy(many)[0]!.content))).toEqual([
    ["1 a", "2+b"],
    ["8-c", "9+d"],
  ]);
});

test("loads and merges a large git patch without passing its lines as arguments", async () => {
  const write = patch(
    "create",
    "add",
    "--- /dev/null\n+++ /a\n@@ -0,0 +1,130000 @@\n" + "+x\n".repeat(130000),
  );
  const text = JSON.stringify(write.content);
  const t = turn();
  // Of a content with a great many pieces nothing is left in place.
  t.items = [{ ...write, content: null as unknown as undefined }];
  t.excerpts = [
    {
      turn_id: t.id,
      item: 1,
      at: "/content",
      body: "1",
      json: true,
      end: text.length,
    },
  ];
  const api = new Api(
    "https://api.example.com",
    async () => new Response(text),
  );
  const review = () => reviewChanges(api, "s", t, new AbortController().signal);
  const [initial] = await review();
  expect(initial!.added).toBe(130000);
  expect(initial!.parts[0]!.lines.at(-1)).toEqual({
    sign: "+",
    text: "x",
    number: 130000,
  });
  t.items.push(
    patch(
      "edit",
      "modify",
      "--- /a\n+++ /a\n@@ -130000 +130000 @@\n-x\n+last\n",
    ),
  );
  const [merged] = await review();
  expect(merged!.added).toBe(130000);
  expect(merged!.parts[0]!.lines.at(-1)).toEqual({
    sign: "+",
    text: "last",
    number: 130000,
  });
});

// An edit of a file from one text to another, as a harness tells it with
// the patch, or without one if a text is not known.
const edit = (operation: string, before?: string, after?: string) =>
  patch(
    operation,
    operation,
    before === undefined || after === undefined
      ? undefined
      : formatPatch(
          structuredPatch(
            operation === "add" ? "/dev/null" : "/a",
            operation === "delete" ? "/dev/null" : "/a",
            before,
            after,
          ),
        ),
  );

const one = "1\n2\n3\n";
const two = "1\ntwo\n3\n";

test.each<[string, ToolCall[], string | undefined, string[]]>([
  [
    "created and changed",
    [edit("add", "", one), edit("modify", one, two)],
    "Added",
    ["1+1", "2+two", "3+3"],
  ],
  [
    "changed and deleted",
    [edit("modify", one, two), edit("delete", two, "")],
    "Deleted",
    ["1-1", "2-2", "3-3"],
  ],
  [
    "created and deleted",
    [edit("add", "", one), edit("modify", one, two), edit("delete", two, "")],
    undefined,
    [],
  ],
  [
    "deleted and created the same",
    [edit("delete", one, ""), edit("add", "", one)],
    undefined,
    [],
  ],
  [
    "deleted and created with another text",
    [edit("delete", one, ""), edit("add", "", two)],
    "Modified",
    ["1 1", "2-2", "2+two", "3 3"],
  ],
  [
    "deleted, created and deleted",
    [edit("delete", one, ""), edit("add", "", two), edit("delete", two, "")],
    "Deleted",
    ["1-1", "2-2", "3-3"],
  ],
  [
    "created, deleted by a command and created",
    [edit("add", "", one), edit("add", "", two)],
    "Added",
    ["1+1", "2+two", "3+3"],
  ],
  [
    "changed and changed back",
    [edit("modify", one, two), edit("modify", two, one)],
    undefined,
    [],
  ],
])("tells what a turn did to a file that was %s", (_, items, summary, left) => {
  const [file] = changedIn({ ...turn(), items });
  expect(file!.summary).toBe(summary);
  expect(file!.incomplete).toBeUndefined();
  expect(told(file!).flat()).toEqual(left);
  const signs = (sign: string) =>
    left.filter((line) => line[1] === sign).length;
  expect([file!.added, file!.removed]).toEqual([signs("+"), signs("-")]);
});

test.each([
  ["Deleted", [edit("add", "", one), edit("modify"), edit("delete", two, "")]],
  ["Modified", [edit("delete", one, ""), edit("add")]],
  ["Modified", [edit("delete"), edit("add", "", one)]],
])(
  "never tells that nothing is left of edits without a patch (%s)",
  (summary, items) => {
    const files = changedIn({ ...turn(), items });
    expect(files).toEqual([
      {
        path: "/a",
        summary,
        incomplete: true,
        parts: [],
        added: 0,
        removed: 0,
      },
    ]);
  },
);

test("keeps the change of a file exact through edits after a large rewrite of it", () => {
  const count = 5000;
  const rewrite = patch(
    "rewrite",
    "modify",
    `--- /a\n+++ /a\n@@ -1,${count * 3} +1,${count * 3} @@\n` +
      Array.from(
        { length: count },
        (_, at) => ` ${at}\n-old\n-was ${at}\n+new\n+is ${at}\n`,
      ).join(""),
  );
  const later = patch(
    "later",
    "modify",
    "--- /a\n+++ /a\n@@ -3 +3 @@\n-is 0\n+last\n",
  );
  const other = patch(
    "other",
    "modify",
    "--- /b\n+++ /b\n@@ -7 +7 @@\n-x\n+y\n",
    "/b",
  );
  const [file, last] = changedIn({ ...turn(), items: [rewrite, later, other] });
  expect(file).toMatchObject({
    summary: "Modified",
    added: count * 2,
    removed: count * 2,
  });
  const [lines] = told(file!);
  expect(lines!.slice(0, 6)).toEqual([
    "1 0",
    "2-old",
    "3-was 0",
    "2+new",
    "3+last",
    "4 1",
  ]);
  expect(lines!.at(-1)).toBe(`${count * 3}+is ${count - 1}`);
  expect(told(last!)).toEqual([["7-x", "7+y"]]);
});

// Functions that have a brace and an empty line in common, as in source code.
const functions = (from: number, to: number) =>
  Array.from(
    { length: to - from },
    (_, at) => `function run${from + at}() {\n  step(${from + at});\n}\n\n`,
  ).join("");

test.each([
  {
    name: "is taken out",
    before: functions(0, 2500),
    after: functions(0, 500) + functions(2000, 2500),
    removed: 6000,
    added: 0,
  },
  {
    name: "is put in",
    before: functions(0, 500) + functions(2000, 2500),
    after: functions(0, 2500),
    removed: 0,
    added: 6000,
  },
  {
    name: "is taken out and lines before and after it change",
    before: functions(0, 2500),
    after: (functions(0, 500) + functions(1300, 2500))
      .replace("step(1)", "first()")
      .replace("step(2499)", "last()"),
    removed: 3202,
    added: 2,
  },
])(
  "tells only the lines that changed when a large block $name",
  ({ before, after, ...counts }) => {
    const change = changeOf(
      { type: "diff", path: "a", old_text: before, new_text: after },
      1,
    );
    expect(change).toMatchObject({
      added: counts.added,
      removed: counts.removed,
    });
  },
);

test("tells lines that moved about too much to compare as taken out and put in", () => {
  const count = 2000;
  const change = changeOf(
    {
      type: "diff",
      path: "numbers",
      old_text: lines(1, count),
      new_text: lines(1, count).split("\n").reverse().join("\n"),
    },
    1,
  );
  expect(change).toMatchObject({ added: count, removed: count });
  expect(change.incomplete).toBeUndefined();
  const [told1] = told(change);
  expect(told1![0]).toBe("1-1");
  expect(told1![count]).toBe(`1+${count}`);
  expect(told1!.at(-1)).toBe(`${count}+1`);
});

test("puts what a change takes out beside what it puts in for it", () => {
  // Two lines for one, and further down one that has nothing beside it.
  const from = "a\nb\nc\n" + "k\n".repeat(12) + "x\ny\nz\n";
  const to = "a\nB\nB2\nc\n" + "k\n".repeat(12) + "x\nz\n";
  const [first, second] = sides(
    changeOf({ type: "diff", old_text: from, new_text: to }, 1).parts.map(
      (part) => part.lines,
    ),
  );
  const told = (rows: typeof first) =>
    rows!.map((row) =>
      [row[0], row[1]].map((line) => line && `${line.number} ${line.text}`),
    );
  expect(told(first).slice(0, 4)).toEqual([
    ["1 a", "1 a"],
    ["2 b", "2 B"],
    [undefined, "3 B2"],
    ["3 c", "4 c"],
  ]);
  // The last is what follows the end of the last line.
  expect(told(second).slice(-4)).toEqual([
    ["16 x", "17 x"],
    ["17 y", undefined],
    ["18 z", "18 z"],
    ["19 ", "19 "],
  ]);
});
