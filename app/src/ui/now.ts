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

// Whether the time that the server gave, from one moment until another, is
// over, once it gave some. If the clock here is behind the server's, it is
// counted from when it was first shown.
export function usePast(from?: string, until?: string): boolean {
  const [seen, setSeen] = useState(() => Date.now());
  const [start, end] =
    from && until ? [Date.parse(from), Date.parse(until)] : [0, Infinity];
  const past = seen >= end;
  useEffect(() => {
    if (past || end === Infinity) return;
    const left = Math.min(end - Date.now(), end - start);
    const later = setTimeout(() => setSeen(end), left);
    return () => clearTimeout(later);
  }, [start, end, past]);
  return past;
}
