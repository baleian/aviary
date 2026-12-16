// @vitest-environment node
import { expect, test } from "vitest";
import { arranged, written, shown } from "./layout.ts";
import { minimum, panes, responsive, selected } from "./responsive.ts";

const panels = {
  chat: { minWidth: 520, minHeight: 400 },
  session: { minHeight: 220 },
  files: { minHeight: 220 },
  terminal: { minWidth: 320, minHeight: 220 },
  file: { minWidth: 400, minHeight: 300 },
  changes: { minWidth: 380, minHeight: 260 },
};
const least = minimum("chat", panels);
const parse = (value: string) => arranged(value, Object.keys(panels), "chat");

test("keeps the conversation and the browser visible when only the bottom tools need tabs", () => {
  const original = "chat,terminal,file|session,files";
  const layout = parse(original);
  const small = responsive(layout, "chat", 1160, 820, least);
  expect(written(small)).toBe("chat,terminal~file|session,files");
  expect(least(small, false)).toBe(748);
  expect(selected("terminal~file", ["files", "file"])).toBe("file");
  expect(written(responsive(layout, "chat", 1160, 960, least))).toBe(original);
  expect(written(layout)).toBe(original);
});

test("combines excess columns before switching the whole workspace to tabs", () => {
  const layout = parse("chat|changes|session,files");
  expect(written(responsive(layout, "chat", 1024, 800, least))).toBe(
    "chat|changes~session~files",
  );
  expect(written(responsive(layout, "chat", 390, 780, least))).toBe(
    "chat~changes~session~files",
  );
  expect(written(responsive(layout, "chat", 1500, 800, least))).toBe(
    "chat|changes|session,files",
  );
});

test("never loses a panel or leaves an undersized split after moving or shrinking", () => {
  for (const source of [
    "changes|chat|session,files",
    "terminal,(chat|file)|changes,session",
    "chat,terminal,file|session,files",
    "chat|changes|file|terminal|session,files",
    "files,terminal|chat,changes|session",
    "chat,file",
  ]) {
    const layout = parse(source);
    for (const width of [390, 807, 808, 945, 1150, 1600, 2400]) {
      for (const height of [350, 460, 720, 860, 1080]) {
        const view = responsive(layout, "chat", width, height, least);
        expect(panes(view).sort()).toEqual(shown(layout).sort());
        if (typeof view !== "string") {
          expect(least(view, true)).toBeLessThanOrEqual(width);
          if (!view.row) expect(least(view, false)).toBeLessThanOrEqual(height);
        }
      }
    }
  }
});
