// @vitest-environment node
import { afterEach, expect, test, vi } from "vitest";
import { pacing, say } from "../example/a2a.ts";
import { exampleFetch } from "../example/fetch.ts";
import { accessToken } from "../example/provider.ts";
import { sessions, turns } from "../example/sessions.ts";
import { A2A } from "./a2a.ts";
import { again } from "./events.ts";
import { view } from "./sight.ts";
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

// Someone else who sends to the session, from another client.
const other = {
  issuer: "https://idp.example.invalid",
  subject: "0e7a4c12-5b9d-4f60-8a31-000000000000",
  name: "Jiwoo Han",
};

afterEach(() => {
  again.ms = 1000;
  view.set(true);
});

// Follows a talk that shows the session, and keeps how its turns were after
// each change, the last part of the address of each request, and whether a
// stream was let go. The requests go through by, if it is given.
function following(
  by: (response: Response, asked: string) => unknown = (response) => response,
) {
  const read = vi.fn(async () => {});
  const asked: string[] = [];
  const signals = new Map<string, AbortSignal | null | undefined>();
  const talk = new Talk(
    new A2A(server, async (input, init) => {
      const name = new URL(String(input)).pathname.split("/").at(-1)!;
      if (name !== "agent-card.json") asked.push(name);
      signals.set(name, init?.signal);
      return (await by(await send(input, init), name)) as Response;
    }),
    read,
  );
  const seen: (readonly Turn[])[] = [];
  const show = (id = session.id) =>
    talk.subscribe(id, () => seen.push(talk.turns(id)));
  const letGo = (name: string) => signals.get(name)?.aborted;
  return { talk, read, seen, asked, show, leave: show(), letGo };
}

// What the turn has once it has done all.
const done = { state: "completed", items: { length: 3 } };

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
  // What the agent says that is not text is of an item of its own: pieces
  // of it go on, and text after it begins another.
  const picture = { type: "image", data: "aGk=", mimeType: "image/png" };
  const link = { type: "resource_link", uri: "file:///a.md", name: "a.md" };
  tell("message.delta", { content: picture });
  tell("message.delta", { content: link });
  tell("message.delta", { text: "See them." });
  expect(turn.items!.slice(-3)).toEqual([
    { type: "message", text: "And more." },
    { type: "message", content: [picture, link] },
    { type: "message", text: "See them." },
  ]);
  // A plan is where it was first told, as it was last told.
  tell("plan.update", { entries: [{ content: "Test", status: "pending" }] });
  tell("message.delta", { text: "Testing.", begins: true });
  tell("plan.update", { entries: [{ content: "Test", status: "completed" }] });
  expect(turn.items!.slice(-2)).toEqual([
    { type: "plan", entries: [{ content: "Test", status: "completed" }] },
    { type: "message", text: "Testing." },
  ]);
  // What the harness asks a person, and then the answer that it has.
  const options = [{ id: "allow", name: "Allow", kind: "allow_once" }];
  tell("approval.requested", { id: "1", tool_call: { id: "t2" }, options });
  expect(turn.waiting).toBe(true);
  expect(turn.items!.at(-1)).toMatchObject({ type: "approval", id: "1" });
  tell("approval.resolved", {
    id: "1",
    outcome: "selected",
    option_id: "allow",
  });
  expect(turn.waiting).toBe(false);
  expect(turn.items!.at(-1)).toEqual({
    type: "approval",
    id: "1",
    tool_call: { id: "t2" },
    options,
    outcome: "selected",
    option_id: "allow",
  });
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
  // A call that is told first as it changes, where a subagent began, and the
  // MCP servers that the harness cannot use.
  tell("tool.update", { id: "t9", status: "completed" });
  tell("subagent.started", { id: "worker" });
  tell("mcp.unsupported", { servers: [{ name: "search", transport: "sse" }] });
  expect(turn.items).toEqual([
    { type: "tool_call", id: "t9", status: "completed" },
    { type: "subagent", id: "worker" },
    {
      type: "mcp_unsupported",
      servers: [{ name: "search", transport: "sse" }],
    },
  ]);
  // What the app does not know leaves the turn as it is.
  expect(after(turn, { type: "turn.weighed", data: {} }, "t")).toBe(turn);
  // Who stopped a turn.
  const by = { issuer: "idp", subject: "jiwoo", name: "Jiwoo Han" };
  expect(
    after(turn, { type: "turn.cancelled", data: { by } }, "t"),
  ).toMatchObject({ state: "cancelled", cancelled_by: by });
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

test("a surface is what the agent drew on it, and what was answered on it", () => {
  let turn: Turn = {
    id: "a-turn",
    seq: 1,
    state: "running",
    created_at: "2026-12-01T09:00:01Z",
    message: { messageId: "m", role: "ROLE_USER", parts: [{ text: "Hi" }] },
  };
  const tell = (type: string, data: Record<string, unknown> = {}) =>
    (turn = after(turn, { type, data }, "2026-12-01T09:00:05Z"));
  const created = {
    version: "1.0",
    createSurface: { surfaceId: "mail", catalogId: "urn:aviary:a2ui:v1" },
  };
  const drawn = {
    version: "1.0",
    updateComponents: {
      surfaceId: "mail",
      components: [{ id: "root", component: "Text", text: "Hi" }],
    },
  };
  // A surface is where it was first drawn, with its messages in order.
  tell("surface.update", { id: "mail", message: created });
  tell("message.delta", { text: "Here it is.", begins: true });
  tell("surface.update", { id: "mail", message: drawn });
  expect(turn.items).toEqual([
    { type: "surface", id: "mail", messages: [created, drawn] },
    { type: "message", text: "Here it is." },
  ]);
  tell("surface.waiting", { id: "mail", request: "1" });
  expect(turn).toMatchObject({
    waiting: true,
    surface_requests: [{ id: "mail", request: "1" }],
  });
  expect(turn.items![0]).toMatchObject({ asked: true });
  // The answer is an item, and what the person left on the surface is the
  // surface's last message.
  tell("surface.answered", {
    id: "mail",
    request: "1",
    text: "Send",
    action: { name: "send" },
    data: { subject: "Renewal" },
  });
  expect(turn).toMatchObject({ waiting: false, surface_requests: [] });
  expect(turn.items![0]).toMatchObject({
    messages: [
      created,
      drawn,
      {
        version: "1.0",
        updateDataModel: {
          surfaceId: "mail",
          path: "/",
          value: { subject: "Renewal" },
        },
      },
    ],
  });
  expect(turn.items!.at(-1)).toEqual({
    type: "answer",
    surface: "mail",
    request: "1",
    text: "Send",
    action: { name: "send" },
  });
  // A historical wait must not reopen the surface or hide an approval.
  tell("approval.requested", { id: "2" });
  turn = after(
    turn,
    {
      type: "surface.waiting",
      waiting: false,
      data: { id: "mail", request: "3" },
    },
    turn.created_at,
  );
  expect(turn).toMatchObject({ waiting: true, surface_requests: [] });
  tell("surface.waiting", { id: "mail", request: "4" });
  tell("surface.cancelled", { id: "mail", request: "3" });
  expect(turn.surface_requests).toEqual([{ id: "mail", request: "4" }]);
  tell("approval.resolved", { id: "2", outcome: "cancelled" });
  expect(turn.waiting).toBe(true);
  // A turn that has ended waits on no surface.
  tell("turn.completed", { stop_reason: "end_turn" });
  expect(turn).toMatchObject({ waiting: false, surface_requests: [] });
});

test("sends a message to a session, and follows the turn to its end", async () => {
  const { talk, read, seen } = following();
  const before = turns.get(session.id)!.length;
  await talk.send(session.agent_id, session.id, { text: "Say it again." });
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
  await talk.send(session.agent_id, session.id, { text: "Take your time." });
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
  await talk.send(session.agent_id, session.id, { text: "First." });
  await talk.send(session.agent_id, session.id, { text: "Second." });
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
    talk.send(session.agent_id, session.id, { text: "Hello?" }),
  ).rejects.toThrow();
  expect(talk.turns(session.id)).toEqual([]);
});

test("follows a turn that another client sent, to its end", async () => {
  pacing.ms = 2;
  const { talk, read, seen } = following();
  const turn = say(session.id, "From elsewhere.", other);
  await talk.follow(session.agent_id, session.id, turn.id);
  // It is told as it was, with its message and who sent it, and then as
  // it went on.
  expect(seen[0]).toMatchObject([
    {
      id: turn.id,
      sender: other,
      message: { role: "ROLE_USER", parts: [{ text: "From elsewhere." }] },
    },
  ]);
  const last = seen.at(-2)![0]!;
  expect(last).toMatchObject({ state: "completed", stop_reason: "end_turn" });
  expect(last.items!.at(-1)).toMatchObject({
    text: "You said: “From elsewhere.”. This is the example installation, so that is all that I do.",
  });
  expect(read).toHaveBeenCalledTimes(1);
  expect(talk.turns(session.id)).toEqual([]);
});

test("follows the turn of a message once: by the stream that sent it", async () => {
  // The answer to the message is held back until the turn is asked for.
  let release = () => {};
  const held = new Promise<void>((resolve) => (release = resolve));
  const { talk, asked } = following(async (response, name) => {
    if (name === "message:stream") await held;
    return response;
  });
  const before = turns.get(session.id)!.length;
  const sending = talk.send(session.agent_id, session.id, { text: "Once." });
  await vi.waitFor(() =>
    expect(turns.get(session.id)).toHaveLength(before + 1),
  );
  const turn = turns.get(session.id)!.at(-1)!;
  const followed = talk.follow(session.agent_id, session.id, turn.id);
  release();
  await Promise.all([sending, followed]);
  // And a turn that is followed is not followed again.
  await talk.follow(session.agent_id, session.id, turn.id);
  await vi.waitFor(() => expect(talk.turns(session.id)).toEqual([]));
  expect(asked.filter((name) => name.endsWith(":subscribe"))).toEqual([]);
});

test("follows a turn again whose stream was lost", async () => {
  pacing.ms = 3;
  again.ms = 1;
  let lost = false;
  const { talk, seen, asked } = following(async (response, name) => {
    if (!name.endsWith(":subscribe") || lost) return response;
    lost = true;
    // The first stream ends after what it tells first.
    const reader = response.body!.getReader();
    const { value } = await reader.read();
    void reader.cancel();
    return new Response(value, { headers: response.headers });
  });
  const turn = say(session.id, "Stay with me.", other);
  await talk.follow(session.agent_id, session.id, turn.id);
  // The server was asked how the turn was, and then for another stream.
  expect(asked).toEqual([
    `${turn.id}:subscribe`,
    turn.id,
    `${turn.id}:subscribe`,
  ]);
  expect(seen.at(-2)![0]).toMatchObject({ state: "completed" });
  expect(seen.at(-2)![0]!.items).toHaveLength(3);
});

test("lets the stream of a turn go while nobody sees its session, and goes on with the turn", async () => {
  type Followed = ReturnType<typeof following>;
  for (const [away, back] of [
    [({ leave }: Followed) => leave(), ({ show }: Followed) => show()],
    [() => view.set(false), () => view.set(true)],
  ] as const) {
    pacing.ms = 10;
    const followed = following();
    const { talk, seen, asked, letGo } = followed;
    const turn = say(session.id, "While I am away.", other);
    const stream = `${turn.id}:subscribe`;
    void talk.follow(session.agent_id, session.id, turn.id);
    await vi.waitFor(() =>
      expect(talk.turns(session.id)[0]?.items?.length).toBeGreaterThan(0),
    );
    away(followed);
    await vi.waitFor(() => expect(letGo(stream)).toBe(true));
    const told = seen.length;
    await new Promise((resolve) => setTimeout(resolve, 3 * pacing.ms));
    expect(seen).toHaveLength(told);
    expect(asked).toEqual([stream]);
    // What was said meanwhile is there at once, and what is said next comes.
    back(followed);
    await vi.waitFor(() => expect(talk.turns(session.id)).toEqual([]));
    expect(asked).toEqual([stream, turn.id, stream]);
    expect(seen.at(-2)![0]).toMatchObject(done);
  }
});

test("reads a turn that ended while nobody saw its session", async () => {
  pacing.ms = 2;
  const { talk, read, asked, leave, show } = following();
  const turn = say(session.id, "Go on without me.", other);
  void talk.follow(session.agent_id, session.id, turn.id);
  leave();
  await vi.waitFor(() =>
    expect(turns.get(session.id)!.at(-1)).toMatchObject(done),
  );
  expect(read).not.toHaveBeenCalled();
  show();
  await vi.waitFor(() => expect(read).toHaveBeenCalledTimes(1));
  expect(asked).toEqual([`${turn.id}:subscribe`, turn.id]);
  await vi.waitFor(() => expect(talk.turns(session.id)).toEqual([]));
});

test("keeps the stream of a session that the window begins until it goes there", async () => {
  pacing.ms = 10;
  const { talk, asked, show, letGo } = following();
  const begun = await talk.open(session.agent_id, { text: "Begin." });
  await vi.waitFor(() =>
    expect(talk.turns(begun)[0]?.items?.length).toBeGreaterThan(0),
  );
  const leave = show(begun);
  await new Promise((resolve) => setTimeout(resolve, 2 * pacing.ms));
  expect(asked).toEqual(["message:stream"]);
  expect(letGo("message:stream")).toBe(false);
  leave();
  await vi.waitFor(() => expect(letGo("message:stream")).toBe(true));
  // One that the window does not go to is let go as it shows another.
  const other = await talk.open(session.agent_id, { text: "And another." });
  expect(letGo("message:stream")).toBe(false);
  show();
  expect(letGo("message:stream")).toBe(true);
  expect(talk.turns(other)).toHaveLength(1);
});

test("follows no turn that has ended", async () => {
  const { talk, read, asked } = following();
  const turn = turns
    .get(session.id)!
    .find((other) => other.state === "completed")!;
  await talk.follow(session.agent_id, session.id, turn.id);
  expect(asked).toEqual([`${turn.id}:subscribe`, turn.id]);
  expect(read).toHaveBeenCalledTimes(1);
  expect(talk.turns(session.id)).toEqual([]);
});

test("answers what a turn asks, and follows the turn as it goes on", async () => {
  pacing.ms = 2;
  const waits = sessions.find(
    (other) => other.title === "Rotate the staging DB credentials",
  )!;
  const read = vi.fn(async () => {});
  const talk = new Talk(new A2A(server, send), read);
  talk.subscribe(waits.id, () => {});
  const turn = turns.get(waits.id)!.at(-1)!;
  expect(turn.waiting).toBe(true);
  await talk.answer(waits.agent_id, waits.id, turn.id, "1", "allow");
  // The server took the answer: the turn waits no longer.
  expect(talk.turns(waits.id)[0]).toMatchObject({ id: turn.id });
  expect(talk.turns(waits.id)[0]!.waiting).toBeFalsy();
  await vi.waitFor(() => expect(talk.turns(waits.id)).toEqual([]));
  expect(turns.get(waits.id)!.at(-1)).toMatchObject({ state: "completed" });
  expect(turns.get(waits.id)!.at(-1)!.items).toContainEqual(
    expect.objectContaining({
      type: "approval",
      outcome: "selected",
      option_id: "allow",
    }),
  );
  expect(read).toHaveBeenCalled();
  // An answer that is none of the options is not taken.
  const other = sessions.find(
    (session) => session.title === "웹훅 발송에 재시도와 백오프 넣기",
  )!;
  await expect(
    talk.answer(
      other.agent_id,
      other.id,
      turns.get(other.id)!.at(-1)!.id,
      "1",
      "perhaps",
    ),
  ).rejects.toThrow();
});

test("answers on the surface on which a turn waits, and follows the turn as it goes on", async () => {
  pacing.ms = 2;
  const waits = sessions.find(
    (other) => other.title === "Renewal email to Northwind",
  )!;
  const client = new A2A(server, send);
  const talk = new Talk(
    client,
    vi.fn(async () => {}),
  );
  talk.subscribe(waits.id, () => {});
  const id = turns.get(waits.id)!.at(-1)!.id;
  const turn = await client.turn(waits.agent_id, id);
  const surface = { id: "mail", request: "1" };
  expect(turn).toMatchObject({ waiting: true, surface_requests: [surface] });
  await talk.reply(waits.agent_id, waits.id, id, {
    surface: turn!.surface_requests![0]!,
    text: "Send",
    action: { name: "send" },
    data: { subject: "Your plan renews" },
  });
  // The server took the answer: the turn waits no longer.
  expect(talk.turns(waits.id)[0]!.waiting).toBeFalsy();
  await vi.waitFor(() => expect(talk.turns(waits.id)).toEqual([]));
  const done = turns.get(waits.id)!.at(-1)!;
  expect(done).toMatchObject({ state: "completed", surface_requests: [] });
  expect(done.items).toContainEqual(
    expect.objectContaining({
      type: "answer",
      surface: "mail",
      text: "Send",
      action: expect.objectContaining({ name: "send" }),
    }),
  );
  expect(done.items!.at(-1)).toMatchObject({
    type: "message",
    text: expect.stringContaining("You pressed “Send”"),
  });
});

test("sends the press of a button on a surface of a turn that ended, as the next message", async () => {
  pacing.ms = 2;
  const drawn = sessions.find(
    (other) => other.title === "Sign-ups this month",
  )!;
  const talk = new Talk(
    new A2A(server, send),
    vi.fn(async () => {}),
  );
  const before = turns.get(drawn.id)!.at(-1)!;
  await talk.send(drawn.agent_id, drawn.id, {
    text: "Open Starter",
    act: {
      task: before.id,
      surface: "signups",
      action: { name: "open_plan", context: { row: "Starter" } },
      data: { range: "month" },
    },
  });
  await vi.waitFor(() =>
    expect(turns.get(drawn.id)!.at(-1)).toMatchObject({ state: "completed" }),
  );
  const next = turns.get(drawn.id)!.at(-1)!;
  // The message has the button's words, its action on the surface of the
  // turn before, and the surface's data as the person left it.
  expect(next.message).toMatchObject({
    parts: [
      { text: "Open Starter" },
      {
        mediaType: "application/a2ui+json",
        data: [
          {
            version: "1.0",
            action: {
              name: "open_plan",
              surfaceId: "signups",
              context: { row: "Starter" },
            },
          },
        ],
      },
    ],
    referenceTaskIds: [before.id],
    metadata: {
      a2uiRendererCapabilities: {
        "1.0": { supportedCatalogIds: ["urn:aviary:a2ui:v1"] },
      },
      a2uiRendererDataModel: {
        version: "1.0",
        surfaces: { signups: { range: "month" } },
      },
    },
  });
  expect(next.items!.at(-1)).toMatchObject({
    type: "message",
    text: expect.stringContaining("You pressed “Open Starter”"),
  });
});

test("an interrupted prompt is replaced by GetTask even if refreshing the session fails", async () => {
  const start: Turn = {
    id: "task",
    seq: 1,
    state: "running",
    created_at: "2026-12-01T09:00:01Z",
    message: { messageId: "m", role: "ROLE_USER", parts: [{ text: "Hi" }] },
  };
  const final: Turn = {
    ...start,
    state: "cancelled",
    execution: "unknown",
    incomplete: true,
    items: [{ type: "message", text: "Saved reply" }],
  };
  const follow = vi.fn(async function* () {
    yield { turn: start };
    yield { event: { type: "message.delta", data: { text: "Partial" } } };
    yield { event: { type: "approval.requested", data: { id: "1" } } };
    throw new Error("stream lost");
  });
  const turn = vi.fn(async () => final);
  const talk = new Talk({ follow, turn } as unknown as A2A, async () => {
    throw new Error("offline");
  });
  talk.subscribe("session", () => {});
  await talk.follow("agent", "session", start.id);
  expect(turn).toHaveBeenCalledTimes(1);
  expect(follow).toHaveBeenCalledTimes(1);
  expect(talk.turns("session")).toEqual([final]);
});

test("an accepted answer without a sender and a blocked question require no input", () => {
  const message = {
    messageId: "m",
    role: "ROLE_USER" as const,
    parts: [{ text: "Hi" }],
  };
  const start: Turn = {
    id: "t",
    seq: 1,
    state: "running",
    created_at: "2026-12-01T09:00:01Z",
    message,
    waiting: true,
    items: [
      { type: "approval", id: "1", answer: message },
      { type: "approval", id: "2" },
    ],
  };
  const at = start.created_at;
  const closed = after(
    start,
    { type: "approval.resolved", data: { id: "2", outcome: "cancelled" } },
    at,
  );
  expect(closed.waiting).toBe(false);
  const stopped = after(
    start,
    {
      type: "turn.status",
      data: { state: "running", execution: "quarantined" },
    },
    at,
  );
  expect(stopped).toMatchObject({ execution: "quarantined", waiting: false });
  expect(
    after(
      stopped,
      { type: "approval.resolved", data: { id: "1", outcome: "selected" } },
      at,
    ).waiting,
  ).toBe(false);
  expect(
    after(
      stopped,
      {
        type: "turn.cancelled",
        data: { execution: "unknown", incomplete: true },
      },
      at,
    ),
  ).toMatchObject({
    state: "cancelled",
    execution: "unknown",
    incomplete: true,
    waiting: false,
  });
});

test.each(["HTTP", "stream", "running", "queue", "lost", "empty", "read"])(
  "initial send with %s failure",
  async (failure) => {
    const asked: string[] = [];
    const task = turns
      .get(session.id)!
      .find((turn) => turn.state === "completed")!;
    const client = new A2A(server, async (input, init) => {
      const name = new URL(String(input)).pathname.split("/").at(-1)!;
      if (name !== "agent-card.json") asked.push(name);
      if (name === "message:stream") {
        if (failure === "lost") throw new TypeError("disconnected");
        const body = {
          error: {
            code: 500,
            status: "INTERNAL",
            message: "busy",
            details: [
              {
                "@type": "type.googleapis.com/google.rpc.ErrorInfo",
                domain: "a2a-protocol.org",
                reason: "SERVER_ERROR",
                metadata: {
                  code:
                    failure === "queue" ? "queue_full" : "task_response_busy",
                  taskId: task.id,
                },
              },
            ],
          },
        };
        if (failure === "stream" || failure === "empty")
          return new Response(
            ": keepalive\n\n" +
              (failure === "empty" ? "" : `data: ${JSON.stringify(body)}\n\n`),
            { headers: { "content-type": "text/event-stream" } },
          );
        return Response.json(body, { status: 500 });
      }
      if (name === task.id && failure === "read") throw new TypeError("lost");
      if (
        failure === "running" &&
        (name === task.id || name === task.id + ":subscribe")
      ) {
        const current = await (
          await send(
            server + "/a2a/agents/" + session.agent_id + "/tasks/" + task.id,
          )
        ).json();
        if (name === task.id) {
          Object.values(current.metadata).forEach((record) =>
            Object.assign(record as object, { state: "running" }),
          );
          return Response.json(current);
        }
        return new Response(`data: ${JSON.stringify({ task: current })}\n\n`, {
          headers: { "content-type": "text/event-stream" },
        });
      }
      return send(input, init);
    });
    const stream = client.send(session.agent_id, { text: "Once." });
    if (failure === "queue" || failure === "lost" || failure === "empty") {
      await expect(stream.next()).rejects.toThrow(
        failure === "queue" ? /^busy$/ : /check/i,
      );
      expect(asked).toEqual(["message:stream"]);
    } else {
      if (failure === "read")
        await expect(stream.next()).rejects.toThrow(task.id);
      else
        expect(await stream.next()).toMatchObject({
          value: {
            session: session.id,
            turn: { id: task.id, message: { parts: [{ text: "Once." }] } },
          },
        });
      expect(asked).toEqual(["message:stream", task.id]);
      if (failure === "running") {
        expect(await stream.next()).toMatchObject({
          value: { turn: { id: task.id, state: "completed" } },
        });
        expect(asked).toEqual([
          "message:stream",
          task.id,
          task.id + ":subscribe",
        ]);
      }
      if (failure !== "read") expect((await stream.next()).done).toBe(true);
    }
  },
);

test("a retained answer cannot become the initial message", async () => {
  const original = turns.get(session.id)![0]!;
  const client = new A2A(server, async (input, init) => {
    const response = await send(input, init);
    if (!String(input).endsWith("/" + original.id)) return response;
    const task = await response.json();
    task.history = [
      {
        role: "ROLE_USER",
        messageId: "answer",
        parts: [{ text: "Allow once" }],
      },
    ];
    return Response.json(task);
  });
  expect(
    (await client.turn(session.agent_id, original.id))?.message.parts,
  ).toEqual([]);
});
