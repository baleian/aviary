import { ApiError } from "./api.ts";
import { view } from "./sight.ts";

// How long the next stream waits to open after one has ended, in
// milliseconds: up to thirty times as long while streams keep failing.
export const again = { ms: 1000 };

// How long to wait after so many failures in a row, give or take half of it:
// all windows lose their streams at once when a server is replaced, and must
// not all come back at once.
export function pause(failed: number): number {
  return again.ms * Math.min(2 ** failed, 30) * (0.5 + Math.random());
}

// Follows a stream of the server's events until the signal aborts, while a
// person can see the window. opened is called each time a stream is open, and
// told with each event. A stream that ends, as the server ends each after a
// while, or that is lost, is opened again. One that the server refuses,
// because what it tells of is gone or not the caller's to see, is not.
export async function follow<T>(
  open: (signal: AbortSignal) => Promise<AsyncIterable<T>>,
  {
    opened,
    told,
    signal,
  }: { opened: () => void; told: (event: T) => void; signal: AbortSignal },
): Promise<void> {
  let failed = 0;
  while (!signal.aborted) {
    await view.back(signal);
    const seen = view.signal;
    try {
      const events = await open(AbortSignal.any([signal, seen]));
      failed = 0;
      opened();
      for await (const event of events) told(event);
    } catch (error) {
      if (signal.aborted) return;
      if (error instanceof ApiError && [403, 404].includes(error.status)) {
        return;
      }
      if (!seen.aborted) failed++;
    }
    if (seen.aborted) continue;
    await wait(pause(failed), signal);
  }
}

// Resolves after the milliseconds, or as soon as the signal aborts.
export function wait(ms: number, signal?: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    if (signal?.aborted) return resolve();
    const timer = setTimeout(resolve, ms);
    signal?.addEventListener(
      "abort",
      () => {
        clearTimeout(timer);
        resolve();
      },
      { once: true },
    );
  });
}
