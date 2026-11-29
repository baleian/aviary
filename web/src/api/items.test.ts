import { beforeAll, expect, it } from "vitest";
import { prefs } from "../lib/prefs.ts";
import { api, authorize, isLast, type TurnEvent } from "./client.ts";
import { add, NOTHING, type Said } from "./items.ts";
import type { Turn } from "./types.ts";

type Event = [type: string, data: Record<string, unknown>];

// said returns a turn's items after the events.
const said = (...events: Event[]) =>
  events.reduce<Said>((so, [type, data]) => add(so, type, data), NOTHING).items;

const piece = (text: string, message?: string): Event => [
  "message.delta",
  { text, message_id: message },
];

it("joins the pieces of a message that follow each other", () => {
  expect(said(piece("Hel", "m1"), piece("lo", "m1"))).toEqual([
    { type: "message", text: "Hello" },
  ]);
  expect(said(piece("Hel"), piece("lo"))).toEqual([
    { type: "message", text: "Hello" },
  ]);
});

it("begins a new item with another message, and with a thought", () => {
  expect(
    said(
      piece("One.", "m1"),
      piece("Two.", "m2"),
      ["thought.delta", { text: "Hm.", message_id: "m2" }],
      piece("Three.", "m2"),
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
    piece("Running it.", "m1"),
    ["tool.update", { id: "c1", status: "completed", output: "done" }],
    // The message continues: the update started no item.
    piece(" Done.", "m1"),
    ["tool.call", { id: "c2", kind: "read" }],
    piece("Next.", "m1"),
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
      piece("Hel", "m1"),
      ["tool.call", { id: "1", kind: "read" }],
      ["turn.rewound", {}],
      ["turn.started", {}],
      piece("Hel", "m1"),
      piece("lo", "m1"),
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
    piece("a", "m1"),
    piece("b", "m1"),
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

beforeAll(() => {
  prefs.set("mock.speed", "0");
});

it("assembles what the API records of the turn", async () => {
  authorize("alice");
  const { projects } = await api.get<{
    projects: { id: string; slug: string }[];
  }>("/v1/projects");
  const project = projects.find((each) => each.slug === "storefront")!;
  const { agents } = await api.get<{ agents: { id: string; slug: string }[] }>(
    `/v1/projects/${project.id}/agents`,
  );
  for (const slug of ["reviewer", "docs-writer"]) {
    // The two harnesses shape their tool calls differently.
    const agent = agents.find((each) => each.slug === slug)!;
    const session = await api.post<{ id: string }>(
      `/v1/agents/${agent.id}/sessions`,
      { title: "Assembled" },
    );
    // A message that is not a question makes the mock agents use their
    // tools.
    const turn = await api.post<Turn>(`/v1/sessions/${session.id}/messages`, {
      text: "Note down that the checkout total rounds twice, and run the tests.",
    });
    const events: TurnEvent[] = [];
    const ended = new Promise<void>((resolve) => {
      api.events(turn.id, {
        onEvent: (event) => {
          events.push(event);
          if (event.type.startsWith("turn.") && event.type !== "turn.started")
            resolve();
        },
      });
    });
    await ended;
    const record = await api.get<Turn>("/v1/turns/" + turn.id);
    expect(record.state).toBe("completed");
    expect(record.items!.length).toBeGreaterThan(4);
    expect(
      said(...events.map((event): Event => [event.type, event.data])),
    ).toEqual(record.items);
  }
});

// rollout sends a new session a message for which the mock agents draw a
// rollout form and wait on it. It calls onWait when they wait, and returns
// the turn with its events once the turn has ended.
async function rollout(onWait: (turn: Turn, event: TurnEvent) => void) {
  authorize("alice");
  const { projects } = await api.get<{
    projects: { id: string; slug: string }[];
  }>("/v1/projects");
  const project = projects.find((each) => each.slug === "storefront")!;
  const { agents } = await api.get<{ agents: { id: string }[] }>(
    `/v1/projects/${project.id}/agents`,
  );
  const session = await api.post<{ id: string }>(
    `/v1/agents/${agents[0].id}/sessions`,
    { title: "Rollout" },
  );
  const turn = await api.post<Turn>(`/v1/sessions/${session.id}/messages`, {
    text: "Roll out 4.2.",
  });
  const events: TurnEvent[] = [];
  await new Promise<void>((resolve) => {
    api.events(turn.id, {
      onEvent: (event) => {
        events.push(event);
        if (event.type === "surface.waiting") onWait(turn, event);
        if (isLast(event.type)) resolve();
      },
    });
  });
  return { turn, events };
}

it("records that the agent waited on a surface, but not whether it waits", async () => {
  const { turn } = await rollout(
    (turn, event) =>
      void api.post(`/v1/turns/${turn.id}/surfaces/${event.data.id}/answer`, {
        text: "Not yet",
      }),
  );
  const record = await api.get<Turn>("/v1/turns/" + turn.id);
  const surface = record.items!.find((item) => item.type === "surface");
  expect(surface).toMatchObject({ asked: true });
  expect(surface).not.toHaveProperty("waiting");
});

it("ends the call that waits on a surface when its turn is stopped", async () => {
  const { events } = await rollout(
    (turn) => void api.post(`/v1/turns/${turn.id}/cancel`),
  );
  const of = (type: string) =>
    events.filter((event) => event.type === type).map((event) => event.data);
  const call = { id: "rollout_1", request: "1" };
  expect(of("surface.waiting")).toEqual([call]);
  expect(of("surface.cancelled")).toEqual([call]);
  expect(events.at(-1)!.type).toBe("turn.cancelled");
  // The surface no longer waits, as the web UI follows the turn.
  const items = said(...events.map((event): Event => [event.type, event.data]));
  expect(items.find((item) => item.type === "surface")).toMatchObject({
    waiting: false,
    asked: true,
  });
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
