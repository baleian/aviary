import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { pace, paced } from "./paced.ts";

beforeEach(() => {
  vi.useFakeTimers();
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

test("takes all that was told with a frame, and not again for a while", () => {
  const changed = vi.fn();
  const { told } = paced(changed);
  for (let piece = 0; piece < 100; piece++) told();
  expect(changed).not.toHaveBeenCalled();
  // The next frame takes them all at once.
  vi.advanceTimersToNextFrame();
  expect(changed).toHaveBeenCalledTimes(1);

  // What is told next waits until the pace allows, and then for a frame.
  told();
  vi.advanceTimersToNextFrame();
  expect(changed).toHaveBeenCalledTimes(1);
  vi.advanceTimersByTime(pace.ms);
  vi.advanceTimersToNextFrame();
  expect(changed).toHaveBeenCalledTimes(2);

  // Nothing is taken when nothing was told.
  vi.advanceTimersByTime(1000);
  expect(changed).toHaveBeenCalledTimes(2);
});

test("takes what was told in a while where no frame is drawn", () => {
  // A window that is not shown draws no frames.
  vi.stubGlobal("requestAnimationFrame", () => 1);
  const changed = vi.fn();
  const { told } = paced(changed);
  told();
  vi.advanceTimersByTime(pace.unseen - 1);
  expect(changed).not.toHaveBeenCalled();
  vi.advanceTimersByTime(1);
  expect(changed).toHaveBeenCalledTimes(1);
});

test("takes nothing once it is stopped", () => {
  const changed = vi.fn();
  const { told, stop } = paced(changed);
  told();
  stop();
  vi.advanceTimersByTime(1000);
  expect(changed).not.toHaveBeenCalled();
});
