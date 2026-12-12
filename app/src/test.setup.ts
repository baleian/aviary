import { cleanup } from "@testing-library/react";
import { afterEach, vi } from "vitest";

// What a test drew is gone before the next, and so are the globals that it
// stood in for.
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});
