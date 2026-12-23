import { cleanup, configure } from "@testing-library/react";
import { afterEach, vi } from "vitest";
import { resetExample } from "./example/testing.ts";

// Parts of the app are read when they first show, such as the renderer of
// surfaces, which takes over a second while the other files run beside.
configure({ asyncUtilTimeout: 5_000 });

afterEach(async () => {
  cleanup();
  vi.unstubAllGlobals();
  await resetExample();
});
