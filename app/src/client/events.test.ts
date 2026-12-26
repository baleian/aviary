// @vitest-environment node
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { say } from "../example/a2a.ts";
import { inUse } from "../example/events.ts";
import { exampleFetch } from "../example/fetch.ts";
import { accessToken } from "../example/provider.ts";
import { sessions } from "../example/sessions.ts";
import { Api, ApiError, type SessionEvent } from "./api.ts";
import { again, follow } from "./events.ts";
import { view } from "./sight.ts";

beforeEach(() => void (again.ms = 1));
afterEach(() => void (again.ms = 1000));

// A stream that tells the events and ends.
async function* telling<T>(...events: T[]) {
  yield* events;
}

test("follows a stream of events, and opens the next when one has ended", async () => {
  const aborter = new AbortController();
  const told: string[] = [];
  let streams = 0;
  await follow(
    async () => {
      streams++;
      // The third stream stays open until the follower stops.
      if (streams === 3) aborter.abort();
      return telling(`${streams}a`, `${streams}b`);
    },
    {
      opened: () => told.push("opened"),
      told: (event) => told.push(event),
      signal: aborter.signal,
    },
  );
  expect(told).toEqual([
    "opened",
    "1a",
    "1b",
    "opened",
    "2a",
    "2b",
    "opened",
    "3a",
    "3b",
  ]);
});

test("opens a stream again that was lost, later and later, and not when others do", async () => {
  vi.useFakeTimers();
  again.ms = 1000;
  const chance = vi.spyOn(Math, "random");
  chance.mockReturnValueOnce(0.5).mockReturnValueOnce(0).mockReturnValueOnce(1);
  const aborter = new AbortController();
  const tried: number[] = [];
  const opened = vi.fn();
  void follow(
    async () => {
      tried.push(Date.now());
      if (tried.length < 4) throw new TypeError("fetch failed");
      return telling("back");
    },
    { opened, told: () => aborter.abort(), signal: aborter.signal },
  );
  await vi.advanceTimersByTimeAsync(60_000);
  vi.useRealTimers();
  chance.mockRestore();
  // Twice as long after each failure, 2, 4 and 8 seconds, give or take half.
  expect(tried.slice(1).map((at, index) => at - tried[index]!)).toEqual([
    2000, 2000, 12_000,
  ]);
  expect(opened).toHaveBeenCalledTimes(1);
});

test("holds no stream while nobody sees the window", async () => {
  const aborter = new AbortController();
  const signals: AbortSignal[] = [];
  const opened = vi.fn();
  void follow(
    async (signal) => {
      signals.push(signal);
      // A stream that stays open until it is let go.
      return (async function* () {
        yield "open";
        await new Promise((_, lost) =>
          signal.addEventListener("abort", () => lost(signal.reason)),
        );
      })();
    },
    { opened, told: () => {}, signal: aborter.signal },
  );
  await vi.waitFor(() => expect(opened).toHaveBeenCalledTimes(1));
  view.set(false);
  expect(signals[0]!.aborted).toBe(true);
  await new Promise((resolve) => setTimeout(resolve, 20));
  expect(signals).toHaveLength(1);
  view.set(true);
  await vi.waitFor(() => expect(opened).toHaveBeenCalledTimes(2));
  aborter.abort();
  expect(signals[1]!.aborted).toBe(true);
});

test("follows no stream that the server refuses", async () => {
  const open = vi.fn(async () => {
    throw new ApiError(404, "not_found", "no such space");
  });
  await follow(open, {
    opened: () => {},
    told: () => {},
    signal: new AbortController().signal,
  });
  expect(open).toHaveBeenCalledTimes(1);
});

test("tells what changes in a space", async () => {
  const send: typeof fetch = (input, init) => {
    const headers = new Headers(init?.headers);
    headers.set("authorization", `Bearer ${accessToken}`);
    return exampleFetch(input, { ...init, headers });
  };
  const api = new Api("http://example.invalid", send);
  const aborter = new AbortController();
  const events = await api.spaceEvents("payments", aborter.signal);
  const made = await api.registerProvider({
    space: "payments",
    name: "nearby",
    url: "http://localhost:9000/v1",
  });
  expect((await events.next()).value).toEqual({ type: "provider" });
  await api.deleteProvider(made.id);
  expect((await events.next()).value).toEqual({
    type: "deleted",
    kind: "provider",
    id: made.id,
  });
  // A session as it is now.
  const session = sessions.find((other) => other.title === "Fizz buzz in Go")!;
  const changes = await api.spaceEvents("default", aborter.signal);
  await api.retitle(session.id, "Fizz buzz in Rust");
  expect((await changes.next()).value).toEqual({
    type: "session",
    session: { ...session, title: "Fizz buzz in Rust" },
  });
  await api.retitle(session.id, "Fizz buzz in Go");
  aborter.abort();
  await expect(
    api.spaceEvents("nowhere", new AbortController().signal),
  ).rejects.toMatchObject({ status: 404 });
});

test("tells what happens in a session: the turns that are queued, how its sandbox is readied and how much of it is in use, how full its context is", async () => {
  const send: typeof fetch = (input, init) => {
    const headers = new Headers(init?.headers);
    headers.set("authorization", `Bearer ${accessToken}`);
    return exampleFetch(input, { ...init, headers });
  };
  const api = new Api("http://example.invalid", send);
  const aborter = new AbortController();
  const session = sessions.find((other) => other.title === "Fizz buzz in Go")!;
  const events = await api.sessionEvents(session.id, undefined, aborter.signal);
  // The session as it is, first.
  expect((await events.next()).value).toEqual({ type: "session", session });
  // Then what goes on beside its turns.
  expect((await events.next()).value).toMatchObject({
    type: "background",
    background: { work: [], approvals: [] },
  });
  const by = { issuer: "idp", subject: "jiwoo", name: "Jiwoo Han" };
  const turn = say(session.id, "And in Rust?", by);
  const told: SessionEvent[] = [];
  for await (const event of events) {
    // The session is told again as it changes.
    if (event.type !== "session") told.push(event);
    if (event.type === "context") break;
  }
  aborter.abort();
  expect(told).toEqual([
    { type: "task", id: told[0]!.id, task: turn.id, seq: turn.seq, sender: by },
    { type: "sandbox", id: told[1]!.id, task: turn.id, state: "waking" },
    { type: "sandbox", id: told[2]!.id, task: turn.id, state: "ready" },
    { type: "resources", id: told[3]!.id, resources: inUse },
    {
      type: "context",
      id: told[4]!.id,
      context: { used: 18_400 + 1_260 * turn.seq, size: 200_000 },
    },
  ]);
  // Each has an ID, from which a later stream goes on.
  expect(new Set(told.map((event) => event.id)).size).toBe(5);
  await expect(
    api.sessionEvents("no-session", undefined, new AbortController().signal),
  ).rejects.toMatchObject({ status: 404 });
});
