// Runs what it is given, at most so many at once. Of those that wait, the one
// that came last is next, also among those that came together: a page asks
// from its top down, and the person looks at its end, or at what has just
// come into view.
export function limited(most: number) {
  const waiting: (() => void)[] = [];
  let running = 0;
  const go = () => {
    while (running < most && waiting.length > 0) {
      running++;
      waiting.pop()!();
    }
  };
  return async <T>(run: () => Promise<T>): Promise<T> => {
    await new Promise<void>((begin) => {
      waiting.push(begin);
      queueMicrotask(go);
    });
    try {
      return await run();
    } finally {
      running--;
      go();
    }
  };
}
