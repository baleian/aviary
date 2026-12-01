import { afterAll, expect, it, vi } from "vitest";
import { ACTIVITY } from "../a2a";

// The mock's timers run on the clock of the test. It puts idle sandboxes to
// sleep now and then, which is not what the test is about.
vi.useFakeTimers();
vi.spyOn(globalThis, "setInterval").mockReturnValue(0 as never);
// @ts-expect-error The mock is JavaScript, and has no types.
const { mock, request, reset } = await import("./backend.js");

afterAll(() => {
  vi.restoreAllMocks();
  vi.useRealTimers();
});

type Turn = {
  id: string;
  state: string;
  items: { type: string }[];
  approvals?: unknown[];
  surfaces?: string[];
};
type Task = { status: { state: string }; metadata: Record<string, Turn> };
type Session = { agent: string; id: string; sandbox?: string; tasks: Task[] };

const ask = (method: string, path: string, body: unknown = null) =>
  request(method, path, { token: "alice", body }).body;
const tell = (agent: string, message: object) =>
  ask("POST", `/a2a/agents/${agent}/message:send`, {
    message: { messageId: crypto.randomUUID(), role: "ROLE_USER", ...message },
  });

// sessions returns every session of the example data with its agent and its
// turns, as the API tells them.
function sessions() {
  const all: Session[] = [];
  for (const project of ask("GET", "/v1/projects").projects) {
    const agents = ask("GET", `/v1/projects/${project.id}/agents`).agents;
    for (const agent of agents) {
      const listed = ask("GET", `/v1/agents/${agent.id}/sessions?limit=100`);
      for (const { id, sandbox } of listed.sessions) {
        const { tasks } = ask(
          "GET",
          `/a2a/agents/${agent.id}/tasks?contextId=${id}&pageSize=100&includeArtifacts=true`,
        );
        all.push({ agent: agent.id, id, sandbox, tasks });
      }
    }
  }
  return all;
}

// told returns what the API tells of the data, without the times and the IDs
// that differ each time: the sandbox of each session, and the state of each
// turn with the kinds of its items and what it waits for.
function told() {
  return sessions().map((session) => [
    session.id,
    session.sandbox,
    session.tasks.map((task) => {
      const turn = task.metadata[ACTIVITY];
      return [
        turn.id,
        turn.state,
        task.status.state,
        turn.items.map((item) => item.type),
        turn.approvals?.length ?? 0,
        turn.surfaces ?? [],
      ];
    }),
  ]);
}

it("is the example data again after a reset, whatever it had put off", async () => {
  mock.speed = 0.01;
  // afresh resets the data, and waits until its example turns have come to
  // where they wait.
  const afresh = async () => {
    reset();
    await vi.advanceTimersByTimeAsync(1);
  };
  await afresh();
  const all = sessions();
  // A session whose sandbox sleeps, and the example turn that waits for an
  // approval. The example data has them with the same IDs each time.
  const idle = all.find((session) => session.sandbox === "asleep")!;
  const asks = (task: Task) => task.metadata[ACTIVITY].approvals?.length;
  const asking = all.find((session) => session.tasks.some(asks))!;
  const asked = asking.tasks.find(asks)!.metadata[ACTIVITY];
  const fresh = told();

  const hello = { contextId: idle.id, parts: [{ text: "Hello" }] };
  const cases: Record<string, () => void> = {
    // Its turn begins a moment after it is accepted.
    "a message that had just come": () => tell(idle.agent, hello),
    "a turn that waited in the queue": () => {
      mock.scenario = "queue";
      tell(idle.agent, hello);
    },
    // The turn goes on with what it asked for.
    "an example turn that had just got its approval": () =>
      tell(asking.agent, { taskId: asked.id, parts: [{ text: "once" }] }),
    // The turn stops half a second later.
    "an example turn that had just been told to stop": () =>
      ask("POST", `/a2a/agents/${asking.agent}/tasks/${asked.id}:cancel`),
  };
  for (const [what, begin] of Object.entries(cases)) {
    await afresh();
    begin();
    reset();
    // Long enough for every timer of the data before to go off.
    await vi.advanceTimersByTimeAsync(2000);
    expect(told(), `after ${what}`).toEqual(fresh);
  }
});
