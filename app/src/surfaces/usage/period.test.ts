// @vitest-environment node
import { afterEach, expect, test, vi } from "vitest";
import {
  barName,
  daysSearch,
  endNames,
  type Period,
  periodName,
  startOf,
  windowOf,
} from "./period.ts";

// Node keeps a time zone until it is told of another.
const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
afterEach(() => vi.stubEnv("TZ", zone));

// Local times, wherever the tests run.
const now = new Date(2026, 11, 25, 14, 38, 20, 500);
const local = (time: string) => {
  const at = new Date(time);
  return `${at.getMonth() + 1}/${at.getDate()} ${at.getHours()}:${at.getMinutes()}`;
};

test("shows a period until now in whole parts, but for the last", () => {
  const since = (period: Period) => {
    const { since, until, bucket } = windowOf(period, now);
    expect(until).toBeUndefined();
    return [bucket, local(since)];
  };
  expect(since("30m")).toEqual(["1m", "12/25 14:9"]);
  expect(since("6h")).toEqual(["15m", "12/25 8:45"]);
  expect(since("24h")).toEqual(["1h", "12/24 15:0"]);
  expect(since("7d")).toEqual(["1d", "12/19 0:0"]);
  expect(since("30d")).toEqual(["1d", "11/26 0:0"]);
  // The 25th of December is a Friday, in the week from the 21st.
  expect(since("12w")).toEqual(["1w", "10/5 0:0"]);
});

test("shows a few days by the hour, some by the day, and many by the week", () => {
  const days = (from: string, to: string) => {
    const { since, until, bucket } = windowOf({ from, to }, now);
    return [bucket, local(since), local(until!)];
  };
  expect(days("2026-12-22", "2026-12-22")).toEqual([
    "1h",
    "12/22 0:0",
    "12/23 0:0",
  ]);
  expect(days("2026-12-22", "2026-12-23")[0]).toBe("1h");
  expect(days("2026-12-22", "2026-12-24")[0]).toBe("1d");
  expect(days("2026-10-01", "2026-11-29")[0]).toBe("1d");
  expect(days("2026-10-01", "2026-11-30")[0]).toBe("1w");
});

test("follows the clocks where they change", () => {
  vi.stubEnv("TZ", "America/New_York");
  // The hour from one o'clock came twice.
  const twice = new Date("2026-11-01T06:30:00Z");
  expect(twice.getHours()).toBe(1);
  expect(startOf(twice, "1h").toISOString()).toBe("2026-11-01T06:00:00.000Z");
  expect(startOf(twice, "1h", -1).toISOString()).toBe(
    "2026-11-01T05:00:00.000Z",
  );
  expect(startOf(twice, "1d", 1).toISOString()).toBe(
    "2026-11-02T05:00:00.000Z",
  );
  expect(startOf(twice, "1w").toISOString()).toBe("2026-10-26T04:00:00.000Z");
  // A day of 25 hours is one day still.
  const day = { from: "2026-10-31", to: "2026-11-01" };
  expect(windowOf(day, now).bucket).toBe("1h");
});

test("names a period, what a bar stands for, and the ends of them", () => {
  expect(periodName("24h", now)).toBe("Last 24 hours");
  const plain = (text: string) => text.replace(/[\s\u2009]+/g, " ");
  const named = (from: string, to: string) =>
    plain(periodName({ from, to }, now));
  expect(named("2026-12-22", "2026-12-22")).toBe("Dec 22");
  expect(named("2026-11-28", "2026-12-04")).toBe("Nov 28 – Dec 4");
  expect(named("2025-12-28", "2026-01-03")).toBe("Dec 28, 2025 – Jan 3, 2026");

  const bar = (start: Date, bucket: "1m" | "15m" | "1h" | "1d" | "1w") =>
    plain(barName(start, startOf(start, bucket, 1), bucket, now));
  expect(bar(new Date(2026, 11, 25, 14, 20), "1m")).toBe("Today 14:20");
  expect(bar(new Date(2026, 11, 24, 23, 45), "15m")).toBe(
    "Yesterday 23:45 – 00:00",
  );
  expect(bar(new Date(2026, 11, 25, 14), "1h")).toBe(
    "Today 14:00 – 15:00, so far",
  );
  expect(bar(new Date(2026, 11, 22), "1d")).toBe("Tue, Dec 22");
  expect(bar(new Date(2026, 11, 14), "1w")).toBe("Dec 14 – 20");
  // A week that begins with the period, on a Thursday.
  expect(bar(new Date(2026, 11, 3), "1w")).toBe("Dec 3 – 6");

  const ends = (period: Period) => endNames(windowOf(period, now), now);
  expect(ends("6h")).toEqual(["Today 08:45", "Now"]);
  expect(ends("7d")).toEqual(["Dec 19", "Today"]);
  expect(ends("12w")).toEqual(["Oct 5", "This week"]);
  expect(ends({ from: "2026-12-22", to: "2026-12-22" })).toEqual([
    "00:00",
    "24:00",
  ]);
  expect(ends({ from: "2026-12-22", to: "2026-12-25" })).toEqual([
    "Dec 22",
    "Today",
  ]);
});

test("takes from an address only days that there are, in their order", () => {
  const days = { from: "2026-12-01", to: "2026-12-07" };
  expect(daysSearch(days)).toEqual(days);
  for (const wrong of [
    { from: "2026-12-01" },
    { from: "2026-12-07", to: "2026-12-01" },
    { from: "2026-02-30", to: "2026-03-02" },
    { from: "yesterday", to: "2026-12-07" },
    { from: 20261201, to: 20261207 },
  ])
    expect(daysSearch(wrong)).toEqual({});
});
