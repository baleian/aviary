// @vitest-environment node
import { expect, test } from "vitest";
import { targetAt } from "./drop.ts";
import { arranged } from "./layout.ts";

const layout = arranged(
  "chat|session,files",
  ["chat", "session", "files", "terminal"],
  "chat",
);
const boxes = {
  chat: { left: 0, top: 0, width: 1220, height: 1000 },
  session: { left: 1228, top: 0, width: 372, height: 600 },
  files: { left: 1228, top: 608, width: 372, height: 392 },
};
const at = (name: string, x: number, y: number) =>
  targetAt(layout, boxes, name, x, y);

test("drops a panel at an edge of the workspace, beside all the others", () => {
  expect(at("files", 6, 500)).toEqual({ at: [], side: "left" });
  // Past the edge, in the margin of the window.
  expect(at("chat", 800, 1004)).toEqual({ at: [], side: "bottom" });
  // Not farther.
  expect(at("files", -20, 500)).toBeUndefined();
});

test("drops a panel between parts, which it pushes aside", () => {
  expect(at("files", 1214, 500)).toEqual({ at: [0], side: "right" });
  expect(at("chat", 1400, 610)).toEqual({
    at: [1, 0],
    side: "bottom",
  });
});

test("drops a panel on another, whose room it shares at the side nearest", () => {
  expect(at("files", 1000, 500)).toEqual({
    at: [0],
    side: "right",
    shares: "chat",
  });
  expect(at("chat", 1400, 900)).toEqual({
    at: [1, 1],
    side: "bottom",
    shares: "files",
  });
});

test("drops a panel nowhere where it would stay as it is", () => {
  // On itself.
  expect(at("files", 1400, 800)).toBeUndefined();
  // Where it is already.
  expect(at("session", 1400, 650)).toBeUndefined();
  expect(at("session", 1400, 604)).toBeUndefined();
  expect(at("chat", 4, 500)).toBeUndefined();
  // Out of its column, at the edge beside it.
  expect(at("session", 1590, 300)).toEqual({ at: [], side: "right" });
});

test("lets a member leave a group at the edge where the group already sits", () => {
  const group = "session~files";
  const view = { row: true, parts: ["chat", group] };
  const seen = {
    chat: boxes.chat,
    [group]: { ...boxes.session, height: 1000 },
  };
  expect(targetAt(view, seen, "files", 1590, 300)).toEqual({
    at: [],
    side: "right",
  });
  expect(targetAt(view, seen, group, 1590, 300)).toBeUndefined();
});
