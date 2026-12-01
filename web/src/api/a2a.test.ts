import { afterEach, beforeAll, expect, it, vi } from "vitest";
import { AGENT } from "../a2ui/catalogs.ts";
import { prefs } from "../lib/prefs.ts";
import { a2a, ACTIVITY, SHOWN } from "./a2a.ts";
import {
  api,
  ApiError,
  authorize,
  renewWith,
  type TurnEvent,
} from "./client.ts";
import { backend } from "./fake.ts";
import { reach } from "./http.ts";
import { transport } from "./transport.ts";
import type { Attachment, Item, Session, Turn } from "./types.ts";

// The tests run against the mock backend, at an address of its own. A token
// is the name of one of its accounts, and alice is an administrator.
beforeAll(() => {
  prefs.set("mock.speed", "0");
  reach("http://api.example.test");
});

afterEach(() => {
  vi.restoreAllMocks();
});

// A message that is not a question makes the mock's agents use their tools.
// In the approval scenario, the harness asks before it changes a file and
// before it runs a command.
const WORK = "Note down that the total rounds twice, and run the tests.";

// talking signs in as Alice and returns one of Storefront's agents and a new
// session of it. The agent's next turn plays the scenario, if one is given.
async function talking(scenario?: string) {
  authorize("alice");
  const { projects } = await api.get<{
    projects: { id: string; slug: string }[];
  }>("/v1/projects");
  const project = projects.find((each) => each.slug === "storefront")!;
  const { agents } = await api.get<{ agents: { id: string }[] }>(
    `/v1/projects/${project.id}/agents`,
  );
  const agent = agents[0].id;
  const session = await api.post<Session>(`/v1/agents/${agent}/sessions`, {
    title: "Over A2A",
  });
  if (scenario) (await backend()).mock.scenario = scenario;
  return { agent, session: session.id };
}

// followed follows a turn until the agent ends the stream, and returns the
// turns and the events that it was told.
function followed(agent: string, turn: string) {
  return new Promise<{ turns: Turn[]; events: TurnEvent[] }>(
    (resolve, reject) => {
      const turns: Turn[] = [];
      const events: TurnEvent[] = [];
      a2a.follow(agent, turn, {
        onTurn: (told) => turns.push(told),
        onEvent: (told) => events.push(told),
        onEnd: () => resolve({ turns, events }),
        onError: reject,
      });
    },
  );
}

// refused returns the error with which the request fails.
const refused = (request: Promise<unknown>) =>
  request.then(
    () => undefined,
    (error: ApiError) => error,
  );

// settled waits until the turn waits for a person or has ended. The mock's
// agents are quick: a turn may have ended before its stream is asked for,
// and an ended turn has none.
async function settled(agent: string, turn: string) {
  const refusal = await refused(followed(agent, turn));
  if (refusal && refusal.code !== "turn_ended") throw refusal;
}

const typesOf = (items?: Item[]) => items?.map((item) => item.type);

it("shows the catalog with which agents draw", () => {
  expect(SHOWN).toBe(AGENT);
});

it("sends a message, and reads the turn that it starts", async () => {
  // The turn waits in the queue for long enough to follow it from there.
  const { agent, session } = await talking("queue");
  const carried = vi.spyOn(await transport(), "fetch");
  const turn = await a2a.send(agent, session, "Say hello");
  expect(turn).toMatchObject({
    session_id: session,
    seq: 1,
    text: "Say hello",
  });

  // The request asks for the turn as Aviary records it, as the caller.
  const [url, init] = carried.mock.calls[0];
  const headers = new Headers(init.headers);
  expect(url).toBe(`http://api.example.test/a2a/agents/${agent}/message:send`);
  expect(headers.get("A2A-Version")).toBe("1.0");
  expect(headers.get("A2A-Extensions")).toContain(ACTIVITY);
  expect(headers.get("Authorization")).toBe("Bearer alice");
  expect(JSON.parse(String(init.body))).toMatchObject({
    message: {
      role: "ROLE_USER",
      contextId: session,
      parts: [{ text: "Say hello" }],
      metadata: {
        a2uiRendererCapabilities: { "1.0": { supportedCatalogIds: [SHOWN] } },
      },
    },
    configuration: { returnImmediately: true },
  });

  // The stream tells the turn as it is and then its events, to the last.
  const { turns, events } = await followed(agent, turn.id);
  expect(turns).toMatchObject([{ id: turn.id, state: "queued", items: [] }]);
  expect(events[0]).toEqual({ type: "turn.queued", data: { position: 2 } });
  expect(events.at(-1)!.type).toBe("turn.completed");
  // A piece of text says if it begins an item.
  const said = events.filter((event) => event.type === "message.delta");
  expect(said[0].data).toMatchObject({ begins: true });

  // The turn is then read with what the agent said and did.
  const ended = await a2a.turn(agent, turn.id);
  expect(ended).toMatchObject({ id: turn.id, state: "completed" });
  expect(typesOf(ended.items)).toContain("message");
  expect(await a2a.turns(agent, session, 20)).toEqual([ended]);
  // An ended turn has no stream.
  expect(await refused(followed(agent, turn.id))).toMatchObject({
    status: 400,
    code: "turn_ended",
  });
});

it("lists the turns of a session a page at a time, newest first", async () => {
  const { agent, session } = await talking();
  for (const text of ["One?", "Two?", "Three?"]) {
    await settled(agent, (await a2a.send(agent, session, text)).id);
  }
  const newest = await a2a.turns(agent, session, 2);
  expect(newest.map((turn) => turn.text)).toEqual(["Three?", "Two?"]);
  const older = await a2a.turns(agent, session, 2, newest.at(-1)!.seq);
  expect(older.map((turn) => turn.text)).toEqual(["One?"]);
  // What is not a session of the agent has no turns.
  expect(await a2a.turns(agent, "not-a-session", 2)).toEqual([]);
});

it("sends the attachments that a message carries, in order", async () => {
  const { agent, session } = await talking();
  const upload = (name: string) =>
    api.upload<Attachment>(
      `/v1/sessions/${session}/attachments?name=${name}`,
      new File(["notes"], name, { type: "text/plain" }),
    );
  const first = await upload("a.txt");
  const second = await upload("b.txt");
  const turn = await a2a.send(agent, session, "", [second.id, first.id]);
  expect(turn.attachments!.map((file) => file.name)).toEqual([
    "b.txt",
    "a.txt",
  ]);
  await settled(agent, turn.id);
  // A file that a message carries already is not sent again.
  expect(
    await refused(a2a.send(agent, session, "Again", [first.id])),
  ).toMatchObject({ status: 400, code: "unknown_attachment" });
});

it("tells why a message is refused as the API does", async () => {
  const { agent, session } = await talking("queue");
  const waiting = await a2a.send(agent, session, "Wait in the queue");
  expect(await refused(a2a.send(agent, session, "Too soon"))).toMatchObject({
    status: 400,
    code: "session_busy",
    message: "the context has a task that has not ended",
  });
  await a2a.cancel(agent, waiting.id);
  (await backend()).mock.scenario = "queue_full";
  expect(await refused(a2a.send(agent, session, "Too many"))).toMatchObject({
    status: 500,
    code: "queue_full",
  });
  await api.delete("/v1/sessions/" + session);
  expect(await refused(a2a.send(agent, session, "Too late"))).toMatchObject({
    status: 400,
    code: "session_ended",
  });
  expect(await refused(a2a.turn(agent, session))).toMatchObject({
    status: 404,
    code: "task_not_found",
  });
});

it("answers the approval request that it names", async () => {
  const { agent, session } = await talking("approval");
  const turn = await a2a.send(agent, session, WORK);
  // A stream ends where its turn waits for a person, and the stream of a
  // turn that waits tells the turn as it is, and ends.
  await settled(agent, turn.id);
  const waiting = await followed(agent, turn.id);
  expect(waiting.events).toEqual([]);
  const [change] = waiting.turns[0].approvals!;
  expect(change.tool_call).toMatchObject({ kind: "edit" });
  expect(typesOf(waiting.turns[0].items)).toContain("approval");
  expect((await a2a.turn(agent, turn.id)).approvals).toEqual([change]);

  // The answer is taken, and the turn goes on to its next request.
  const allowed = await a2a.approve(agent, turn.id, change.id, "once");
  expect(allowed.approvals ?? []).toEqual([]);
  await settled(agent, turn.id);
  const [command] = (await a2a.turn(agent, turn.id)).approvals!;
  expect(command.tool_call).toMatchObject({ kind: "execute" });
  // An answer to a request that waits no more changes nothing.
  const late = await a2a.approve(agent, turn.id, change.id, "once");
  expect(late.approvals).toEqual([command]);

  await a2a.approve(agent, turn.id, command.id, "reject");
  await settled(agent, turn.id);
  expect((await a2a.turn(agent, turn.id)).state).toBe("completed");
  // A turn that has ended takes no answer.
  expect(
    await refused(a2a.approve(agent, turn.id, command.id, "once")),
  ).toMatchObject({ status: 400, code: "turn_ended" });
});

it("answers on the surface that an agent waits on", async () => {
  const { agent, session } = await talking();
  const turn = await a2a.send(agent, session, "Set up the nightly export");
  await settled(agent, turn.id);
  const waiting = await followed(agent, turn.id);
  expect(waiting.turns[0].surfaces).toEqual(["form_1"]);
  expect((await a2a.turn(agent, turn.id)).surfaces).toEqual(["form_1"]);

  const answered = await a2a.answer(agent, turn.id, "form_1", {
    text: "Create the export",
    action: { name: "create_export", context: { time: "03:00" } },
    data: { time: "03:00" },
  });
  expect(answered.surfaces ?? []).toEqual([]);
  await settled(agent, turn.id);
  const ended = await a2a.turn(agent, turn.id);
  expect(ended.state).toBe("completed");
  expect(ended.items!.find((item) => item.type === "answer")).toMatchObject({
    surface: "form_1",
    text: "Create the export",
    action: { name: "create_export", context: { time: "03:00" } },
  });
  // The turn waits for no answer any more.
  expect(
    await refused(a2a.answer(agent, turn.id, "form_1", { text: "Again" })),
  ).toMatchObject({ status: 400, code: "turn_ended" });

  // A button of the surface that is pressed later starts the next turn.
  const pressed = await a2a.send(agent, session, "Run it again", [], {
    turn: turn.id,
    surface: "form_1",
    name: "run_again",
    context: { run: 2 },
    data: { time: "04:00" },
  });
  expect(pressed).toMatchObject({
    seq: 2,
    text: "Run it again",
    action: {
      turn: turn.id,
      surface: "form_1",
      name: "run_again",
      context: { run: 2 },
      data: { time: "04:00" },
    },
  });
});

it("stops a turn, and answers once the turn has ended", async () => {
  const { agent, session } = await talking("queue");
  const queued = await a2a.send(agent, session, "Wait in the queue");
  expect(await a2a.cancel(agent, queued.id)).toMatchObject({
    id: queued.id,
    state: "cancelled",
  });
  // A running turn is told to stop, and has stopped when the agent answers.
  (await backend()).mock.scenario = "approval";
  const running = await a2a.send(agent, session, WORK);
  await settled(agent, running.id);
  expect(await a2a.cancel(agent, running.id)).toMatchObject({
    id: running.id,
    state: "cancelled",
  });
  // A turn that ended in another way cannot be stopped.
  const done = await a2a.send(agent, session, "Say hello");
  await settled(agent, done.id);
  expect(await refused(a2a.cancel(agent, done.id))).toMatchObject({
    status: 400,
    code: "turn_ended",
  });
});

it("tells the events that a stream has for the turn, and no others", async () => {
  const { agent } = await talking();
  const turn = { id: "t1", session_id: "s1", seq: 1, state: "running" };
  const told = [
    { task: { id: "t1", contextId: "s1", metadata: { [ACTIVITY]: turn } } },
    {
      statusUpdate: {
        taskId: "t1",
        contextId: "s1",
        status: { state: "TASK_STATE_WORKING" },
        metadata: {
          [ACTIVITY]: { type: "tool.call", data: { id: "c1", title: "ls" } },
        },
      },
    },
    {
      artifactUpdate: {
        taskId: "t1",
        contextId: "s1",
        artifact: { artifactId: "response", parts: [{ text: "Done." }] },
        metadata: {
          [ACTIVITY]: {
            type: "message.delta",
            data: { text: "Done.", begins: true },
          },
        },
      },
    },
    // An event of the stream that tells none of the turn's is passed over.
    { statusUpdate: { taskId: "t1", status: { state: "TASK_STATE_WORKING" } } },
    {
      statusUpdate: {
        taskId: "t1",
        contextId: "s1",
        status: { state: "TASK_STATE_COMPLETED" },
        metadata: {
          [ACTIVITY]: {
            type: "turn.completed",
            data: { stop_reason: "end_turn" },
          },
        },
      },
    },
  ];
  const stream = told.map((event) => `data: ${JSON.stringify(event)}\n\n`);
  vi.spyOn(await transport(), "fetch").mockResolvedValue(
    new Response(stream.join(""), {
      headers: { "Content-Type": "text/event-stream" },
    }),
  );
  expect(await followed(agent, "t1")).toEqual({
    turns: [turn],
    events: [
      { type: "tool.call", data: { id: "c1", title: "ls" } },
      { type: "message.delta", data: { text: "Done.", begins: true } },
      { type: "turn.completed", data: { stop_reason: "end_turn" } },
    ],
  });
});

it("stops following when it is told to", async () => {
  const { agent, session } = await talking("approval");
  const turn = await a2a.send(agent, session, WORK);
  const heard: string[] = [];
  const stop = a2a.follow(agent, turn.id, {
    onTurn: () => {
      heard.push("turn");
      stop();
    },
    onEvent: (event) => heard.push(event.type),
    onEnd: () => heard.push("end"),
    onError: () => heard.push("error"),
  });
  // The turn comes to wait meanwhile, which the stream would have told.
  await settled(agent, turn.id);
  expect(heard).toEqual(["turn"]);
});

it("fails when the API refuses the stream", async () => {
  const { agent } = await talking();
  const none = "00000000-0000-7000-8000-000000000000";
  const refusal = await refused(followed(agent, none));
  expect(refusal).toBeInstanceOf(ApiError);
  expect(refusal).toMatchObject({ status: 404, code: "task_not_found" });
});

it("renews the token once when the API rejects it", async () => {
  const { agent, session } = await talking();
  const turn = await a2a.send(agent, session, "Say hello");
  const carrier = await transport();
  const fetching = carrier.fetch.bind(carrier);
  const tokens: (string | null)[] = [];
  vi.spyOn(carrier, "fetch").mockImplementation((url, init) => {
    const token = new Headers(init.headers).get("Authorization");
    tokens.push(token);
    return token === "Bearer alice"
      ? fetching(url, init)
      : Promise.resolve(new Response(null, { status: 401 }));
  });
  renewWith(async () => authorize("alice"));
  authorize("expired");
  expect((await a2a.turn(agent, turn.id)).id).toBe(turn.id);
  expect(tokens).toEqual(["Bearer expired", "Bearer alice"]);
  renewWith(undefined);
});
