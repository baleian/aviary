// How the app writes times and amounts, briefly.

const clock = new Intl.DateTimeFormat("en-GB", {
  hour: "2-digit",
  minute: "2-digit",
});
const date = new Intl.DateTimeFormat("en-US", {
  month: "short",
  day: "numeric",
});

// The midnight that began the day of the time, on this device.
function day(time: Date): number {
  return new Date(
    time.getFullYear(),
    time.getMonth(),
    time.getDate(),
  ).getTime();
}

// How many days ago the time was: 0 for today.
export function daysAgo(time: string, now = new Date()): number {
  return Math.round((day(now) - day(new Date(time))) / 86_400_000);
}

// The time of day, for today and yesterday, and the date before.
export function when(time: string, now = new Date()): string {
  return daysAgo(time, now) > 1
    ? date.format(new Date(time))
    : clock.format(new Date(time));
}

// The day and the time of day: Today 14:17, or Dec 5, 14:17.
export function dayAndTime(time: string, now = new Date()): string {
  const ago = daysAgo(time, now);
  const at = clock.format(new Date(time));
  if (ago === 0) return `Today ${at}`;
  if (ago === 1) return `Yesterday ${at}`;
  return `${date.format(new Date(time))}, ${at}`;
}

// How long something took: <1s, 48s, 1m 12s, or 3h 5m.
export function lasted(from: string, to: string): string {
  const seconds = Math.max(
    0,
    Math.round((Date.parse(to) - Date.parse(from)) / 1000),
  );
  if (seconds === 0) return "<1s";
  if (seconds < 60) return `${seconds}s`;
  const minutes = Math.floor(seconds / 60);
  return minutes < 60
    ? `${minutes}m ${seconds % 60}s`
    : `${Math.floor(minutes / 60)}h ${minutes % 60}m`;
}

// A number of tokens: 920, 18.4k, 258k, or 1.2M.
export function amount(tokens: number): string {
  if (tokens < 1000) return String(tokens);
  const [value, unit] =
    tokens < 999_950 ? [tokens / 1000, "k"] : [tokens / 1_000_000, "M"];
  return `${value.toFixed(1).replace(/\.0$/, "")}${unit}`;
}

// The size of a file: 640 B, 182 KB, or 1.2 MB.
export function bytes(size: number): string {
  if (size < 1024) return `${size} B`;
  if (size < 1024 * 1024) return `${Math.round(size / 1024)} KB`;
  return `${(size / (1024 * 1024)).toFixed(1)} MB`;
}
