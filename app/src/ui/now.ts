import { useEffect, useState, useSyncExternalStore } from "react";

// One clock ticks for all that shows a time that goes on, and only while
// something does.
const watching = new Set<() => void>();
let timer: ReturnType<typeof setInterval> | undefined;
let now = Date.now();

function watch(changed: () => void) {
  watching.add(changed);
  now = Date.now();
  timer ??= setInterval(() => {
    now = Date.now();
    for (const tell of watching) tell();
  }, 1000);
  return () => {
    watching.delete(changed);
    if (watching.size > 0) return;
    clearInterval(timer);
    timer = undefined;
  };
}

// The time now, as it goes on by the second.
export function useNow(): string {
  return new Date(useSyncExternalStore(watch, () => now)).toISOString();
}

// Whether the time has come, once there is one.
export function usePast(time?: string): boolean {
  const [seen, setSeen] = useState(() => Date.now());
  const at = time === undefined ? Infinity : Date.parse(time);
  const past = seen >= at;
  useEffect(() => {
    if (past || at === Infinity) return;
    const later = setTimeout(
      () => setSeen(Date.now()),
      Math.max(at - Date.now(), 0) + 1,
    );
    return () => clearTimeout(later);
  }, [at, past]);
  return past;
}
