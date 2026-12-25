import { expect, test } from "vitest";
import { perches } from "./perches.ts";

const widths = [300, 358, 600, 900, 1270, 1900];

test("has a bird for each agent, or says how many more there are", () => {
  for (const width of widths)
    for (const [needing, others] of [
      [0, 1],
      [1, 0],
      [2, 26],
      [9, 40],
    ] as const) {
      const { birds, more } = perches(needing, others, width);
      expect(birds.length + more).toBe(needing + others);
      expect(birds.length).toBeGreaterThan(0);
    }
  // All of a few are there.
  expect(perches(1, 3, 1270).more).toBe(0);
});

test("stands them in a row, on the wire and not in each other", () => {
  for (const width of widths) {
    const { birds } = perches(2, 26, width);
    const places = birds.map(({ at, size }) => ({ x: at * width, size }));
    for (const [nth, { x, size }] of places.entries()) {
      expect(x - size / 2).toBeGreaterThanOrEqual(-1);
      expect(x + size / 2).toBeLessThanOrEqual(width + 1);
      const last = places[nth - 1];
      if (last) expect(x - last.x).toBeGreaterThan(size * 0.9);
    }
  }
});

test("names those that need the person, as many as leave room for the others", () => {
  const named = (needing: number, width: number) =>
    perches(needing, 10, width).birds.filter((bird) => bird.named).length;
  expect(named(2, 1270)).toBe(2);
  expect(named(9, 1270)).toBe(4);
  expect(named(2, 358)).toBe(1);
  expect(named(0, 1270)).toBe(0);
  // Nothing stands on a wire that is not laid out yet.
  expect(perches(2, 10, 0).birds).toEqual([]);
});
