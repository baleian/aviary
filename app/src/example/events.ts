// What changes in the example installation's spaces, as the API streams it
// to those that watch a space.
import type { Session } from "../client/api.ts";
import { agents } from "./installation.ts";

// The streams that are open, by the space that each watches.
const watching = new Map<string, Set<(name: string, data: object) => void>>();

// Tells those that watch the session's space the session as it is now.
export function changed(session: Session) {
  const agent = agents.find((other) => other.id === session.agent_id);
  for (const tell of watching.get(agent?.space ?? "") ?? []) {
    tell("session", session);
  }
}

// Answers with the stream of what changes in the space, which is open
// until the signal of its request aborts.
export function watch(space: string, signal?: AbortSignal | null): Response {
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
