import { afterEach, expect, test, vi } from "vitest";
import { view } from "./sight.ts";

const hide = (hidden: boolean) => {
  Object.defineProperty(document, "hidden", {
    value: hidden,
    configurable: true,
  });
  document.dispatchEvent(new Event("visibilitychange"));
};

afterEach(() => hide(false));

test("the window is out of sight while the browser hides it", async () => {
  const { signal } = view;
  expect(signal.aborted).toBe(false);
  hide(true);
  expect(signal.aborted).toBe(true);
  expect(view.signal.aborted).toBe(true);
  const back = vi.fn();
  void view.back().then(back);
  const left = new AbortController();
  const given = view.back(left.signal);
  left.abort();
  await given;
  expect(back).not.toHaveBeenCalled();
  hide(false);
  await vi.waitFor(() => expect(back).toHaveBeenCalled());
  expect(view.signal.aborted).toBe(false);
});
