import { expect, test } from "vitest";
import type { Item, ToolCall } from "../../../client/api.ts";
import {
  type Call,
  about,
  givenIn,
  inShort,
  pictureOf,
  startsIn,
  summed,
  tenseOf,
  worked,
} from "./tool.ts";

const edit = (path: string): Call => ({
  id: "1",
  kind: "edit",
  title: "Edit",
  locations: [{ path }],
});

test("tells a file of the workspace by its path there, and any other as it is", () => {
  expect(inShort(edit("/home/workspace/src/app.ts"))).toBe("Edit src/app.ts");
  expect(inShort(edit("./src/app.ts"))).toBe("Edit src/app.ts");
  expect(inShort(edit("/etc/hosts"))).toBe("Edit /etc/hosts");
  // What a person allows is told whole.
  expect(about(edit("/home/workspace/src/app.ts"))).toBe(
    "/home/workspace/src/app.ts",
  );
  // A command is no path.
  expect(
    inShort({ id: "1", kind: "execute", input: { command: "./build.sh" } }),
  ).toBe("Run ./build.sh");
});

test("sums up calls in a sentence, in the order that they began in", () => {
  const did = (kind: string | undefined, ...on: string[]) =>
    on.map((path, nth) => ({
      type: "tool_call" as const,
      id: `${kind} ${path} ${nth}`,
      kind,
      locations: [{ path }],
    }));
  expect(summed(did("execute", "a"))).toBe("Ran a command");
  expect(
    summed([
      ...did("read", "a.go", "b.go", "a.go"),
      ...did("edit", "a.go", "a.go"),
      ...did("execute", "a", "a"),
    ]),
    // A file that was read twice is one file. A command that ran twice ran
    // twice.
  ).toBe("Read 2 files, edited a file, ran 2 commands");
  expect(summed([...did("search", "a"), ...did("fetch", "a", "b")])).toBe(
    "Searched, fetched 2 pages",
  );
  expect(summed([])).toBe("");
});

test("tells tools of no known kind, and those of MCP servers, by their names", () => {
  const used = (title: string, tool?: string, kind = "other") => ({
    type: "tool_call" as const,
    id: `${title} ${(nth += 1)}`,
    kind,
    title,
    ...(tool && { mcp: { server: "s", tool } }),
  });
  let nth = 0;
  const image = () => used("studio: get_image", "get_image");
  expect(
    summed([
      used("ToolSearch"),
      image(),
      used("ls", undefined, "execute"),
      image(),
      image(),
      // Whatever its harness says that it does.
      used("studio: get_queue", "get_queue", "read"),
    ]),
  ).toBe("ToolSearch, get_image ×3, ran a command, get_queue");
  expect(inShort(image(), "done")).toBe("Called get_image");
  // One may be called as a kind is.
  expect(summed([used("a.go", undefined, "search"), used("search")])).toBe(
    "Searched, search",
  );
});

test("names no more than a few tools", () => {
  const calls = Array.from({ length: 33 }, (_, nth) => ({
    type: "tool_call" as const,
    id: String(nth),
    title: `Look at file-${nth}`,
  }));
  expect(summed([...calls, calls[1]!])).toBe(
    "Look at file-0, Look at file-1, Look at file-2, Look at file-3, 29 more calls",
  );
  const nameless = calls.map(({ type, id }) => ({ type, id }));
  expect(summed(nameless)).toBe("33 calls");
  expect(summed(nameless.slice(1, 2))).toBe("1 call");
});

test("tells calls of one tool apart by what they were given", () => {
  const given = (input: unknown) => givenIn({ id: "1", input });
  expect(given({ action: "analyze", filename: "cover.json", steps: 30 })).toBe(
    "analyze · cover.json · steps 30",
  );
  expect(given({ text: "One\nTwo", tags: ["a"], dry: false, none: null })).toBe(
    "One … · dry false",
  );
  expect(given({ prompt: "a".repeat(5000) })).toHaveLength(200);
  expect(given(undefined)).toBe("");
  expect(given("plain")).toBe("");
});

test("tells a call as asked for, going on or done", () => {
  const call = { ...edit("a.go"), id: "1" };
  const told = (status: string, over = false) =>
    inShort(call, tenseOf({ ...call, status }, over));
  expect(told("in_progress")).toBe("Editing a.go");
  // Claude Code leaves a call as pending until it has ended.
  expect(told("pending")).toBe("Editing a.go");
  expect(told("completed")).toBe("Edited a.go");
  expect(told("failed")).toBe("Edited a.go");
  // Nothing goes on in a turn that is over.
  expect(told("in_progress", true)).toBe("Edit a.go");
  expect(told("pending", true)).toBe("Edit a.go");
});

test("tells only what a tool does while the model still writes what it is given", () => {
  const terminal: Call = { id: "1", kind: "execute", title: "Terminal" };
  const told = (call: Call) => inShort(call, tenseOf(call));
  expect(told({ ...terminal, status: "pending", input: {} })).toBe("Running");
  const input = { command: "ls" };
  expect(told({ ...terminal, status: "pending", input })).toBe("Running ls");
  // A tool that takes nothing, and one that goes by its name.
  const plan: Call = { id: "2", title: "List tasks", input: {} };
  expect(told({ ...plan, kind: "read", status: "completed" })).toBe(
    "Read List tasks",
  );
  expect(told({ ...plan, status: "pending" })).toBe("List tasks");
});

test("sums how long calls were at work, those at once only once, without those that asked a person", () => {
  const at = (second: number) =>
    new Date(Date.UTC(2026, 11, 1) + second * 1000).toISOString();
  const call = (id: string, from: number, to?: number): ToolCall => ({
    type: "tool_call",
    id,
    started_at: at(from),
    ...(to !== undefined && { ended_at: at(to) }),
  });
  const asked: Item = { type: "approval", id: "1", tool_call: { id: "plan" } };
  const took = (...items: Item[]) =>
    worked(
      items.filter((item) => item.type === "tool_call"),
      startsIn(items),
    );
  expect(took(call("a", 0, 3), call("b", 10, 12))).toBe(5000);
  // In any order: one within another, and one that goes on past it.
  expect(took(call("b", 2, 4), call("a", 0, 10), call("c", 8, 15))).toBe(
    15_000,
  );
  expect(took(call("plan", 0, 100), asked, call("a", 100, 101))).toBe(1000);
  expect(took(call("a", 0))).toBe(0);
});

test("finds the name of the picture that a call is about", () => {
  const path = "/home/workspace/images/robin.png";
  expect(pictureOf({ id: "1", kind: "read", locations: [{ path }] })).toBe(
    "robin.png",
  );
  expect(
    pictureOf({
      id: "2",
      input: { action: "get", filename: "wren.webp", save_dir: "/tmp/a.b" },
    }),
  ).toBe("wren.webp");
  expect(pictureOf({ id: "3", input: "draw a robin.png" })).toBeUndefined();
  expect(
    pictureOf({ id: "4", locations: [{ path: "notes.md" }] }),
  ).toBeUndefined();
});
