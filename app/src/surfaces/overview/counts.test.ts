// @vitest-environment node
import { expect, test } from "vitest";
import type { Agent, Session, SessionCounts } from "../../client/api.ts";
import { periodStart, tokenDetails } from "../agents/workload.ts";
import {
  activityLabel,
  ago,
  asks,
  asksTo,
  counted,
  happened,
  stateOf,
} from "./counts.ts";

const now = new Date("2026-12-09T12:00:00");
const at = (hours: number) =>
  new Date(now.getTime() - hours * 3_600_000).toISOString();

const agent = (id: string, open = 0): Agent => ({
  id,
  space: "default",
  name: id,
  harness: "codex",
  provider: "p",
  model: "m",
  ...(open > 0 && { open_sessions: open }),
  created_at: at(100),
  updated_at: at(100),
});

// A session of the agent that was active so many hours ago, with its
// newest turn in the state.
const session = (
  of: string,
  hours: number,
  turn: Partial<NonNullable<Session["last_turn"]>> = {},
  more: Partial<Session> = {},
): Session => ({
  id: `${of}-${hours}`,
  agent_id: of,
  created_at: at(hours),
  active_at: at(hours),
  last_turn: {
    id: "t",
    seq: 1,
    state: "completed",
    created_at: at(hours),
    ended_at: at(hours),
    ...turn,
  },
  ...more,
});

test("tells what a session asks in a few words, and in a sentence with the command", () => {
  const told = (waiting_for?: Session["waiting_for"]) => {
    const waits = session("a", 1, {}, { waiting_for });
    return [asks(waits), asksTo(waits)];
  };
  const run = {
    kind: "approval",
    tool_kind: "execute",
    title: "git push origin HEAD",
  } as const;
  expect(told(run)).toEqual([
    "Run git push origin HEAD",
    "Asks to run git push origin HEAD",
  ]);
  expect(told({ ...run, description: "Push the branch" })).toEqual([
    "Push the branch",
    "Asks to run git push origin HEAD",
  ]);
  expect(told({ ...run, title: "make\nmake install" })).toEqual([
    "Run make …",
    "Asks to run make …",
  ]);
  expect(
    told({
      ...run,
      tool_kind: "edit",
      title: "Edit /home/workspace/docs/notes.md",
    }),
  ).toEqual(["Edit docs/notes.md", "Asks to edit docs/notes.md"]);
  expect(
    told({ ...run, tool_kind: "other", title: "slack: post_message" }),
  ).toEqual(["slack: post_message", "Asks to use slack: post_message"]);
  expect(told({ kind: "surface" })).toEqual([
    "Asks with a form",
    "Asks with a form",
  ]);
  // An older release does not tell, or did not as it saved the request.
  expect(told({ kind: "approval" })).toEqual([undefined, undefined]);
  expect(told()).toEqual([undefined, undefined]);
});

test("tells how a session is, with whose answer it waits for", () => {
  const waiting = session("a", 1, { state: "running", waiting: true });
  expect(stateOf(waiting, true)).toBe("needs");
  expect(stateOf(waiting, false)).toBe("waits");
  expect(stateOf(session("a", 1, { state: "running" }), true)).toBe("running");
  expect(stateOf(session("a", 1, { state: "queued" }), true)).toBe("queued");
  expect(stateOf(session("a", 1, { state: "failed" }), true)).toBe("failed");
  expect(stateOf(session("a", 1), true)).toBe("idle");
  // What goes on beside the turns counts once no turn has more to say.
  const beside = { background: { running: 1 } };
  expect(stateOf(session("a", 1, {}, beside), true)).toBe("background");
  expect(
    stateOf(session("a", 1, {}, { background: { responding: true } }), true),
  ).toBe("background");
  expect(stateOf(session("a", 1, { state: "failed" }, beside), true)).toBe(
    "failed",
  );
  expect(
    stateOf(session("a", 1, { state: "running" }, { ended_at: at(0) }), true),
  ).toBe("ended");
});

const stats: SessionCounts = {
  open: 84,
  running: 1,
  queued: 0,
  failed: 1,
  waiting: 0,
  needs_response: 0,
  background: 0,
  idle: 82,
  period: {
    requests: 102,
    distinct_sessions: 90,
    ended_sessions: 8,
    failed_requests: 4,
    waiting_requests: 0,
    reported_requests: 5,
    usage: { total_tokens: 500 },
  },
};

test("orders by live status across the space, independent of the recent sessions", () => {
  const rows = counted(
    [agent("busy"), agent("asks"), agent("missing")],
    new Map([
      ["busy", stats],
      [
        "asks",
        {
          ...stats,
          needs_response: 1,
          waiting: 2,
          running: 0,
          background: 3,
          idle: 78,
        },
      ],
    ]),
    [
      { ...session("busy", 0), status: "idle", needs_response: false },
      { ...session("deleted", 1), status: "idle", needs_response: false },
    ],
  );
  expect(rows.map((row) => row.agent.id)).toEqual(["asks", "busy", "missing"]);
  expect(activityLabel(rows[0]!.stats!)).toBe(
    "Needs you · 1 waiting · 1 failed · 3 in background",
  );
  expect(rows[0]!.sessions).toHaveLength(0);
  expect(rows[1]!.sessions).toHaveLength(1);
  expect(rows[1]!.stats?.period.requests).toBe(102);
  expect(rows[2]!.stats).toBeUndefined();
});

test("tells what happened last in each session, the newest first", () => {
  const told = happened(
    [
      session("a", 5, { ended_at: at(4) }),
      session("a", 3, { state: "running" }),
      session("a", 9, {}, { ended_at: at(1) }),
      session("a", 6, { state: "failed", ended_at: at(2) }),
    ],
    () => true,
  );
  expect(told.map(({ state, at }) => [state, at])).toEqual([
    ["ended", at(1)],
    ["failed", at(2)],
    ["running", at(3)],
    ["idle", at(4)],
  ]);
  expect(told.map((one) => one.plain)).toEqual([false, false, false, true]);
});

test("says briefly how long ago a time was", () => {
  expect(ago(at(0), now)).toBe("now");
  expect(ago(at(0.5), now)).toBe("30m");
  expect(ago(at(3), now)).toBe("3h");
  expect(ago(at(50), now)).toBe("2d");
});

test("begins each period at local midnight, including today", () => {
  expect(periodStart("today", now)).toBe(new Date(2026, 11, 9).toISOString());
  expect(periodStart("week", now)).toBe(new Date(2026, 11, 3).toISOString());
  expect(periodStart("month", now)).toBe(new Date(2026, 10, 10).toISOString());
});

test("distinguishes missing, partial and zero token usage", () => {
  expect(tokenDetails(undefined)).toBeUndefined();
  expect(tokenDetails(stats.period)).toBe(
    "500 tokens, reported for 5 of 102 requests",
  );
  expect(tokenDetails({ ...stats.period, usage: undefined })).toBe(
    "No token usage reported",
  );
  expect(tokenDetails({ ...stats.period, usage: { total_tokens: 0 } })).toBe(
    "0 tokens, reported for 5 of 102 requests",
  );
});
