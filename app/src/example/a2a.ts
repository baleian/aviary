// The agents of the example installation over the A2A protocol, as the API
// serves them over HTTP+JSON. An agent thinks for a moment, runs a command
// and says what it was told: enough to see a turn run.
import type { Session, Turn } from "../client/api.ts";
import { after, type TurnEvent } from "../client/turn.ts";
import { agents, id, me } from "./installation.ts";
import { sessions, turns } from "./sessions.ts";

const ACTIVITY =
  "https://github.com/baleian/aviary/blob/main/docs/src/content/docs/reference/extensions/activity/v1.md";

// How long an agent takes between two things that it tells, in
// milliseconds. A test that needs a turn to last gives it time.
export const pacing = { ms: import.meta.env.MODE === "test" ? 0 : 45 };

// The turns that were told to stop, and for each session the turn that
// runs, which the next one waits for.
const stopped = new Set<string>();
const running = new Map<string, Promise<void>>();
let opened = 0;

const states = {
  queued: "TASK_STATE_SUBMITTED",
  running: "TASK_STATE_WORKING",
  completed: "TASK_STATE_COMPLETED",
  failed: "TASK_STATE_FAILED",
  cancelled: "TASK_STATE_CANCELED",
  expired: "TASK_STATE_REJECTED",
};

// Answers a request to an agent, or with null if the request is to
// another address.
export function converse(url: URL, init?: RequestInit): Response | null {
  const asked = /^\/a2a\/agents\/([^/]+)(\/.*)?$/.exec(url.pathname);
  if (!asked) return null;
  const agent = agents.find((other) => other.id === asked[1]);
  if (!agent) return Response.json({}, { status: 404 });
  const address = url.origin + url.pathname.slice(0, -(asked[2] ?? "").length);
  const [, path = ""] = /^(.*?)(?:\?|$)/.exec(asked[2] ?? "") ?? [];
  if (path === "/.well-known/agent-card.json") {
    return Response.json({
      name: agent.name,
      description: agent.description ?? "",
      version: "1",
      supportedInterfaces: [
        { url: address, protocolBinding: "HTTP+JSON", protocolVersion: "1.0" },
      ],
      capabilities: { streaming: true, extensions: [{ uri: ACTIVITY }] },
      defaultInputModes: ["text/plain"],
      defaultOutputModes: ["text/plain"],
      skills: [],
    });
  }
  if (path === "/message:stream" && init?.method === "POST") {
    const { message } = JSON.parse(String(init.body)) as {
      message: { contextId?: string; parts: { text?: string }[] };
    };
    const text = message.parts.map((part) => part.text ?? "").join("\n");
    return tell(agent.id, message.contextId, text);
  }
  const cancel = /^\/tasks\/([^/:]+):cancel$/.exec(path);
  if (cancel && init?.method === "POST") {
    stopped.add(cancel[1]!);
    return Response.json({
      id: cancel[1],
      status: { state: states.cancelled },
    });
  }
  return Response.json({}, { status: 404 });
}

// Begins a turn of the session, or of a new one, with the text, and
// answers with its stream.
function tell(agent: string, context: string | undefined, text: string) {
  const now = () => new Date().toISOString();
  let session = sessions.find((other) => other.id === context);
  if (!session) {
    session = {
      id: id(7, 0, opened++),
      agent_id: agent,
      created_at: now(),
      active_at: now(),
      owner: { issuer: me.issuer!, subject: me.subject!, name: me.name },
    } satisfies Session;
    sessions.push(session);
    turns.set(session.id, []);
  }
  const told = turns.get(session.id)!;
  let turn: Turn = {
    id: id(8, 0, opened++),
    seq: (told.at(-1)?.seq ?? 0) + 1,
    state: "queued",
    created_at: now(),
    sender: session.owner,
    message: {
      messageId: id(9, 0, opened++),
      role: "ROLE_USER",
      parts: [{ text }],
    },
    items: [],
  };
  told.push(turn);
  const keep = (next: Turn) => {
    told[told.indexOf(turn)] = next;
    turn = next;
    session.active_at = turn.created_at;
    session.sandbox = turn.state === "running" ? "awake" : "asleep";
    const { message: _, items: __, sender: ___, ...last } = turn;
    session.last_turn = last;
  };
  keep(turn);

  const encoder = new TextEncoder();
  const before = running.get(session.id);
  const body = new ReadableStream<Uint8Array>({
    async start(stream) {
      const send = (response: object) =>
        stream.enqueue(encoder.encode(`data: ${JSON.stringify(response)}\n\n`));
      const status = () => ({ state: states[turn.state], timestamp: now() });
      const happen = (type: string, data: TurnEvent["data"] = {}) => {
        keep(after(turn, { type, data }, now()));
        const event = {
          taskId: turn.id,
          contextId: session.id,
          metadata: { [ACTIVITY]: { type, data } },
        };
        send(
          type === "message.delta"
            ? {
                artifactUpdate: {
                  ...event,
                  artifact: {
                    artifactId: "response",
                    name: "response",
                    parts: [{ text: data.text }],
                  },
                  append: true,
                },
              }
            : { statusUpdate: { ...event, status: status() } },
        );
      };
      // Whether the turn goes on, after the time that a step takes.
      const goes = async () => {
        await new Promise((resolve) => setTimeout(resolve, pacing.ms));
        return !stopped.has(turn.id);
      };
      const { message: _, ...record } = turn;
      send({
        task: {
          id: turn.id,
          contextId: session.id,
          status: status(),
          metadata: { [ACTIVITY]: { ...record, session_id: session.id } },
        },
      });
      // A turn waits for the one before it in its session, unless it is
      // told to stop.
      let free = before === undefined;
      void before?.then(() => (free = true));
      while (!free && !stopped.has(turn.id)) {
        await new Promise((resolve) => setTimeout(resolve, 5));
      }
      const steps: [string, TurnEvent["data"]][] = [
        ["turn.started", {}],
        ["thought.delta", { text: "The person wants an answer", begins: true }],
        ["thought.delta", { text: " to what they said." }],
        [
          "tool.call",
          {
            id: "call-1",
            title: "echo ok",
            kind: "execute",
            status: "pending",
          },
        ],
        ["tool.update", { id: "call-1", status: "completed" }],
        ...`You said: “${text}”. This is the example installation, so that is all that I do.`
          .split(/(?<= )/)
          .map((piece, index): [string, TurnEvent["data"]] => [
            "message.delta",
            { text: piece, ...(index === 0 && { begins: true }) },
          ]),
      ];
      for (const [type, data] of steps) {
        if (!(await goes())) break;
        happen(type, data);
      }
      if (stopped.has(turn.id)) happen("turn.cancelled");
      else {
        happen("turn.completed", {
          stop_reason: "end_turn",
          usage: { total_tokens: 1260, input_tokens: 1200, output_tokens: 60 },
        });
      }
      stream.close();
    },
  });
  // The next turn of the session begins once this one has ended.
  running.set(
    session.id,
    (async () => {
      await before;
      while (turn.state === "queued" || turn.state === "running") {
        await new Promise((resolve) => setTimeout(resolve, 5));
      }
    })(),
  );
  return new Response(body, {
    headers: { "content-type": "text/event-stream" },
  });
}
