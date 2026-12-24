import { expect, test } from "vitest";
import {
  type Call,
  about,
  givenIn,
  inShort,
  pictureOf,
  summed,
  tenseOf,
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
  expect(told("pending")).toBe("Edit a.go");
  expect(told("in_progress")).toBe("Editing a.go");
  expect(told("completed")).toBe("Edited a.go");
  expect(told("failed")).toBe("Edited a.go");
  // Nothing goes on in a turn that is over.
  expect(told("in_progress", true)).toBe("Edit a.go");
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
