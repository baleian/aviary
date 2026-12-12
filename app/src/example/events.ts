// What changes in the example installation's spaces, as the API streams
// it to those that watch a space.
import { type Handler, notFound } from "./answer.ts";
import { spaces } from "./installation.ts";

// The streams that are open, by the space that each watches.
const watching = new Map<string, Set<(name: string, data: object) => void>>();

// Tells those that watch the space of what changed in it: a provider as it
// is now, or what was deleted.
export function tell(space: string, name: string, data: object) {
  for (const told of watching.get(space) ?? []) told(name, data);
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
