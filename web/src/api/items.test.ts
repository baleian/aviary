import { beforeAll, expect, it } from "vitest";
import { prefs } from "../lib/prefs.ts";
import { a2a } from "./a2a.ts";
import { api, authorize } from "./client.ts";
import { backend } from "./fake.ts";
import { reach } from "./http.ts";
import { add, NOTHING, recorded, type Said } from "./items.ts";
import type { Turn } from "./types.ts";

type Event = [type: string, data: Record<string, unknown>];

// said returns a turn's items after the events.
const said = (...events: Event[]) =>
  events.reduce<Said>((so, [type, data]) => add(so, type, data), NOTHING).items;

// piece returns the event of a piece of what the agent says, which begins an
// item if it says so.
const piece = (text: string, begins?: boolean): Event => [
  "message.delta",
  { text, ...(begins && { begins }) },
];

it("joins the pieces of a message that follow each other", () => {
  expect(said(piece("Hel", true), piece("lo"))).toEqual([
    { type: "message", text: "Hello" },
  ]);
  // The first piece begins an item, whether it says so or not.
  expect(said(piece("Hel"), piece("lo"))).toEqual([
    { type: "message", text: "Hello" },
  ]);
});

it("begins a new item with a piece that begins one, and with a thought", () => {
  expect(
    said(
      piece("One.", true),
      piece("Two.", true),
      ["thought.delta", { text: "Hm." }],
      piece("Three."),
    ),
  ).toEqual([
    { type: "message", text: "One." },
    { type: "message", text: "Two." },
    { type: "thought", text: "Hm." },
    { type: "message", text: "Three." },
  ]);
});

it("leaves out a piece without text", () => {
  expect(said(["message.delta", {}], ["thought.delta", { text: "" }])).toEqual(
    [],
  );
});

it("keeps a tool call where it began, with its updates applied", () => {
  const items = said(
    ["tool.call", { id: "c1", title: "bash", kind: "execute", input: {} }],
    piece("Running it.", true),
    ["tool.update", { id: "c1", status: "completed", output: "done" }],
    // The message continues: the update started no item.
    piece(" Done."),
    ["tool.call", { id: "c2", kind: "read" }],
    piece("Next.", true),
  );
  expect(items).toEqual([
    {
      type: "tool_call",
      id: "c1",
      title: "bash",
      kind: "execute",
      input: {},
      status: "completed",
      output: "done",
    },
    { type: "message", text: "Running it. Done." },
    { type: "tool_call", id: "c2", kind: "read" },
    { type: "message", text: "Next." },
  ]);
});

it("keeps the plan where it began, as it last stood", () => {
  const items = said(
    ["plan.update", { entries: [{ content: "Look" }], note: "first" }],
    piece("Looking."),
    ["plan.update", { entries: [{ content: "Look" }, { content: "Fix" }] }],
  );
  expect(items).toEqual([
    { type: "plan", entries: [{ content: "Look" }, { content: "Fix" }] },
    { type: "message", text: "Looking." },
  ]);
});

it("names the MCP servers that the harness does not support", () => {
  const servers = [{ id: "m1", name: "docs", transport: "sse" }];
  expect(said(["mcp.unsupported", { servers }], piece("Hello."))).toEqual([
    { type: "mcp_unsupported", servers },
    { type: "message", text: "Hello." },
  ]);
});

it("puts how a request for approval ended into the request", () => {
  const options = [{ id: "once", name: "Allow once", kind: "allow_once" }];
  const items = said(
    ["approval.requested", { id: "1", tool_call: { id: "c1" }, options }],
    ["approval.requested", { id: "2", options }],
    ["approval.resolved", { id: "1", outcome: "selected", option_id: "once" }],
  );
  expect(items).toEqual([
    {
      type: "approval",
      id: "1",
      tool_call: { id: "c1" },
      options,
      outcome: "selected",
      option_id: "once",
    },
    { type: "approval", id: "2", options },
  ]);
});

it("tells a tool call from a request with the same ID", () => {
  const items = said(
    ["tool.call", { id: "1", kind: "read" }],
    ["approval.requested", { id: "1", options: [] }],
    ["tool.update", { id: "1", status: "completed" }],
  );
  expect(items).toEqual([
    { type: "tool_call", id: "1", kind: "read", status: "completed" },
    { type: "approval", id: "1", options: [] },
  ]);
});

it("begins anew when the events of the turn come again", () => {
  expect(
    said(
      piece("Hel", true),
      ["tool.call", { id: "1", kind: "read" }],
      ["turn.rewound", {}],
      ["turn.started", {}],
      piece("Hel", true),
      piece("lo"),
      ["tool.call", { id: "1", kind: "read" }],
    ),
  ).toEqual([
    { type: "message", text: "Hello" },
    { type: "tool_call", id: "1", kind: "read" },
  ]);
  expect(add(NOTHING, "turn.rewound", {})).toBe(NOTHING);
});

it("returns the same after an event that is not of an item", () => {
  const before = add(NOTHING, ...piece("Hello"));
  expect(add(before, "turn.started", {})).toBe(before);
  expect(add(before, "session.update", { title: "A title" })).toBe(before);
  expect(add(before, "turn.completed", { stop_reason: "end_turn" })).toBe(
    before,
  );
});

it("changes nothing of what it was given", () => {
  const frozen = (so: Said): Said => {
    for (const item of so.items) Object.freeze(item);
    Object.freeze(so.items);
    return Object.freeze(so);
  };
  let so = NOTHING;
  const events: Event[] = [
    piece("a", true),
    piece("b"),
    ["tool.call", { id: "c1" }],
    ["tool.update", { id: "c1", status: "completed" }],
    ["plan.update", { entries: [] }],
    ["plan.update", { entries: [{ content: "x" }] }],
    ["approval.requested", { id: "1" }],
    ["approval.resolved", { id: "1", outcome: "cancelled" }],
  ];
  for (const [type, data] of events) so = frozen(add(so, type, data));
  expect(so.items.length).toBe(4);
});

it("goes on from what the record of a turn has", () => {
  const created = {
    version: "1.0",
    createSurface: { surfaceId: "s1", catalogId: "c1" },
  };
  const turn = {
    items: [
      { type: "thought", text: "Hm." },
      { type: "surface", id: "s1", messages: [created], asked: true },
      { type: "surface", id: "s2", messages: [created], asked: true },
      { type: "message", text: "Hel" },
    ],
    // The agent waits on one of the surfaces.
    surfaces: ["s2"],
  } as Turn;
  const so = recorded(turn);
  expect(so.items).toEqual([
    turn.items![0],
    turn.items![1],
    { ...turn.items![2], waiting: true },
    turn.items![3],
  ]);
  // A piece continues the turn's last item unless it begins one.
  expect(add(so, ...piece("lo")).items.at(-1)).toEqual({
    type: "message",
    text: "Hello",
  });
  expect(add(so, ...piece("Next.", true)).items.at(-1)).toEqual({
    type: "message",
    text: "Next.",
  });
  // A turn without items has said nothing yet.
  expect(recorded({ surfaces: ["s1"] } as Turn)).toEqual(NOTHING);
});

// The tests below run against the mock backend, at an address of its own.
beforeAll(() => {
  prefs.set("mock.speed", "0");
  reach("http://api.example.test");
});

// talking signs in as Alice and returns one of Storefront's agents, by its
// slug, and a new session of it.
async function talking(slug: string) {
  authorize("alice");
  const { projects } = await api.get<{
    projects: { id: string; slug: string }[];
  }>("/v1/projects");
  const project = projects.find((each) => each.slug === "storefront")!;
  const { agents } = await api.get<{ agents: { id: string; slug: string }[] }>(
    `/v1/projects/${project.id}/agents`,
  );
  const agent = agents.find((each) => each.slug === slug)!.id;
  const session = await api.post<{ id: string }>(
    `/v1/agents/${agent}/sessions`,
    { title: "Assembled" },
  );
  return { agent, session: session.id };
}

// followed follows a turn until its stream ends, and returns what the turn
// has said and done by then: what the stream's turn had, with what the
// events after it added.
function followed(agent: string, turn: string) {
  return new Promise<Said>((resolve, reject) => {
    let so = NOTHING;
    a2a.follow(agent, turn, {
      onTurn: (told) => {
        so = recorded(told);
      },
      onEvent: (event) => {
        so = add(so, event.type, event.data);
      },
      onEnd: () => resolve(so),
      onError: reject,
    });
  });
}

it("assembles what the API records of the turn", async () => {
  // The two harnesses shape their tool calls differently.
  for (const slug of ["reviewer", "docs-writer"]) {
    const { agent, session } = await talking(slug);
    // The turn waits in the queue first, so that its stream tells all that
    // the agent does. A message that is not a question makes the mock
    // agents use their tools.
    (await backend()).mock.scenario = "queue";
    const turn = await a2a.send(
      agent,
      session,
      "Note down that the checkout total rounds twice, and run the tests.",
    );
    const so = await followed(agent, turn.id);
    const record = await a2a.turn(agent, turn.id);
    expect(record.state).toBe("completed");
    expect(record.items!.length).toBeGreaterThan(4);
    expect(so.items).toEqual(record.items);
  }
});

// rollout sends a new session a message for which the mock agents draw a
// rollout form and wait on it, and returns the turn with what it has said
// and done when its stream ends there.
async function rollout() {
  const { agent, session } = await talking("backend-engineer");
  (await backend()).mock.scenario = "queue";
  const turn = await a2a.send(agent, session, "Roll out 4.2.");
  return { agent, turn, so: await followed(agent, turn.id) };
}

it("records that the agent waited on a surface, but not whether it waits", async () => {
  const { agent, turn, so } = await rollout();
  // The stream tells that the agent waits, and so does the turn of a
  // stream that begins then.
  const waits = { type: "surface", id: "rollout_1", waiting: true };
  expect(so.items.at(-1)).toMatchObject({ ...waits, asked: true });
  expect((await followed(agent, turn.id)).items).toEqual(so.items);
  await a2a.answer(agent, turn.id, "rollout_1", { text: "Not yet" });
  await a2a.cancel(agent, turn.id).catch(() => {});
  const record = await a2a.turn(agent, turn.id);
  const surface = record.items!.find((item) => item.type === "surface");
  expect(surface).toMatchObject({ asked: true });
  expect(surface).not.toHaveProperty("waiting");
  expect(record.items!.find((item) => item.type === "answer")).toMatchObject({
    surface: "rollout_1",
    text: "Not yet",
  });
});

it("ends the call that waits on a surface when its turn is stopped", async () => {
  const { agent, turn } = await rollout();
  const stopped = await a2a.cancel(agent, turn.id);
  expect(stopped.state).toBe("cancelled");
  // The surface no longer waits.
  expect(stopped.surfaces ?? []).toEqual([]);
  const surface = recorded(stopped).items.find(
    (item) => item.type === "surface",
  );
  expect(surface).toMatchObject({ asked: true });
  expect(surface).not.toHaveProperty("waiting");
});

it("puts the messages of a surface together, with the answers on it in their order", () => {
  const created = {
    version: "1.0",
    createSurface: { surfaceId: "s1", catalogId: "c1" },
  };
  const changed = {
    version: "1.0",
    updateDataModel: { surfaceId: "s1", path: "/total", value: 412 },
  };
  const action = { name: "go", context: { name: "Ada" } };
  expect(
    said(
      ["surface.update", { id: "s1", message: created }],
      piece("Look."),
      ["surface.waiting", { id: "s1" }],
      [
        "surface.answered",
        { id: "s1", text: "Go", action, data: { name: "Ada" }, by: "u1" },
      ],
      ["surface.update", { id: "s1", message: changed }],
    ),
  ).toEqual([
    {
      type: "surface",
      id: "s1",
      // The data that the person sent becomes the surface's data.
      messages: [
        created,
        {
          version: "1.0",
          updateDataModel: {
            surfaceId: "s1",
            path: "/",
            value: { name: "Ada" },
          },
        },
        changed,
      ],
      waiting: false,
      asked: true,
    },
    { type: "message", text: "Look." },
    { type: "answer", surface: "s1", text: "Go", action, by: "u1" },
  ]);
});

it("stops a surface waiting when its call ends without an answer", () => {
  const created = {
    version: "1.0",
    createSurface: { surfaceId: "s1", catalogId: "c1" },
  };
  expect(
    said(
      ["surface.update", { id: "s1", message: created }],
      ["surface.waiting", { id: "s1", request: "1" }],
      ["surface.cancelled", { id: "s1", request: "1" }],
    ),
  ).toEqual([
    {
      type: "surface",
      id: "s1",
      messages: [created],
      waiting: false,
      asked: true,
    },
  ]);
});
