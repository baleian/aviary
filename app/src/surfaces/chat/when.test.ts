// @vitest-environment node
import { expect, test } from "vitest";
import { amount } from "./when.ts";

test("writes a number of tokens in a few characters", () => {
  expect(
    [920, 1000, 18_400, 258_000, 999_949, 999_950, 1_240_000].map(amount),
  ).toEqual(["920", "1k", "18.4k", "258k", "999.9k", "1M", "1.2M"]);
});
