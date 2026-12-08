// @vitest-environment node
import { expect, test } from "vitest";
import { after, arranged, beside, closed, under, written } from "./layout.ts";

const panels = ["chat", "session", "terminal"];

test("reads an arrangement of the panels that there are", () => {
  expect(arranged("chat|session", panels, "chat")).toEqual([
    ["chat"],
    ["session"],
  ]);
  expect(arranged("chat,terminal|session", panels, "chat")).toEqual([
    ["chat", "terminal"],
    ["session"],
  ]);
  // What is not a panel, or is there twice, is left out, and the main
  // panel is never missing.
  expect(arranged("session,changes|session||", panels, "chat")).toEqual([
    ["chat"],
    ["session"],
  ]);
  expect(arranged("", panels, "chat")).toEqual([["chat"]]);
});

test("closes and moves panels", () => {
  const layout = arranged("chat|session", panels, "chat");
  expect(written(closed(layout, "session"))).toBe("chat");
  expect(written(under(layout, "session", "chat"))).toBe("chat,session");
  expect(written(beside(under(layout, "session", "chat"), "session"))).toBe(
    "chat|session",
  );
  // Next after the column of another panel.
  expect(written(after(layout, "terminal", "chat"))).toBe(
    "chat|terminal|session",
  );
  // A panel that opens goes where it is put.
  expect(written(beside(closed(layout, "session"), "terminal"))).toBe(
    "chat|terminal",
  );
  expect(
    written(
      under(
        arranged("chat,terminal|session", panels, "chat"),
        "session",
        "chat",
      ),
    ),
  ).toBe("chat,session,terminal");
});
