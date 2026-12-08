// @vitest-environment node
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { exampleFetch } from "../example/fetch.ts";
import { accessToken } from "../example/provider.ts";
import { sessions } from "../example/sessions.ts";
import { Api, ApiError } from "./api.ts";
import { again, follow } from "./events.ts";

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

test("opens a stream again that was lost, later and later", async () => {
  vi.useFakeTimers();
  again.ms = 1000;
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
  // Twice as long after each failure.
  expect(tried.slice(1).map((at, index) => at - tried[index]!)).toEqual([
    2000, 4000, 8000,
  ]);
  expect(opened).toHaveBeenCalledTimes(1);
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
  const events = await api.spaceEvents("default", aborter.signal);
  const session = sessions.find((other) => other.title === "Fizz buzz in Go")!;
  await api.retitle(session.id, "Fizz buzz in Rust");
  expect((await events.next()).value).toEqual({
    type: "session",
    session: { ...session, title: "Fizz buzz in Rust" },
  });
  await api.retitle(session.id, "Fizz buzz in Go");
  aborter.abort();
  await expect(
    api.spaceEvents("nowhere", new AbortController().signal),
  ).rejects.toMatchObject({ status: 404 });
});
