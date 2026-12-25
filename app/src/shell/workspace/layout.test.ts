// @vitest-environment node
import { expect, test } from "vitest";
import {
  after,
  arranged,
  beside,
  closed,
  fitted,
  type Layout,
  pathOf,
  placed,
  putBack,
  type Side,
  under,
  whereIs,
  written,
} from "./layout.ts";

const panels = ["chat", "session", "terminal", "files", "changes"];
const read = (text: string) => arranged(text, panels, "chat");

test("reads an arrangement of the panels that there are", () => {
  for (const text of [
    "chat|session",
    "chat,terminal|session",
    // A row in a column is in parentheses.
    "chat,(terminal|changes)|session,files",
    "(chat|session),terminal",
  ]) {
    expect(written(read(text))).toBe(text);
  }
  // A column in a column is one.
  expect(written(read("chat,(terminal,files)"))).toBe("chat,terminal,files");
  // What is not a panel, or is there twice, is left out, and the main
  // panel is never missing.
  expect(written(read("session,widgets|session||"))).toBe("chat|session");
  expect(written(read("terminal,files"))).toBe("chat|terminal,files");
  expect(written(read("((session"))).toBe("chat|session");
  expect(written(read(""))).toBe("chat");
});

test("closes and moves panels", () => {
  const layout = read("chat|session");
  expect(written(closed(layout, "session"))).toBe("chat");
  expect(written(under(layout, "session", "chat"))).toBe("chat,session");
  expect(written(beside(under(layout, "session", "chat"), "session"))).toBe(
    "chat|session",
  );
  // Next after the part of a row that the other is in.
  expect(written(after(layout, "terminal", "chat"))).toBe(
    "chat|terminal|session",
  );
  expect(written(after(read("chat,files|session"), "terminal", "chat"))).toBe(
    "chat,files|terminal|session",
  );
  // A panel that opens goes where it is put.
  expect(written(beside(closed(layout, "session"), "terminal"))).toBe(
    "chat|terminal",
  );
  expect(written(under(read("chat,terminal|session"), "session", "chat"))).toBe(
    "chat,session,terminal",
  );
  // What is left of a split with one panel is that panel.
  expect(written(closed(read("chat,terminal|session,files"), "files"))).toBe(
    "chat,terminal|session",
  );
  expect(written(closed(read("chat,(terminal|files)"), "files"))).toBe(
    "chat,terminal",
  );
});

test("puts a panel beside a panel, between parts, or at an edge", () => {
  const layout = read("chat,terminal|session,files");
  const at = (name: string) => pathOf(layout, name)!;
  const put = (name: string, path: number[], side: Side) =>
    written(placed(layout, name, path, side));
  // Beside a panel: in its split if that runs the same way, and else in a
  // new one with it.
  expect(put("files", at("chat"), "right")).toBe(
    "(chat|files),terminal|session",
  );
  expect(put("files", at("chat"), "top")).toBe("files,chat,terminal|session");
  expect(put("files", at("terminal"), "left")).toBe(
    "chat,(files|terminal)|session",
  );
  expect(put("session", at("files"), "bottom")).toBe(
    "chat,terminal|files,session",
  );
  // The main panel moves too.
  expect(put("chat", at("session"), "right")).toBe(
    "terminal|(session|chat),files",
  );
  // Between parts: after the one before the gap.
  expect(put("files", [0], "right")).toBe("chat,terminal|files|session");
  expect(put("session", at("chat"), "bottom")).toBe(
    "chat,session,terminal|files",
  );
  // At an edge: beside all the others.
  expect(put("files", [], "left")).toBe("files|chat,terminal|session");
  expect(put("files", [], "bottom")).toBe("(chat,terminal|session),files");
  expect(put("terminal", [], "top")).toBe("terminal,(chat|session,files)");
  // Where it is already, it stays.
  expect(put("session", at("session"), "top")).toBe(written(layout));
  expect(put("files", [9], "left")).toBe(written(layout));
});

test("puts a panel that was closed back beside what it was beside", () => {
  const layout = read("chat,(terminal|changes)|session,files");
  expect(whereIs(layout, "files")).toBe("bottom session");
  expect(whereIs(layout, "terminal")).toBe("left changes");
  expect(whereIs(layout, "changes")).toBe("right terminal");
  expect(whereIs(layout, "session")).toBe("top files");
  for (const name of ["files", "terminal", "changes", "session"]) {
    const back = putBack(closed(layout, name), name, whereIs(layout, name));
    expect(written(back!)).toBe(written(layout));
  }
  // Beside all of what it was beside.
  const under = read("(chat|session),terminal");
  expect(whereIs(under, "terminal")).toBe("bottom chat session");
  expect(
    written(
      putBack(closed(under, "terminal"), "terminal", "bottom chat session")!,
    ),
  ).toBe("(chat|session),terminal");
  // What an older app kept: the panel that it was under.
  expect(written(putBack(read("chat|session"), "files", "session")!)).toBe(
    "chat|session,files",
  );
  // None of them is there.
  expect(putBack(read("chat"), "files", "bottom session")).toBeUndefined();
  expect(putBack(read("chat"), "files", "")).toBeUndefined();
});

// How small a part gets, as the workspace has it.
const least = (part: Layout, row: boolean): number =>
  typeof part === "string"
    ? row
      ? part === "chat"
        ? 520
        : 280
      : 120
    : part.row === row
      ? part.parts.reduce((sum, one) => sum + least(one, row), 0) +
        8 * (part.parts.length - 1)
      : Math.max(...part.parts.map((one) => least(one, row)));

test("sizes the parts as the panels in them were, and one that comes among them as it asks", () => {
  const was = {
    chat: { left: 0, top: 0, width: 1220, height: 1000 },
    session: { left: 1228, top: 0, width: 372, height: 600 },
    files: { left: 1228, top: 608, width: 372, height: 392 },
  };
  const fit = (layout: string, name: string, shares?: string) =>
    fitted(read(layout), 1600, 1000, {
      was,
      moved: { name, wants: (row) => (row ? 640 : 320), shares },
      least,
      main: "chat",
      gap: 8,
    });
  // A panel that shares the room of another takes half of it.
  expect(fit("chat|session,terminal,files", "terminal", "session")).toEqual({
    "w:chat": 1220,
    "w:session+terminal+files": 372,
    "h:session": 296,
    "h:terminal": 296,
    "h:files": 392,
  });
  // One between parts pushes them aside: the main panel gives way first,
  // and the others alike where it is not there.
  expect(fit("chat|terminal|session,files", "terminal")).toEqual({
    "w:chat": 572,
    "w:terminal": 640,
    "w:session+files": 372,
    "h:session": 600,
    "h:files": 392,
  });
  expect(fit("chat|session,terminal,files", "terminal")).toEqual({
    "w:chat": 1220,
    "w:session+terminal+files": 372,
    "h:session": 402,
    "h:terminal": 320,
    "h:files": 262,
  });
  // The main panel gives way only as far as it may, and then the others.
  expect(
    fitted(read("chat|terminal|session,files"), 1200, 1000, {
      was: {
        chat: { left: 0, top: 0, width: 820, height: 1000 },
        session: { left: 828, top: 0, width: 372, height: 600 },
        files: { left: 828, top: 608, width: 372, height: 392 },
      },
      moved: { name: "terminal", wants: () => 640 },
      least,
      main: "chat",
      gap: 8,
    }),
  ).toEqual({
    "w:chat": 520,
    "w:terminal": 384,
    "w:session+files": 280,
    "h:session": 600,
    "h:files": 392,
  });
});

test("keeps the sizes of the others as a panel moves, which takes along the room that it left", () => {
  const was = {
    chat: { left: 0, top: 0, width: 580, height: 1000 },
    changes: { left: 588, top: 0, width: 632, height: 1000 },
    session: { left: 1228, top: 0, width: 372, height: 1000 },
  };
  const fit = (layout: string, name: string, shares?: string) =>
    fitted(read(layout), 1600, 1000, {
      was,
      moved: { name, wants: () => 320, shares },
      least,
      main: "chat",
      gap: 8,
    });
  // Along its row, whether between the others or on one of them.
  const same = { "w:chat": 580, "w:changes": 632, "w:session": 372 };
  expect(fit("changes|chat|session", "changes", "chat")).toEqual(same);
  expect(fit("chat|session|changes", "session")).toEqual(same);
  // Into a column, with the panel that it shares the room of.
  expect(fit("chat|session,changes", "session", "changes")).toEqual({
    "w:chat": 580,
    "w:session+changes": 1012,
    "h:session": 496,
    "h:changes": 496,
  });
  // Out of the row, where the room goes to the main panel.
  expect(fit("changes,(chat|session)", "changes")).toEqual({
    "h:changes": 320,
    "h:chat+session": 672,
    "w:chat": 1220,
    "w:session": 372,
  });
});
