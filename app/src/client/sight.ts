// Whether a person can see something for now, such as this window. A stream
// is open only for what they see: without TLS all windows of a browser share
// six connections to a server, and a stream takes one for as long as it is
// open.
export class Sight {
  // Of the time for which it is in sight.
  #time: AbortController | undefined;
  readonly #awaited = new Set<() => void>();

  // Aborts once it is out of sight, and is aborted while it is.
  get signal(): AbortSignal {
    return this.#time?.signal ?? AbortSignal.abort();
  }

  set(seen: boolean) {
    if (!seen) {
      this.#time?.abort();
      this.#time = undefined;
    } else if (!this.#time) {
      this.#time = new AbortController();
      for (const back of this.#awaited) back();
    }
  }

  // Resolves once it is in sight, or the signal aborts.
  back(signal?: AbortSignal): Promise<void> {
    if (this.#time || signal?.aborted) return Promise.resolve();
    return new Promise((resolve) => {
      const back = () => {
        this.#awaited.delete(back);
        signal?.removeEventListener("abort", back);
        resolve();
      };
      this.#awaited.add(back);
      signal?.addEventListener("abort", back);
    });
  }
}

// This window, which is out of sight behind another tab, or when it is
// minimized. Without a document, as in a test, it is in sight.
export const view = new Sight();
const look = () =>
  view.set(typeof document === "undefined" || !document.hidden);
look();
if (typeof document !== "undefined")
  document.addEventListener("visibilitychange", look);
