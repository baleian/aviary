import { expect, test } from "vitest";
import type { SessionCounts } from "../../client/api.ts";
import { moodOf } from "../agents/mood.ts";
import type { Counted } from "./counts.ts";
import { headline } from "./headline.ts";

const stats = (counts: Partial<SessionCounts> = {}): SessionCounts => ({
  open: 0,
  waiting: 0,
  needs_response: 0,
  running: 0,
  queued: 0,
  failed: 0,
  background: 0,
  idle: 0,
  period: {
    requests: 0,
    distinct_sessions: 0,
    ended_sessions: 0,
    failed_requests: 0,
    waiting_requests: 0,
    reported_requests: 0,
  },
  ...counts,
});

const rows = (...all: Partial<SessionCounts>[]) =>
  all.map(
    (counts) => ({ stats: stats(counts), sessions: [] }) as unknown as Counted,
  );

test("says what goes on in a space, that agents need the person before all else", () => {
  const needs = { waiting: 3, needs_response: 3 };
  const works = { running: 1 };
  expect(headline(rows(needs, works, {}))).toBe("One agent needs you.");
  expect(headline(rows(needs, needs, works))).toBe("Two agents need you.");
  expect(headline(rows(works, {}))).toBe("One agent is at work.");
  expect(headline(rows(...Array.from({ length: 13 }, () => works)))).toBe(
    "13 agents are at work.",
  );
  const beside = { background: 2 };
  expect(headline(rows(works, beside))).toBe("One agent is at work.");
  expect(headline(rows(beside, { failed: 1 }))).toBe(
    "One agent works in the background.",
  );
  // One that waits for someone else does not need the person.
  expect(headline(rows({ waiting: 1 }, { failed: 2 }))).toBe(
    "All quiet on the wire.",
  );
  expect(headline([])).toBe("No agents yet");
});

test("has a bird at work, awake or asleep as the sessions of its agent are", () => {
  const now = new Date("2026-12-24T12:00:00Z");
  const mood = (counts: Partial<SessionCounts>) => moodOf(stats(counts), now);
  expect(mood({ running: 1, waiting: 1 })).toBe("busy");
  expect(mood({ waiting: 1 })).toBe("awake");
  expect(mood({ queued: 1 })).toBe("awake");
  expect(mood({ background: 1 })).toBe("awake");
  expect(mood({ last_active_at: "2026-12-24T11:57:00Z" })).toBe("awake");
  expect(mood({ last_active_at: "2026-12-24T11:00:00Z" })).toBe("asleep");
  expect(mood({})).toBe("asleep");
  // It is not said to sleep while that is not known.
  expect(moodOf(undefined, now)).toBe("awake");
});
