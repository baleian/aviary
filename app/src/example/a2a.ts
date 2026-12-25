// The agents of the example installation over the A2A protocol, as the API
// serves them over HTTP+JSON. An agent thinks for a moment, runs a command
// and says what it was told: enough to see a turn run.
import { actsIn, manages } from "../shell/roles.ts";
import { CATALOG } from "../a2ui/shown.ts";
import {
  type Approval,
  type Message,
  type Part,
  type Person,
  type Session,
  type SurfaceRequest,
  type Turn,
  titleOf,
} from "../client/api.ts";
import { after, ended, type TurnEvent, unanswered } from "../client/turn.ts";
import { asks, giveWork, takeWork } from "./background.ts";
import { changed, happened, inUse } from "./events.ts";
import { agents, id, me, sequence } from "./installation.ts";
import { serversOf, sessions, turns } from "./sessions.ts";
import { work } from "./work.ts";

const ACTIVITY =
  "https://github.com/baleian/aviary/blob/main/docs/src/content/docs/reference/extensions/activity/v1.md";
const A2UI = "https://a2ui.org/a2a-extension/a2ui/v1.0";

// How long an agent takes between two things that it tells, in
// milliseconds, and whether its turns are held before they end. A test that
// needs a turn to last gives it time, or holds it.
export const pacing = {
  ms: import.meta.env.MODE === "test" ? 0 : 45,
  held: false,
};

// The turns that were told to stop, for each session the turn that runs,
// which the next one waits for, and the streams of each turn: each is told
// what happens in the turn, and null once the turn has ended.
const stopped = new Set<string>();
const running = new Map<string, Promise<void>>();
const streams = new Map<string, Set<(response: object | null) => void>>();

// Turns keep running after the client disconnects. Before replacing the
// example data, wait for those turns and any replies to finish.
const pending = new Set<Promise<void>>();

function track(work: Promise<void>) {
  const done = work.finally(() => pending.delete(done));
  pending.add(done);
  return done;
}

export async function resetTurns() {
  pacing.ms = 0;
  pacing.held = false;
  while (pending.size) await Promise.all(pending);
  running.clear();
  stopped.clear();
  streams.clear();
}

const states = {
  queued: "TASK_STATE_SUBMITTED",
  running: "TASK_STATE_WORKING",
  completed: "TASK_STATE_COMPLETED",
  failed: "TASK_STATE_FAILED",
  cancelled: "TASK_STATE_CANCELED",
  expired: "TASK_STATE_REJECTED",
};

const now = () => new Date().toISOString();
const pause = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));
const refused = (status: number, message: string) =>
  Response.json({ error: { code: status, message } }, { status });

// Answers a request to an agent, or with null if the request is to
// another address.
export function converse(url: URL, init?: RequestInit): Response | null {
  const asked = /^\/a2a\/agents\/([^/]+)(\/.*)?$/.exec(url.pathname);
  if (!asked) return null;
  const agent = agents.find((other) => other.id === asked[1]);
  if (!agent) return refused(404, "no such agent");
  const address = url.origin + url.pathname.slice(0, -(asked[2] ?? "").length);
  const path = asked[2] ?? "";
  const method = init?.method ?? "GET";
  if (path === "/.well-known/agent-card.json") {
    return Response.json({
      name: agent.name,
      description: agent.description ?? "",
      version: "1",
      supportedInterfaces: [
        { url: address, protocolBinding: "HTTP+JSON", protocolVersion: "1.0" },
      ],
      capabilities: {
        streaming: true,
        extensions: [
          { uri: ACTIVITY },
          ...(agent.a2ui
            ? [{ uri: A2UI, params: { supportedCatalogIds: [CATALOG] } }]
            : []),
        ],
      },
      defaultInputModes: ["text/plain"],
      defaultOutputModes: ["text/plain"],
      skills: [],
    });
  }
  if (path === "/message:stream" && method === "POST") {
    const { message } = JSON.parse(String(init!.body)) as {
      message: Pick<Message, "parts" | "metadata" | "referenceTaskIds"> & {
        contextId?: string;
        taskId?: string;
      };
    };
    const text = message.parts.flatMap((part) => part.text ?? []).join("\n");
    // A message to a task answers what the task asks: on a surface on
    // which the agent waits, or else one of the options of a request.
    if (message.taskId) {
      const turn = found(message.taskId);
      if (turn && !actsIn(me, sessionOf(turn.id)))
        return refused(403, "Only the owner can answer.");
      const target = message.parts
        .map(
          (part) =>
            (part.data as { surface?: SurfaceRequest } | undefined)?.surface,
        )
        .find(Boolean);
      if (target) {
        if (
          !turn?.surface_requests?.some(
            (q) => q.id === target.id && q.request === target.request,
          )
        ) {
          return refused(400, "The surface no longer waits for this answer.");
        }
        return reply(turn, target, text.trim(), message, init?.signal);
      }
      const chosen = (
        message.parts.find((part) => part.data)?.data as
          { option?: string } | undefined
      )?.option;
      return answer(message.taskId, chosen ?? text.trim(), init?.signal);
    }
    const session = sessions.find((s) => s.id === message.contextId);
    if (session && !actsIn(me, session))
      return refused(403, "Only the owner can send messages.");
    const sender = { issuer: me.issuer!, subject: me.subject!, name: me.name };
    return stream(
      begin(agent.id, message.contextId, message, sender),
      init?.signal,
    );
  }
  const of = /^\/tasks\/([^/:]+)(:subscribe|:cancel)?$/.exec(path);
  const turn = of && found(of[1]!);
  if (!of || !turn) return refused(404, "no such task");
  if (of[2] === ":cancel" && method === "POST") {
    if (!manages(me, sessionOf(turn.id)))
      return refused(403, "Only the owner or an administrator can cancel.");
    stopped.add(turn.id);
    return Response.json({
      ...task(turn),
      status: { state: states.cancelled },
    });
  }
  // The protocol's clients ask for a stream with either method. A stream
  // tells an error as what it has to tell.
  if (of[2] === ":subscribe") {
    if (!ended(turn)) return stream(turn, init?.signal);
    const error = { code: 400, message: "the task has ended" };
    return new Response(`data: ${JSON.stringify({ error })}\n\n`, {
      headers: { "content-type": "text/event-stream" },
    });
  }
  if (!of[2] && method === "GET") return Response.json(task(turn));
  return refused(404, "no such operation");
}

// Sends the text to the session as another client would, by whom it says,
// and returns the turn that it begins.
export function say(session: string, text: string, by: Person): Turn {
  const { agent_id } = sessions.find((other) => other.id === session)!;
  return begin(agent_id, session, { parts: [{ text }] }, by);
}

// Answers what the turn asks with the option, as another client would.
export function decide(turn: string, option: string) {
  void answer(turn, option);
}

// The session of a turn, and the turn as it is now.
function sessionOf(turn: string): Session {
  return sessions.find((session) =>
    turns.get(session.id)?.some((other) => other.id === turn),
  )!;
}

function found(turn: string): Turn | undefined {
  for (const told of turns.values()) {
    const had = told.find((other) => other.id === turn);
    if (had) return had;
  }
  return undefined;
}

// The task of a turn: the turn's record, without its message, which the
// task's history has. A turn that waits for a person lists what it asks.
function task(turn: Turn) {
  const { message, waiting, ...record } = turn;
  const session = sessionOf(turn.id);
  return {
    id: turn.id,
    contextId: session.id,
    status: {
      state: waiting ? "TASK_STATE_INPUT_REQUIRED" : states[turn.state],
      timestamp: now(),
    },
    history: [message],
    metadata: {
      [ACTIVITY]: {
        ...record,
        session_id: session.id,
        initial_message_id: message.messageId,
        ...(waiting && { approvals: asked(turn) }),
      },
    },
  };
}

// Keeps the turn as it is now, and its session as the turn leaves it.
function keep(turn: Turn): Turn {
  const session = sessionOf(turn.id);
  const told = turns.get(session.id)!;
  told[told.findIndex((other) => other.id === turn.id)] = turn;
  const newest = told.at(-1)!;
  session.active_at = newest.created_at;
  session.sandbox =
    session.background || told.some((other) => other.state === "running")
      ? "awake"
      : "asleep";
  const { message: _, items: __, sender: ___, ...last } = newest;
  session.last_turn = last;
  const waiting = told.find((other) => other.waiting && !ended(other));
  if (waiting) session.waiting_turn_id = waiting.id;
  else delete session.waiting_turn_id;
  asks(session, waiting);
  changed(session);
  return turn;
}

// Begins a turn of the session, or of a new one of the agent, with the
// message that the person sent: its texts, the files that it names, and a
// button that they pressed on a surface of an earlier turn. It returns the
// turn, which runs whether or not a stream follows it.
function begin(
  agent: string,
  context: string | undefined,
  { parts, metadata, referenceTaskIds }: Omit<Message, "messageId" | "role">,
  sender: Person,
): Turn {
  let session = sessions.find((other) => other.id === context);
  if (!session) {
    session = {
      id: id(7, 0, sequence.opened++),
      agent_id: agent,
      title: titleOf({ parts }),
      created_at: now(),
      active_at: now(),
      owner: sender,
      ...serversOf(agents.find((other) => other.id === agent)!),
    };
    sessions.push(session);
    turns.set(session.id, []);
  }
  const told = turns.get(session.id)!;
  const turn: Turn = {
    id: id(8, 0, sequence.opened++),
    seq: (told.at(-1)?.seq ?? 0) + 1,
    state: "queued",
    created_at: now(),
    sender,
    message: {
      messageId: id(9, 0, sequence.opened++),
      role: "ROLE_USER",
      parts: parts.map(({ text, url, data, filename, mediaType }) => ({
        ...(text !== undefined && { text }),
        ...(url !== undefined && { url }),
        ...(data !== undefined && { data }),
        ...(filename && { filename }),
        ...(mediaType && { mediaType }),
      })),
      ...(metadata && { metadata }),
      ...(referenceTaskIds?.length && { referenceTaskIds }),
    },
    items: [],
  };
  told.push(turn);
  keep(turn);
  happened(session.id, "task", { task: turn.id, seq: turn.seq, sender });
  // The agent says what it was told, and names the files that it got.
  const text = parts.flatMap((part) => part.text ?? []).join("\n");
  const files = parts.flatMap((part) =>
    part.url ? (part.filename ?? "") : [],
  );
  const got = files.length > 0 ? `, with ${files.join(" and ")}` : "";
  const did = pressed(parts) ? "pressed" : "said:";
  // The next turn of the session begins once this one has ended.
  running.set(
    session.id,
    track(run(turn.id, `${did} “${text}”${got}`, running.get(session.id))),
  );
  return turn;
}

// Tells the streams of the turn what happens in it, or with null that no
// more does.
function tell(turn: string, response: object | null) {
  for (const told of streams.get(turn) ?? []) told(response);
  if (response === null) streams.delete(turn);
}

// Has the event happen in the turn, with the times that a runner gives it, and
// tells the turn's streams.
function happen(turn: string, type: string, told: TurnEvent["data"] = {}) {
  const at = now();
  const data: TurnEvent["data"] = {
    ...told,
    ...(type === "tool.call" && { started_at: at }),
    ...((told.status === "completed" || told.status === "failed") && {
      ended_at: at,
    }),
  };
  const { state, waiting } = keep(after(found(turn)!, { type, data }, at));
  const event = {
    taskId: turn,
    contextId: sessionOf(turn).id,
    metadata: { [ACTIVITY]: { type, data } },
  };
  tell(
    turn,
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
      : {
          statusUpdate: {
            ...event,
            status: {
              state: waiting ? "TASK_STATE_INPUT_REQUIRED" : states[state],
              timestamp: now(),
            },
          },
        },
  );
}

// What the agent says, a word at a time.
function saying(text: string): [string, TurnEvent["data"]][] {
  return text
    .split(/(?<= )/)
    .map((piece, index) => [
      "message.delta",
      { text: piece, ...(index === 0 && { begins: true }) },
    ]);
}

// The requests of the turn that wait for a person.
function asked(turn: Turn): Approval[] {
  return (turn.items ?? []).filter(unanswered);
}

// Takes the option as the answer to what the turn asks, and answers with
// the stream of the turn's task as it goes on: the tool that was asked
// about is called if the option allows it.
function answer(
  id: string,
  option: string,
  signal?: AbortSignal | null,
): Response {
  const turn = found(id);
  const [request] = turn ? asked(turn) : [];
  const chosen = request?.options?.find(
    (other) => other.id === option || other.name === option,
  );
  if (!turn || !request || !chosen) {
    return refused(400, "the task waits for no such answer");
  }
  const person = { issuer: me.issuer!, subject: me.subject!, name: me.name };
  const answered = keep({
    ...turn,
    waiting: false,
    items: turn.items!.map((item) =>
      item === request ? { ...request, answered_by: person } : item,
    ),
  });
  const allowed = chosen.kind?.startsWith("allow") ?? false;
  const call = request.tool_call?.id;
  const work = (async () => {
    const steps: [string, TurnEvent["data"]][] = [
      [
        "approval.resolved",
        { id: request.id, outcome: "selected", option_id: chosen.id },
      ],
      ...(call
        ? ([
            [
              "tool.update",
              { id: call, status: allowed ? "completed" : "failed" },
            ],
          ] as [string, TurnEvent["data"]][])
        : []),
      ...saying(allowed ? "Done, as you allowed." : "I left it, as you said."),
    ];
    for (const [type, data] of steps) {
      await pause(pacing.ms);
      happen(id, type, data);
    }
    happen(id, "turn.completed", { stop_reason: "end_turn" });
    tell(id, null);
  })();
  void track(work);
  return stream(answered, signal);
}

// Whether the parts of a message report the press of a button on a surface.
function pressed(parts: Part[]): boolean {
  return parts.some(
    (part) =>
      part.mediaType === "application/a2ui+json" &&
      Array.isArray(part.data) &&
      part.data.some((message) => "action" in Object(message)),
  );
}

// Takes what the message says as the answer on the surface on which the
// turn waits, and answers with the stream of the turn's task as it goes
// on: the surface keeps the data that the person left on it, and the agent
// says what it got. A button ends the turn; words have the agent wait on
// the surface again, as one that changed it would.
function reply(
  turn: Turn,
  { id: surface, request }: SurfaceRequest,
  text: string,
  { parts, metadata }: Pick<Message, "parts" | "metadata">,
  signal?: AbortSignal | null,
): Response {
  const action = parts
    .flatMap((part) => (Array.isArray(part.data) ? part.data : []))
    .map((message) => (message as { action?: { name: string } }).action)
    .find((action) => action !== undefined);
  const model = metadata?.a2uiRendererDataModel as
    { surfaces?: Record<string, unknown> } | undefined;
  const left = model?.surfaces?.[surface];
  const answered = keep({ ...turn, waiting: false, surface_requests: [] });
  const work = (async () => {
    const steps: [string, TurnEvent["data"]][] = [
      [
        "surface.answered",
        {
          id: surface,
          request,
          ...(text && { text }),
          ...(action && { action }),
          ...(left !== undefined && { data: left }),
        },
      ],
      ...saying(
        `You ${action ? "pressed" : "said:"} “${text || action?.name}”. This is the example installation, so that is all that I do.`,
      ),
    ];
    for (const [type, data] of steps) {
      await pause(pacing.ms);
      happen(turn.id, type, data);
    }
    happen(
      turn.id,
      ...((action
        ? ["turn.completed", { stop_reason: "end_turn" }]
        : [
            "surface.waiting",
            { id: surface, request: String(Number(request) + 1) },
          ]) as [string, TurnEvent["data"]]),
    );
    tell(turn.id, null);
  })();
  void track(work);
  return stream(answered, signal);
}

// Runs the turn to its end, once the turn before it in its session has
// ended, and tells its streams what happens in it.
async function run(turn: string, said: string, before?: Promise<void>) {
  // A turn waits for the one before it, unless it is told to stop.
  let free = before === undefined;
  void before?.then(() => (free = true));
  while (!free && !stopped.has(turn)) await pause(5);
  // The session's sandbox wakes for the turn, and for its first turn a
  // new one starts.
  const session = sessionOf(turn);
  const first = turns.get(session.id)![0]!.id === turn;
  happened(session.id, "sandbox", {
    task: turn,
    state: first ? "starting" : "waking",
  });
  await pause(pacing.ms * 6);
  happened(session.id, "sandbox", {
    task: turn,
    state: stopped.has(turn) ? "ended" : "ready",
  });
  // The turn tells how much of the sandbox is in use while it runs.
  if (!stopped.has(turn)) happened(session.id, "resources", inUse);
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
        input: { command: "echo ok" },
      },
    ],
    [
      "tool.update",
      {
        id: "call-1",
        status: "completed",
        content: [{ type: "text", text: "ok\n" }],
      },
    ],
    ...saying(
      `You ${said}. This is the example installation, so that is all that I do.`,
    ),
  ];
  const played: [number, ...(typeof steps)[number]][] = /show your work/i.test(
    said,
  )
    ? work()
    : steps.map((step) => [1, ...step]);
  for (const [beats, type, data] of played) {
    await pause(pacing.ms * beats);
    if (stopped.has(turn)) break;
    if (type === "subagent.ended") {
      takeWork(session, turn, String(data.id));
      continue;
    }
    if (type === "subagent.started") {
      giveWork(session, found(turn)!, String(data.id));
    }
    happen(turn, type, data);
  }
  while (pacing.held && !stopped.has(turn)) await pause(5);
  takeWork(session, turn);
  // The example's one caller is who stops a turn.
  if (stopped.has(turn)) {
    happen(turn, "turn.cancelled", {
      by: { issuer: me.issuer!, subject: me.subject!, name: me.name },
      execution: found(turn)?.started_at ? "granted" : "not_granted",
    });
  } else {
    happen(turn, "turn.completed", {
      stop_reason: "end_turn",
      usage: {
        total_tokens: 20_260,
        input_tokens: 1200,
        output_tokens: 60,
        cached_read_tokens: 19_000,
      },
    });
    // The harness tells how full its context is as the turn ends.
    happened(session.id, "context", {
      used: 18_400 + 1_260 * found(turn)!.seq,
      size: 200_000,
    });
  }
  tell(turn, null);
}

// Answers with the stream of the turn's task: the task as it is, and then
// what happens in the turn until it has ended. A turn that has ended or
// waits for a person has no more to tell, and neither has one whose request
// was dropped.
function stream(turn: Turn, signal?: AbortSignal | null): Response {
  const encoder = new TextEncoder();
  let told: (response: object | null) => void;
  const body = new ReadableStream<Uint8Array>({
    start(stream) {
      const send = (response: object) =>
        stream.enqueue(encoder.encode(`data: ${JSON.stringify(response)}\n\n`));
      send({ task: task(turn) });
      if (ended(turn) || turn.waiting) return stream.close();
      told = (response) => (response ? send(response) : stream.close());
      streams.set(turn.id, (streams.get(turn.id) ?? new Set()).add(told));
      signal?.addEventListener("abort", () => {
        if (streams.get(turn.id)?.delete(told)) stream.error(signal.reason);
      });
    },
    cancel() {
      streams.get(turn.id)?.delete(told);
    },
  });
  return new Response(body, {
    headers: { "content-type": "text/event-stream" },
  });
}
