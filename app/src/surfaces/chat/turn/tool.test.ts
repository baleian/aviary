import { expect, test } from "vitest";
import {
  type Call,
  about,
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
  // Tools of no known kind are told together.
  expect(summed([...did(undefined, "a"), ...did("other", "b")])).toBe(
    "Used tools 2 times",
  );
  expect(summed([])).toBe("");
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
