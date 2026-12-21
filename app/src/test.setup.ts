import { cleanup } from "@testing-library/react";
import { afterEach, vi } from "vitest";
import { resetExample } from "./example/testing.ts";

afterEach(async () => {
  cleanup();
  vi.unstubAllGlobals();
  await resetExample();
});
