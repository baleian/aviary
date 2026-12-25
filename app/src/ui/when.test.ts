// @vitest-environment node
import { expect, test } from "vitest";
import { amount, lasted } from "./when.ts";

test("writes how long something took in two units", () => {
  const from = "2026-01-01T00:00:00Z";
  expect(
    [
      "00:00:00",
      "00:00:48",
      "00:01:12",
      "00:59:59",
      "01:00:00",
      "15:05:09",
    ].map((at) => lasted(from, `2026-01-01T${at}Z`)),
  ).toEqual(["<1s", "48s", "1m 12s", "59m 59s", "1h 0m", "15h 5m"]);
});

test("writes a number of tokens in a few characters", () => {
  expect(
    [
      920, 1000, 18_400, 258_000, 999_949, 999_950, 1_240_000, 43_489_300_000,
    ].map(amount),
  ).toEqual(["920", "1k", "18.4k", "258k", "999.9k", "1M", "1.2M", "43.5B"]);
});
