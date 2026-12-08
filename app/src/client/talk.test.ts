// @vitest-environment node
import { afterEach, expect, test, vi } from "vitest";
import { pacing } from "../example/a2a.ts";
import { exampleFetch } from "../example/fetch.ts";
import { accessToken } from "../example/provider.ts";
import { sessions, turns } from "../example/sessions.ts";
import { A2A } from "./a2a.ts";
import { Talk } from "./talk.ts";
import { after, ended } from "./turn.ts";
import type { Turn } from "./api.ts";

const server = "http://example.invalid";

// The example installation, with the token of its person.
const send: typeof fetch = (input, init) => {
  const headers = new Headers(init?.headers);
  headers.set("authorization", `Bearer ${accessToken}`);
  return exampleFetch(input, { ...init, headers });
};

// A session of the example installation, and the agent that it is with.
const session = sessions.find((other) => other.title === "Fizz buzz in Go")!;

afterEach(() => void (pacing.ms = 0));

// Follows a talk, and keeps how the session's turns were after each change.
function following() {
  const read = vi.fn(async () => {});
  const talk = new Talk(new A2A(server, send), read);
  const seen: (readonly Turn[])[] = [];
  talk.subscribe(() => seen.push(talk.turns(session.id)));
  return { talk, read, seen };
}

test("a turn is what its events have told so far", () => {
  let turn: Turn = {
    id: "a-turn",
    seq: 1,
    state: "queued",
    created_at: "2026-12-01T09:00:01Z",
    message: { messageId: "m", role: "ROLE_USER", parts: [{ text: "Hi" }] },
  };
  const tell = (type: string, data: Record<string, unknown> = {}) =>
    (turn = after(turn, { type, data }, "2026-12-01T09:00:05Z"));
  tell("turn.started");
  expect(turn).toMatchObject({
    state: "running",
    started_at: "2026-12-01T09:00:05Z",
  });
  tell("thought.delta", { text: "The build", begins: true });
  tell("thought.delta", { text: " first." });
  tell("tool.call", {
    id: "t1",
    title: "rm -r build",
    kind: "execute",
    status: "pending",
  });
  tell("tool.update", { id: "t1", status: "completed" });
  tell("message.delta", { text: "Do", begins: true });
  tell("message.delta", { text: "ne." });
  // A piece that begins an item does not continue the one before.
  tell("message.delta", { text: "And more.", begins: true });
  expect(turn.items).toEqual([
    { type: "thought", text: "The build first." },
    {
      type: "tool_call",
      id: "t1",
      title: "rm -r build",
      kind: "execute",
      status: "completed",
    },
    { type: "message", text: "Done." },
    { type: "message", text: "And more." },
  ]);
  tell("approval.requested", { id: 1 });
  expect(turn.waiting).toBe(true);
  tell("approval.resolved", { id: 1 });
  expect(ended(turn)).toBe(false);
  tell("turn.completed", {
    stop_reason: "end_turn",
    usage: { total_tokens: 18 },
  });
  expect(turn).toMatchObject({
    state: "completed",
    waiting: false,
    ended_at: "2026-12-01T09:00:05Z",
    stop_reason: "end_turn",
    usage: { total_tokens: 18 },
  });
  expect(ended(turn)).toBe(true);
  // The log lost the turn's events: they come again.
  tell("turn.rewound");
  expect(turn.items).toEqual([]);
  expect(
    after(
      turn,
      {
        type: "turn.failed",
        data: { reason: "timed_out", message: "too long" },
      },
      "t",
    ),
  ).toMatchObject({
    state: "failed",
    failure: { reason: "timed_out", message: "too long" },
  });
});

test("sends a message to a session, and follows the turn to its end", async () => {
  const { talk, read, seen } = following();
  const before = turns.get(session.id)!.length;
  await talk.send(session.agent_id, session.id, "Say it again.");
  // The server took the message: the turn is the session's next.
  expect(talk.turns(session.id)).toMatchObject([
    { seq: before + 1, message: { parts: [{ text: "Say it again." }] } },
  ]);
  expect(read).toHaveBeenCalledWith(session.id);
  await vi.waitFor(() => expect(talk.turns(session.id)).toEqual([]));
  // Until then the message alone stood for the turn, and then the turn
  // told more and more of itself.
  expect(seen[0]).toMatchObject([{ seq: 0, state: "queued" }]);
  const last = seen.at(-2)![0]!;
  expect(last).toMatchObject({ state: "completed", stop_reason: "end_turn" });
  expect(last.items).toMatchObject([
    { type: "thought", text: "The person wants an answer to what they said." },
    { type: "tool_call", id: "call-1", status: "completed" },
    { type: "message" },
  ]);
  expect(last.items!.at(-1)).toMatchObject({
    text: "You said: “Say it again.”. This is the example installation, so that is all that I do.",
  });
  // What the server recorded was read before the turn was followed no longer.
  expect(read).toHaveBeenCalledTimes(2);
  expect(turns.get(session.id)!.at(-1)).toMatchObject({ state: "completed" });
});

test("stops a turn", async () => {
  pacing.ms = 10;
  const { talk, seen } = following();
  await talk.send(session.agent_id, session.id, "Take your time.");
  const [turn] = talk.turns(session.id);
  await vi.waitFor(() =>
    expect(talk.turns(session.id)[0]!.items?.length).toBeGreaterThan(0),
  );
  await talk.stop(session.agent_id, session.id, turn!.id);
  await vi.waitFor(() => expect(talk.turns(session.id)).toEqual([]));
  expect(seen.at(-2)![0]).toMatchObject({ state: "cancelled" });
});

test("a message waits for the turn before it in its session", async () => {
  pacing.ms = 5;
  const { talk } = following();
  await talk.send(session.agent_id, session.id, "First.");
  await talk.send(session.agent_id, session.id, "Second.");
  await vi.waitFor(() =>
    expect(talk.turns(session.id)).toMatchObject([
      { state: "running", message: { parts: [{ text: "First." }] } },
      { state: "queued", message: { parts: [{ text: "Second." }] } },
    ]),
  );
  await vi.waitFor(() => expect(talk.turns(session.id)).toEqual([]), 5000);
});

test("says that the server did not take a message", async () => {
  const talk = new Talk(
    new A2A(server, async (input, init) =>
      String(input).endsWith("/message:stream")
        ? Response.json(
            {
              error: {
                code: 400,
                status: "FAILED_PRECONDITION",
                message: "the session has ended",
              },
            },
            { status: 400 },
          )
        : send(input, init),
    ),
    async () => {},
  );
  await expect(
    talk.send(session.agent_id, session.id, "Hello?"),
  ).rejects.toThrow();
  expect(talk.turns(session.id)).toEqual([]);
});
