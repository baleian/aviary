// What changes in the example installation's spaces and what happens in
// its sessions, as the API streams it to those that watch a space or
// follow a session.
import { type Session, waits } from "../client/api.ts";
import { type Handler, notFound } from "./answer.ts";
import { agents, spaces } from "./installation.ts";

// The streams that are open, by the space that each watches.
const watching = new Map<string, Set<(name: string, data: object) => void>>();

// The streams that are open of each session's events, and how many
// events they were told, which numbers the next.
const following = new Map<string, Set<(name: string, data: object) => void>>();
let numbered = 0;

export function resetEvents() {
  watching.clear();
  following.clear();
  numbered = 0;
}

// How much of a sandbox's CPU and memory is in use, as a turn tells it.
export const inUse = {
  cpu: { used: 0.42, limit: 2 },
  memory: { used: 1_288_490_188, limit: 2 * 1024 ** 3 },
};

// Keeps since when the session waits for an answer, for as long as it does.
export function timed(session: Session, at = new Date().toISOString()) {
  if (waits(session)) session.waiting_since ??= at;
  else delete session.waiting_since;
}

// Tells those that watch the session's space, and those that follow the
// session, the session as it is now.
export function changed(session: Session) {
  timed(session);
  const agent = agents.find((other) => other.id === session.agent_id);
  for (const tell of watching.get(agent?.space ?? "") ?? []) {
    tell("session", session);
  }
  happened(session.id, "session", session);
}

// Tells those that watch the space of what changed in it: a provider as it
// is now, or what was deleted.
export function tell(space: string, name: string, data: object) {
  for (const told of watching.get(space) ?? []) told(name, data);
}

// Tells those that follow the session what happened in it: a task that
// was queued, how its sandbox is readied, how full its context is, how much
// of its sandbox is in use.
export function happened(session: string, name: string, data: object) {
  for (const tell of following.get(session) ?? []) tell(name, data);
}

// Answers with the stream of the session's events: the session as it is and
// what goes on beside its turns, and then what happens in it until the
// signal of its request aborts.
export function follow(
  session: Session,
  background: object,
  signal?: AbortSignal | null,
): Response {
  const streams = following.get(session.id) ?? new Set();
  following.set(session.id, streams);
  const encoder = new TextEncoder();
  const body = new ReadableStream<Uint8Array>({
    start(stream) {
      // The session as it is has no number: a stream does not go on from
      // it.
      const tell = (name: string, data: object) =>
        stream.enqueue(
          encoder.encode(
            (name === "session" ? "" : `id: ${++numbered}\n`) +
              `event: ${name}\ndata: ${JSON.stringify(data)}\n\n`,
          ),
        );
      tell("session", session);
      if (!session.ended_at) tell("background", background);
      // The harness of a turn that runs has told how full its context is.
      if (session.last_turn?.state === "running") {
        tell("context", { used: 98_200, size: 258_000 });
      }
      // A sandbox that is awake has told how much of it is in use.
      if (session.sandbox === "awake" && !session.ended_at) {
        tell("resources", inUse);
      }
      streams.add(tell);
      signal?.addEventListener("abort", () => {
        streams.delete(tell);
        stream.error(signal.reason);
      });
    },
  });
  return new Response(body, {
    headers: { "content-type": "text/event-stream" },
  });
}

// Answers with the stream of what changes in the space, which is open
// until the signal of its request aborts.
function watch(space: string, signal?: AbortSignal | null): Response {
  const streams = watching.get(space) ?? new Set();
  watching.set(space, streams);
  const encoder = new TextEncoder();
  const body = new ReadableStream<Uint8Array>({
    start(stream) {
      const tell = (name: string, data: object) =>
        stream.enqueue(
          encoder.encode(`event: ${name}\ndata: ${JSON.stringify(data)}\n\n`),
        );
      streams.add(tell);
      signal?.addEventListener("abort", () => {
        streams.delete(tell);
        stream.error(signal.reason);
      });
    },
  });
  return new Response(body, {
    headers: { "content-type": "text/event-stream" },
  });
}

// Answers the requests for the stream of what changes in a space.
export const listen: Handler = (url, init) => {
  const asked = /^\/v1\/spaces\/([^/]+)\/events$/.exec(url.pathname);
  if ((init?.method ?? "GET") !== "GET" || !asked) return null;
  const space = decodeURIComponent(asked[1]!);
  if (!spaces.some((other) => other.name === space)) {
    return notFound(`no space named "${space}" that you may use`);
  }
  return watch(space, init?.signal);
};
