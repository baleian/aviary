// What goes on beside the turns in the sessions of the example: commands
// that run in the background, subagents, what they ask, and what an agent
// says by itself once they are done.
import {
  type Background,
  type Block,
  type Person,
  type Session,
  together,
  type Turn,
  type Work,
  type WorkApproval,
  type WorkEvent,
  type WorkEvents,
} from "../client/api.ts";
import { unanswered } from "../client/turn.ts";
import { actsIn, manages } from "../shell/roles.ts";
import { forbidden, notFound, refused } from "./answer.ts";
import { changed, happened } from "./events.ts";
import { id, me } from "./installation.ts";
import { drawings } from "./posters.ts";

// A work with its events, in order.
interface Kept {
  work: Work;
  events: WorkEvent[];
}

interface Beside {
  // In the order in which they began, responses too.
  kept: Kept[];
  approvals: WorkApproval[];
  tracked: boolean;
}

// What each session has, by its ID.
export const beside = new Map<string, Beside>();

const none: Beside = { kept: [], approvals: [], tracked: false };
const test = import.meta.env.MODE === "test";
const pause = (ms: number) =>
  new Promise((resolve) => setTimeout(resolve, test ? 0 : ms));
const now = () => new Date().toISOString();

const base64 = (text: string) =>
  btoa(String.fromCharCode(...new TextEncoder().encode(text)));

// Whether a response goes on with the turn that it follows, as the server
// tells: what ended since the last response, right before it, is all of that
// turn.
function goesOn(kept: Kept[], { turn_id, started_at }: Partial<Work>): boolean {
  const begins = Date.parse(started_at!);
  const last = kept.findLast(({ work }) => work.kind === "response");
  const from = Math.max(
    begins - 60_000,
    last ? Date.parse(last.work.started_at) : 0,
  );
  const ended = kept.filter(({ work }) => {
    const at = work.ended_at ? Date.parse(work.ended_at) : NaN;
    return work.kind !== "response" && at > from && at <= begins;
  });
  return (
    ended.length > 0 && ended.every(({ work }) => work.turn_id === turn_id)
  );
}

// A new work of the session, which begins after the others.
export function begin(session: string, work: Omit<Work, "id" | "state">): Kept {
  const of = beside.get(session)!;
  const at = [...beside.keys()].indexOf(session);
  const own = id(10, at, of.kept.length);
  const kept: Kept = {
    work: {
      id: own,
      state: work.ended_at ? "ended" : "running",
      ...(work.kind === "terminal" && { terminal_id: own }),
      ...(work.kind === "response" &&
        goesOn(of.kept, work) && { continues: true }),
      ...work,
    },
    events: [],
  };
  of.kept.push(kept);
  return kept;
}

// Adds an event to what the work did.
export function add(kept: Kept, type: string, data: Record<string, unknown>) {
  const seq = (kept.events.at(-1)?.seq ?? 0) + 1;
  kept.events.push({ seq, type, at: now(), data });
}

// What a command prints.
export function print(kept: Kept, ...lines: string[]) {
  add(kept, "terminal.output", {
    terminalId: kept.work.id,
    data: base64(lines.map((line) => `${line}\n`).join("")),
  });
}

// The call of the turn that ran the command, before what the agent said last,
// with what the agent told that the command is for. It ends as the command
// begins.
function ranBy(turn: Turn, { work }: Kept, description: string) {
  turn.items!.splice(-1, 0, {
    type: "tool_call",
    id: work.terminal_id!,
    kind: "execute",
    title: work.title,
    status: "completed",
    input: { command: work.title, description, run_in_background: true },
    content: [{ type: "terminal", terminal_id: work.terminal_id }],
    started_at: work.started_at,
    ended_at: work.started_at,
  });
}

// Where the turn gave the subagent its work, before what the agent said last.
function gaveBy(turn: Turn, { work }: Kept) {
  turn.items!.splice(-1, 0, { type: "subagent", id: work.subagent_id! });
}

// What a response took, most of it read again from the model's cache.
const usage = {
  total_tokens: 208_310,
  input_tokens: 1_840,
  output_tokens: 470,
  cached_read_tokens: 206_000,
};

// What an agent says, all of a message.
function say(kept: Kept, text: string) {
  add(kept, "message.delta", {
    text,
    message_id: `message-${kept.events.length}`,
  });
}

function call(kept: Kept, kind: string, title: string, printed?: string) {
  const id = `call-${kept.events.length}`;
  add(kept, "tool.call", { id, kind, title, status: "in_progress" });
  if (printed === undefined) return id;
  add(kept, "tool.update", {
    id,
    status: "completed",
    content: [{ type: "text", text: printed }],
  });
  return id;
}

// Tells those that follow the session how the work is now.
export function told(session: Session, { work }: Kept) {
  summed(session);
  happened(session.id, "work", work);
  changed(session);
}

// Has a turn that goes on give work to a subagent, which is called by its ID.
export function giveWork(session: Session, turn: Turn, title: string) {
  if (!beside.has(session.id)) {
    beside.set(session.id, { kept: [], approvals: [], tracked: true });
  }
  const kept = begin(session.id, {
    kind: "subagent",
    title,
    description: "Explore",
    turn_id: turn.id,
    turn_seq: turn.seq,
    subagent_id: title,
    started_at: now(),
    cancellable: true,
  });
  call(kept, "search", `grep -rn "${title}" .`, "3 files");
  told(session, kept);
}

// Ends the work that the turn gave to the subagent, or to all of them.
export function takeWork(session: Session, turn: string, id?: string) {
  for (const kept of beside.get(session.id)?.kept ?? []) {
    const { turn_id, subagent_id, ended_at } = kept.work;
    if (ended_at || turn_id !== turn || (id && subagent_id !== id)) continue;
    say(kept, "Nothing else reads it.");
    delete kept.work.cancellable;
    Object.assign(kept.work, {
      state: "ended",
      stop_reason: "end_turn",
      ended_at: now(),
    });
    told(session, kept);
  }
}

// Keeps what the session asks first, in short: what the turn does that waits,
// or else its background work.
export function asks(session: Session, turn?: Turn) {
  const request = turn
    ? turn.items?.find(unanswered)
    : beside.get(session.id)?.approvals.find((one) => !one.option_id);
  if (request) {
    const { kind, title, input } = request.tool_call ?? {};
    const { description } = (input ?? {}) as { description?: string };
    session.waiting_for = {
      kind: "approval",
      ...(kind && { tool_kind: kind }),
      ...(title && { title: title.slice(0, 200) }),
      ...(description && { description }),
    };
  } else if (turn) {
    session.waiting_for = { kind: "surface" };
  } else {
    delete session.waiting_for;
  }
}

// How much goes on beside the session's turns.
function summed(session: Session) {
  if (!session.waiting_turn_id) asks(session);
  const { kept, approvals } = beside.get(session.id) ?? none;
  const open = kept.filter(({ work }) => !work.ended_at);
  const running = open.filter(({ work }) => work.kind !== "response").length;
  const waiting = approvals.filter((one) => !one.option_id).length;
  const responding = open.length > running;
  const background: Background = {
    ...(running && { running }),
    ...(waiting && { waiting }),
    ...(responding && { responding }),
  };
  if (open.length === 0 && !waiting) {
    delete session.background;
    return;
  }
  session.background = background;
  // Its sandbox stays awake for it.
  session.sandbox = "awake";
}

const services = [
  "billing",
  "catalog",
  "checkout",
  "inventory",
  "ledger",
  "mailer",
  "orders",
  "payments",
  "search",
  "shipping",
  "users",
  "webhooks",
];

// A session whose agent left a server, a watcher and its subagents running,
// after many that have ended.
function probes(session: Session, turns: Turn[]) {
  const [first, last] = [turns[0]!, turns.at(-1)!];
  const from = Date.parse(last.created_at);
  const after = (seconds: number) =>
    new Date(from + seconds * 1000).toISOString();
  const of = (turn: Turn) => ({ turn_id: turn.id, turn_seq: turn.seq });
  const start = (
    kind: Work["kind"],
    title: string,
    turn: Turn,
    seconds: number,
    more: Partial<Work> = {},
  ) => {
    const kept = begin(session.id, {
      kind,
      title,
      ...of(turn),
      started_at: after(seconds),
      ...(!more.ended_at && { cancellable: true }),
      ...(kind === "subagent" && { subagent_id: `agent-${title}` }),
      ...more,
    });
    if (kind === "terminal") {
      add(kept, "terminal.update", {
        terminalId: kept.work.id,
        command: title,
        cwd: "/workspace/shop",
      });
    } else if (kind === "subagent") {
      gaveBy(turn, kept);
    }
    return kept;
  };

  const server = start(
    "terminal",
    "npm run dev -- --host 0.0.0.0 --port 5173",
    first,
    -215,
  );
  ranBy(first, server, "Start the dev server of the admin");
  print(
    server,
    "",
    "> shop-admin@2.4.0 dev",
    "> vite --host 0.0.0.0 --port 5173",
    "",
    "  \x1b[32m\x1b[1mVITE\x1b[22m v8.4.0\x1b[39m  \x1b[2mready in \x1b[0m\x1b[1m412\x1b[22m ms",
    "",
    "  \x1b[32m➜\x1b[39m  \x1b[1mLocal\x1b[22m:   \x1b[36mhttp://localhost:\x1b[1m5173\x1b[22m/\x1b[39m",
  );
  for (const [at, service] of services.entries()) {
    const tested = start(
      "terminal",
      `go test ./services/${service}/... -run 'TestHealthz|TestReadiness' -count=1`,
      first,
      -200 + at * 3,
      { ended_at: after(-190 + at * 4) },
    );
    print(
      tested,
      ...(at === 4
        ? [
            "\x1b[31m--- FAIL: TestReadiness (0.02s)\x1b[0m",
            "    ready_test.go:31: got 200 before the queue was connected",
            "FAIL",
          ]
        : [`ok  \texample.com/shop/services/${service}\t0.${312 + at * 17}s`]),
    );
  }
  // One was stopped by someone else, and one was lost.
  const someone: Person = {
    issuer: me.issuer!,
    subject: "0e7a4c12-5b9d-4f60-8a31-000000000000",
    name: "Jiwoo Han",
  };
  const load = start(
    "terminal",
    "k6 run --vus 200 --duration 30m load/healthz.js",
    first,
    -150,
    {
      ended_at: after(-90),
      cancel: { at: after(-92), by: someone, confirm_by: after(-62) },
    },
  );
  print(load, "running (0m57.8s), 200/200 VUs, 91342 complete");
  const logs = start("terminal", "docker compose logs -f worker", first, -140, {
    ended_at: after(-60),
    state: "unknown",
    output_truncated: true,
  });
  print(logs, "worker-1  | level=debug msg=polled queue=orders jobs=0");

  const watcher = start(
    "terminal",
    "gotestsum --watch --format testname ./services/worker/...",
    last,
    12,
  );
  ranBy(last, watcher, "Watch the tests of the worker");
  print(
    watcher,
    "\x1b[32mPASS\x1b[0m services/worker.TestHealthz (0.01s)",
    "\x1b[32mPASS\x1b[0m services/worker.TestReadiness (0.03s)",
    "",
    "DONE 14 tests in 0.412s",
    "\x1b[2mWatching 3 directories. Use Ctrl-c to to stop a run or exit.\x1b[0m",
  );
  for (const [at, service] of services.slice(0, 8).entries()) {
    const title = `Check ${service} for a readiness probe`;
    const checked = start("subagent", title, last, 14 + at, {
      description: "Explore",
      ended_at: after(75 + at * 6),
      stop_reason: at === 6 ? "cancelled" : "end_turn",
    });
    review(checked, service);
    if (at === 6) continue;
    say(
      checked,
      `\`services/${service}/server.go\` serves \`/healthz\`, and answers 200 only once its queue is connected. Nothing to change.`,
    );
  }
  const search = start(
    "subagent",
    "Check search for a readiness probe",
    last,
    26,
    { description: "Explore" },
  );
  review(search, "search");
  add(search, "thought.delta", {
    text: "The index is warmed in a goroutine that nothing waits for, so the probe can answer before it is done.",
    message_id: "thinking",
  });
  call(search, "read", "Read services/search/warmup.go");
  const shipping = start(
    "subagent",
    "Review the probe of shipping against the runbook",
    last,
    27,
    { cancellable: false },
  );
  review(shipping, "shipping");

  const response = start("response", "", last, 128, {
    ended_at: after(141),
    usage,
  });
  say(
    response,
    "여덟 서비스의 점검이 끝났습니다. 일곱은 이미 준비 상태를 따로 알리고, `ledger`만 큐에 연결되기 전에 200을 돌려줍니다. 나머지 둘은 아직 보고 있습니다.",
  );
}

// What a subagent was told, and the first that it did.
function review(kept: Kept, service: string) {
  add(kept, "session.message", {
    messageId: `task-${kept.work.id}`,
    recipientSessionId: kept.work.subagent_id,
    content: [
      {
        type: "text",
        text: `Find how services/${service} answers /healthz. Say whether it answers before its queue is connected, and name the file and the line.`,
      },
    ],
  });
  call(
    kept,
    "search",
    `grep -rn healthz services/${service}`,
    `services/${service}/server.go:48:\tmux.HandleFunc("GET /healthz", s.healthz)`,
  );
  call(kept, "read", `Read services/${service}/server.go`, "package server");
}

// A session whose subagent waits for leave.
function triage(session: Session, turns: Turn[]) {
  const turn = turns.at(-1)!;
  const kept = begin(session.id, {
    kind: "subagent",
    title: "Find what the login tickets have in common",
    description: "Research",
    turn_id: turn.id,
    turn_seq: turn.seq,
    subagent_id: "agent-logins",
    started_at: turn.ended_at!,
    cancellable: true,
  });
  add(kept, "session.message", {
    messageId: "task-logins",
    recipientSessionId: kept.work.subagent_id,
    content: [
      { type: "text", text: "Find what the 15 login tickets have in common." },
    ],
  });
  say(kept, "All of them are from after 09:10. The status page may say why.");
  ask(session, kept.work.id, {
    id: "fetch-status",
    kind: "fetch",
    title: "Fetch https://status.example.com/history",
    input: { url: "https://status.example.com/history" },
  });
}

// Has a work of the session ask the owner before it makes the call.
export function ask(
  session: Session,
  work: string,
  tool_call: NonNullable<WorkApproval["tool_call"]>,
): WorkApproval {
  const of = beside.get(session.id)!;
  const kept = of.kept.find((one) => one.work.id === work)!;
  const options = [
    { id: "allow", name: "Allow once", kind: "allow_once" },
    { id: "reject", name: "Reject", kind: "reject_once" },
  ];
  add(kept, "tool.call", { ...tool_call, status: "pending" });
  add(kept, "approval.requested", {
    id: String(kept.events.length + 1),
    tool_call,
    options,
  });
  kept.work.state = "waiting";
  const approval: WorkApproval = {
    id: id(11, [...beside.keys()].indexOf(session.id), kept.events.length),
    work_id: work,
    asked_at: now(),
    tool_call,
    options,
  };
  of.approvals.push(approval);
  told(session, kept);
  happened(session.id, "approval", approval);
  return approval;
}

// A session whose agent waited for the pictures that it had drawn, and then
// got each of them and read it from where it was saved. What it was asked to
// draw next was done only after another message.
function posters(session: Session, turns: Turn[]) {
  const [first, second, last] = turns as [Turn, Turn, Turn];
  const after = (turn: Turn, seconds: number) =>
    new Date(Date.parse(turn.ended_at!) + seconds * 1000).toISOString();
  // The agent waits in the turn, and responds as the wait ends after another.
  const wait = (by: Turn, title: string, purpose: string, ended_at: string) => {
    const kept = begin(session.id, {
      kind: "terminal",
      title,
      turn_id: by.id,
      turn_seq: by.seq,
      started_at: after(by, -1),
      ended_at,
    });
    add(kept, "terminal.update", {
      terminalId: kept.work.id,
      command: title,
    });
    ranBy(by, kept, purpose);
  };
  const respond = (turn: Turn, from: number, to: number) => {
    const kept = begin(session.id, {
      kind: "response",
      turn_id: turn.id,
      turn_seq: turn.seq,
      started_at: after(turn, from),
      ended_at: after(turn, to),
      stop_reason: "end_turn",
      usage,
    });
    return {
      says: (text: string) => say(kept, text),
      uses: (tool: string, input: object, content: Block[]) =>
        add(kept, "tool.update", {
          id: `${tool}-${kept.events.length}`,
          kind: "other",
          title: `studio: ${tool}`,
          status: "completed",
          mcp: { server: id(3, 0, 1), slug: "studio", tool },
          input,
          content,
          output: content,
        }),
      reads: (path: string, content: Block[]) =>
        add(kept, "tool.update", {
          id: `read-${kept.events.length}`,
          kind: "read",
          title: `Read ${path}`,
          status: "completed",
          locations: [{ path }],
          content,
        }),
    };
  };
  const picture = (data: string) => ({
    type: "image",
    mimeType: "image/svg+xml",
    data,
  });
  const text = (text: string) => ({ type: "text", text });

  wait(first, "sleep 20", "Wait 20 seconds for the drawings", after(first, 19));
  const drawn = respond(first, 19, 31);
  drawn.uses("list_jobs", {}, [text("4 done, 0 left")]);
  drawn.says("All four are drawn. I'll get them.");
  for (const [filename, data] of drawings) {
    const path = `/home/workspace/posters/${filename}`;
    const got = [text(`Saved to: ${path}`), picture(data)];
    drawn.uses("get_image", { filename }, got);
    drawn.reads(path, [picture(data)]);
  }
  drawn.says(
    "Here are four ideas: **dawn**, **tide**, **forest** and **night**. Dawn reads best from afar, and night leaves the most room for the programme. Which one should I finish?",
  );

  wait(second, "sleep 300", "Wait 5 minutes for the print", after(last, 40));
  const print = respond(last, 40, 48);
  const [, dawn] = drawings[0]!;
  print.uses("get_image", { filename: "dawn-a1.svg", dpi: 300 }, [
    picture(dawn),
  ]);
  print.says("Dawn is ready for print: A1, 300 dpi, in `posters/dawn-a1.svg`.");
}

// Gives a session of the example what goes on beside its turns.
export function furnish(session: Session, turns: Turn[]) {
  const make = {
    "Add a /healthz probe to the worker": probes,
    "Sort this morning's tickets": triage,
    "Posters for the research day": posters,
  }[session.title ?? ""];
  if (!make) return;
  const kept: Kept[] = [];
  beside.set(session.id, { kept, approvals: [], tracked: true });
  make(session, turns);
  const used = kept.flatMap(({ work }) => work.usage ?? []);
  session.usage = together([session.usage, ...used]);
  summed(session);
  listed(session.id, turns);
}

// What the agent wrote in the session by itself.
export const followedBy = (session: string) =>
  (beside.get(session)?.kept ?? [])
    .map(({ work }) => work)
    .filter(({ kind }) => kind === "response");

// The last responses that follow a turn, in order, or those before one.
function following(session: string, turn: Turn, before = "~", limit = 10) {
  const all = (beside.get(session)?.kept ?? []).filter(
    ({ work }) =>
      work.kind === "response" && work.turn_id === turn.id && work.id < before,
  );
  return {
    follow_ups: all.slice(-limit).map(({ work, events }) => ({
      ...work,
      events: page(events, new URLSearchParams()),
    })),
    ...(all.length > limit && { earlier: true }),
  };
}

// How much a list of turns has of what followed them, the last first.
const room = 1 << 20;

// Lists the responses that follow each turn with it.
export function listed(session: string, turns: Turn[]) {
  let left = room;
  for (const turn of turns.toReversed()) {
    const { follow_ups, earlier } = following(session, turn);
    if (follow_ups.length === 0) continue;
    for (const work of follow_ups.toReversed() as Work[]) {
      left -= new Blob([JSON.stringify(work.events)]).size;
      if (left < 0) delete work.events;
    }
    turn.follow_ups = follow_ups;
    turn.earlier_follow_ups = earlier;
  }
}

// What a stream of the session's events begins with.
export function backgroundOf(session: Session) {
  const { kept, approvals, tracked } = beside.get(session.id) ?? none;
  const works = kept.map(({ work }) => work);
  return {
    work: works.filter((work) => work.kind !== "response" && !work.ended_at),
    approvals,
    tracked,
    response: works.findLast((work) => work.kind === "response"),
  };
}

// While a session is followed in a browser, what runs in it goes on.
export function goOn(session: Session, signal?: AbortSignal | null) {
  if (test || signal?.aborted || !beside.has(session.id)) return;
  let count = 0;
  const timer = setInterval(() => {
    count++;
    for (const kept of beside.get(session.id)?.kept ?? []) {
      const { kind, title, state } = kept.work;
      if (state !== "running") continue;
      if (kind === "terminal" && title?.startsWith("npm")) {
        const at = new Date().toTimeString().slice(0, 8);
        print(
          kept,
          `\x1b[2m${at}\x1b[0m \x1b[36m[vite]\x1b[39m \x1b[32mhmr update\x1b[39m \x1b[2m/src/probes/${services[count % services.length]}.tsx\x1b[0m`,
        );
      } else if (
        kind === "subagent" &&
        kept.work.cancellable &&
        count % 3 < 1
      ) {
        const service = services[(count / 3) % services.length]!;
        call(
          kept,
          "read",
          `Read services/${service}/ready.go`,
          "package ready",
        );
      }
    }
    happened(session.id, "output", {});
  }, 1500);
  signal?.addEventListener("abort", () => clearInterval(timer));
}

// How much a list has of each field of a call.
const large = 8 << 10;

const sizeOf = (value: unknown) => JSON.stringify(value)?.length ?? 0;

// The bytes of the file that a block has, if it has one.
function fileOf({ type, data, resource }: Block) {
  const held = type === "resource" ? resource?.blob : data;
  if (held !== undefined) {
    return Uint8Array.from(atob(held), (byte) => byte.charCodeAt(0));
  }
  return resource?.text && new TextEncoder().encode(resource.text);
}

// The event as a list has it, with the sizes of what that leaves out: of the
// files in a long content, in place of their bytes, and of long fields.
function shownOf({ data, ...event }: WorkEvent): WorkEvent {
  if (!event.type.startsWith("tool.")) return { ...event, data };
  const omitted: Record<string, number> = {};
  const fields = Object.entries(data).flatMap(([field, value]) => {
    const size = sizeOf(value);
    if (size <= large) return [[field, value]];
    if (field === "content") {
      const all = (value as Block[]).map((block) => {
        const { data: _bytes, resource, ...rest } = block;
        const file = fileOf(block);
        return file
          ? {
              ...rest,
              ...(resource && {
                resource: { uri: resource.uri, mimeType: resource.mimeType },
              }),
              size: file.length,
            }
          : block;
      });
      if (sizeOf(all) <= large) return [[field, all]];
      omitted[field] = size;
      const files = all.filter((_, at) => fileOf((value as Block[])[at]!));
      return files.length > 0 ? [[field, files]] : [];
    }
    omitted[field] = size;
    return [];
  });
  return {
    ...event,
    data: Object.fromEntries(fields) as WorkEvent["data"],
    ...(Object.keys(omitted).length > 0 && { omitted }),
  };
}

// The nth file in the content of the event, as the server sends it.
function mediaOf({ data }: WorkEvent, nth: number): Response {
  const files = ((data.content ?? []) as Block[]).filter(fileOf);
  const block = files[nth - 1];
  if (!block) return notFound("no such file");
  const type = block.mimeType ?? block.resource?.mimeType;
  return new Response(fileOf(block) as Uint8Array<ArrayBuffer>, {
    headers: { "content-type": type ?? "application/octet-stream" },
  });
}

// A page of the events, from the end unless the request names a position.
function page(events: WorkEvent[], asked: URLSearchParams): WorkEvents {
  const limit = Number(asked.get("limit") ?? 500);
  const after = asked.get("after");
  const before = Number(asked.get("before") ?? Infinity);
  const those = events.filter(({ seq }) =>
    after === null ? seq < before : seq > Number(after),
  );
  const shown = after === null ? those.slice(-limit) : those.slice(0, limit);
  return {
    events: structuredClone(shown.map(shownOf)),
    first: shown[0]?.seq,
    last: shown.at(-1)?.seq,
    ...(shown.length < those.length && { more: true }),
  };
}

// Attends to the requests about what goes on beside the turns of a session.
export function attendBeside(
  session: Session,
  turns: Turn[],
  url: URL,
  init?: RequestInit,
): Response | null {
  const asked = /^\/v1\/sessions\/[^/]+\/(.*)$/.exec(url.pathname)?.[1] ?? "";
  const [part, named, what, seq, , nth] = asked
    .split("/")
    .map(decodeURIComponent);
  const method = init?.method ?? "GET";
  const of = beside.get(session.id) ?? none;
  if (part === "turns" && what === "follow-ups") {
    const before = url.searchParams.get("before") ?? undefined;
    const turn = turns.find((other) => other.id === named);
    return turn
      ? Response.json(following(session.id, turn, before))
      : notFound("no such turn");
  }
  if (part === "approvals" && method === "POST") {
    const approval = of.approvals.find((other) => other.id === named);
    if (!approval) return notFound("no such approval");
    if (!actsIn(me, session)) return forbidden();
    const { option_id } = JSON.parse(String(init?.body)) as {
      option_id: string;
    };
    if (approval.option_id && approval.option_id !== option_id) {
      return refused(412, "changed", "the request has another answer");
    }
    approval.option_id = option_id;
    approval.answered_at = now();
    approval.confirm_by = new Date(Date.now() + 30_000).toISOString();
    summed(session);
    changed(session);
    void taken(session, turns, approval);
    return Response.json(approval);
  }
  if (part !== "work") return null;
  if (!named) {
    const told = { ...backgroundOf(session), response: undefined };
    if (url.searchParams.get("ended") !== "true") return Response.json(told);
    const before = url.searchParams.get("before");
    const ended = of.kept
      .map(({ work }) => work)
      .filter((work) => work.kind !== "response" && work.ended_at)
      .sort((a, b) => b.ended_at!.localeCompare(a.ended_at!));
    const from = ended.findIndex(({ id }) => id === before) + 1;
    const limit = Number(url.searchParams.get("limit") ?? 50);
    return Response.json({
      ...told,
      work: ended.slice(from, from + limit),
      total: ended.length,
    });
  }
  const kept = of.kept.find(({ work }) => work.id === named);
  if (!kept) return notFound("no such work");
  if (what === "events" && method === "GET") {
    if (!seq) return Response.json(page(kept.events, url.searchParams));
    const event = kept.events.find((other) => other.seq === Number(seq));
    if (!event) return notFound("no such event");
    return nth ? mediaOf(event, Number(nth)) : Response.json(event);
  }
  if (what === "cancel" && method === "POST") {
    if (!manages(me, session)) return forbidden();
    const { work } = kept;
    if (work.ended_at) return Response.json(work);
    if (!work.cancellable) {
      return refused(
        409,
        "cancel_unsupported",
        "the harness cannot stop this work alone",
      );
    }
    work.cancel = {
      at: now(),
      by: { issuer: me.issuer!, subject: me.subject!, name: me.name },
      confirm_by: new Date(Date.now() + 30_000).toISOString(),
    };
    void stopped(session, turns, kept);
    return Response.json(work);
  }
  return null;
}

// Ends the work once it was asked to stop. What it asked needs no answer.
async function stopped(session: Session, turns: Turn[], kept: Kept) {
  const of = beside.get(session.id)!;
  const asked = of.approvals.filter((one) => one.work_id === kept.work.id);
  of.approvals = of.approvals.filter((one) => !asked.includes(one));
  told(session, kept);
  for (const approval of asked) {
    approval.outcome = "cancelled";
    happened(session.id, "approval", approval);
  }
  await pause(900);
  end(session, kept, kept.work.kind === "terminal" ? undefined : "cancelled");
  listed(session.id, turns);
}

function end(session: Session, { work }: Kept, reason?: string) {
  if (work.ended_at) return;
  work.state = "ended";
  work.ended_at = now();
  delete work.cancellable;
  if (reason) work.stop_reason = reason;
  told(session, { work, events: [] });
}

// The harness takes the answer: the work goes on and ends, and then the
// agent says so by itself.
async function taken(session: Session, turns: Turn[], approval: WorkApproval) {
  const of = beside.get(session.id)!;
  await pause(300);
  approval.outcome = "selected";
  of.approvals.splice(of.approvals.indexOf(approval), 1);
  const kept = of.kept.find(({ work }) => work.id === approval.work_id);
  if (kept) {
    const asked = kept.events.findLast(
      ({ type }) => type === "approval.requested",
    );
    add(kept, "approval.resolved", {
      id: asked?.data.id,
      outcome: "selected",
      option_id: approval.option_id,
    });
    kept.work.state = "running";
    told(session, kept);
  }
  happened(session.id, "approval", approval);
  happened(session.id, "output", {});
  if (!kept) return;
  const allowed = approval.option_id === "allow";
  await pause(900);
  add(kept, "tool.update", {
    id: approval.tool_call?.id,
    status: allowed ? "completed" : "failed",
    ...(allowed && { content: [{ type: "text", text: "42 KB of text" }] }),
  });
  say(
    kept,
    allowed
      ? "The status page has an outage of the identity provider from 09:08 to 09:31."
      : "I went on without the status page.",
  );
  happened(session.id, "output", {});
  await pause(600);
  end(session, kept, "end_turn");
  await respond(
    session,
    turns,
    allowed
      ? "All 15 login tickets are from **one outage** of the identity provider, from 09:08 to 09:31. They can be answered together."
      : "The 15 login tickets all came after 09:10. Without the status page I cannot say why.",
  );
}

// The agent says something by itself after the session's newest turn.
export async function respond(session: Session, turns: Turn[], text: string) {
  const turn = turns.at(-1)!;
  const kept = begin(session.id, {
    kind: "response",
    turn_id: turn.id,
    turn_seq: turn.seq,
    started_at: now(),
    cancellable: true,
  });
  told(session, kept);
  for (const word of text.split(/(?<=\s)/)) {
    if (kept.work.cancel) return;
    add(kept, "message.delta", { text: word, message_id: "answer" });
    happened(session.id, "output", {});
    await pause(60);
  }
  end(session, kept, "end_turn");
  listed(session.id, turns);
}
