// @vitest-environment node
import { expect, test } from "vitest";
import type { Agent, Session } from "../../client/api.ts";
import { ago, counted, happened, stateOf } from "./counts.ts";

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

test("tells how a session is, with whose answer it waits for", () => {
  const waiting = session("a", 1, { state: "running", waiting: true });
  expect(stateOf(waiting, true)).toBe("needs");
  expect(stateOf(waiting, false)).toBe("waits");
  expect(stateOf(session("a", 1, { state: "running" }), true)).toBe("running");
  expect(stateOf(session("a", 1, { state: "queued" }), true)).toBe("queued");
  expect(stateOf(session("a", 1, { state: "failed" }), true)).toBe("failed");
  expect(stateOf(session("a", 1), true)).toBe("idle");
  expect(
    stateOf(session("a", 1, { state: "running" }, { ended_at: at(0) }), true),
  ).toBe("ended");
});

test("counts what goes on with each agent, those that need the person first", () => {
  const sessions = [
    session("quiet", 2),
    session("busy", 0, { state: "running" }),
    session("busy", 1, { state: "queued" }),
    session("asks", 3, { state: "running", waiting: true }),
    session("asks", 4, { state: "running", waiting: true }),
    // Ended today, and before.
    session("quiet", 5, {}, { ended_at: at(1) }),
    session("quiet", 50, {}, { ended_at: at(40) }),
    // Of an agent that is gone.
    session("deleted", 1, { state: "running" }),
  ];
  const rows = counted(
    [agent("quiet", 4), agent("busy", 2), agent("asks", 3), agent("none")],
    sessions,
    // The person acts in one of the two that wait.
    (session) => session.id !== "asks-4",
    now,
  );
  expect(rows.map((row) => row.agent.id)).toEqual([
    "asks",
    "busy",
    "quiet",
    "none",
  ]);
  expect(rows[0]).toMatchObject({
    needs: 1,
    waits: 1,
    idle: 0,
    unseen: 1,
    active: at(3),
  });
  expect(rows[1]).toMatchObject({ running: 1, queued: 1, idle: 0 });
  // An open session outside the loaded pages has no known state.
  expect(rows[2]).toMatchObject({
    idle: 1,
    unseen: 3,
    ended: 1,
    active: at(2),
  });
  expect(rows[3]).toMatchObject({ idle: 0, ended: 0 });
  expect(rows[3]!.active).toBeUndefined();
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

test("keeps failed turns separate from idle sessions and unseen sessions", () => {
  const rows = counted(
    [agent("a", 4)],
    [session("a", 1, { state: "failed" }), session("a", 2)],
    () => true,
    now,
  );
  expect(rows[0]).toMatchObject({ failed: 1, idle: 1, unseen: 2 });
});

test("counts turns and reported tokens across open and ended sessions, even if their order changes", () => {
  const [a, b] = counted(
    [agent("a", 2), agent("b", 1)],
    [
      session("a", 2, { seq: 4 }, { usage: { total_tokens: 250 } }),
      session("b", 1),
      session(
        "a",
        4,
        { seq: 2 },
        { ended_at: at(3), usage: { total_tokens: 80 } },
      ),
      session("a", 1, { seq: 3, state: "running" }),
    ],
    () => true,
    now,
  );
  expect(a!.sessions.map((s) => s.state)).toEqual(["running", "idle", "ended"]);
  expect(a).toMatchObject({ turns: 9, tokens: 330 });
  expect(b!.tokens).toBeUndefined();
});
