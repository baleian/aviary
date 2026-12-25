// How the app writes times and amounts, briefly.

const clock = new Intl.DateTimeFormat("en-GB", {
  hour: "2-digit",
  minute: "2-digit",
});
const date = new Intl.DateTimeFormat("en-US", {
  month: "short",
  day: "numeric",
});
const dateAndYear = new Intl.DateTimeFormat("en-US", {
  month: "short",
  day: "numeric",
  year: "numeric",
});
const weekdayAndDate = new Intl.DateTimeFormat("en-US", {
  weekday: "short",
  month: "short",
  day: "numeric",
});

// The time of day: 14:17.
export const clockTime = (time: Date) => clock.format(time);

// The day with that of the week: Mon, Dec 22.
export const weekday = (day: Date) => weekdayAndDate.format(day);

// The days from one until another: Dec 5, or Dec 1 – 7. Those of another
// year have it.
export function dates(from: Date, to: Date, now = new Date()): string {
  const year = now.getFullYear();
  const near = from.getFullYear() === year && to.getFullYear() === year;
  return (near ? date : dateAndYear).formatRange(from, to);
}

// The day by its digits, in the order of the days: 2026-12-05.
export function dayOf(time: Date): string {
  const two = (number: number) => String(number).padStart(2, "0");
  return `${time.getFullYear()}-${two(time.getMonth() + 1)}-${two(time.getDate())}`;
}

// The midnight that begins the day of those digits.
export function midnight(day: string): Date {
  const [year, month, date] = day.split("-").map(Number);
  return new Date(year!, month! - 1, date);
}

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

// How long something took, from one time until another.
export const lasted = (from: string, to: string) =>
  duration(Date.parse(to) - Date.parse(from));

// So many milliseconds: <1s, 48s, 1m 12s, or 3h 5m.
export function duration(ms: number): string {
  const seconds = Math.max(0, Math.round(ms / 1000));
  if (seconds === 0) return "<1s";
  if (seconds < 60) return `${seconds}s`;
  const minutes = Math.floor(seconds / 60);
  return minutes < 60
    ? `${minutes}m ${seconds % 60}s`
    : `${Math.floor(minutes / 60)}h ${minutes % 60}m`;
}

// A number of tokens: 920, 18.4k, 258k, 1.2M, or 43.5B.
export function amount(tokens: number): string {
  if (tokens < 1000) return String(tokens);
  const [value, unit] =
    tokens < 999_950
      ? [tokens / 1000, "k"]
      : tokens < 999_950_000
        ? [tokens / 1_000_000, "M"]
        : [tokens / 1_000_000_000, "B"];
  return `${value.toFixed(1).replace(/\.0$/, "")}${unit}`;
}

// The size of a file: 640 B, 182 KB, or 1.2 MB.
export function bytes(size: number): string {
  if (size < 1024) return `${size} B`;
  if (size < 1024 * 1024) return `${Math.round(size / 1024)} KB`;
  return `${(size / (1024 * 1024)).toFixed(1)} MB`;
}
