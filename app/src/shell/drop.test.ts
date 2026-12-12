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
  expect(at("files", 6, 500)).toEqual({
    target: { at: [], side: "left" },
    box: { left: -6, top: 0, width: 4, height: 1000 },
    line: true,
  });
  // Past the edge, in the margin of the window.
  expect(at("chat", 800, 1004)?.target).toEqual({ at: [], side: "bottom" });
  // Not farther.
  expect(at("files", -20, 500)).toBeUndefined();
});

test("drops a panel between parts, which it pushes aside", () => {
  expect(at("files", 1214, 500)).toEqual({
    target: { at: [0], side: "right" },
    box: { left: 1222, top: 0, width: 4, height: 1000 },
    line: true,
  });
  expect(at("chat", 1400, 610)?.target).toEqual({
    at: [1, 0],
    side: "bottom",
  });
});

test("drops a panel on another, whose room it shares at the side nearest", () => {
  expect(at("files", 1000, 500)).toEqual({
    target: { at: [0], side: "right", shares: "chat" },
    box: { left: 610, top: 0, width: 610, height: 1000 },
    line: false,
  });
  expect(at("chat", 1400, 900)?.target).toEqual({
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
  expect(at("session", 1590, 300)?.target).toEqual({ at: [], side: "right" });
});
