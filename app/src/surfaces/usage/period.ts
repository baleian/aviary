import type { Bucket } from "../../client/api.ts";
import type { Days } from "../../ui/Calendar.tsx";
import {
  clockTime,
  dates,
  dayAndTime,
  dayOf,
  weekday,
  midnight,
} from "../../ui/when.ts";

// The periods that usage is shown of. Each until now has as many bars as fit
// beside each other, of which only the last is not over.
export const presets = [
  { value: "30m", name: "Last 30 minutes", bucket: "1m", bars: 30 },
  { value: "6h", name: "Last 6 hours", bucket: "15m", bars: 24 },
  { value: "24h", name: "Last 24 hours", bucket: "1h", bars: 24 },
  { value: "7d", name: "Last 7 days", bucket: "1d", bars: 7 },
  { value: "30d", name: "Last 30 days", bucket: "1d", bars: 30 },
  { value: "12w", name: "Last 12 weeks", bucket: "1w", bars: 12 },
] as const satisfies readonly {
  value: string;
  name: string;
  bucket: Bucket;
  bars: number;
}[];
export type Preset = (typeof presets)[number]["value"];

export type Period = Preset | Days;

// What the server is asked for: from when until when, or until now, and how
// long each part of it is.
export interface Window {
  since: string;
  until?: string;
  bucket: Bucket;
}

const minutes: Partial<Record<Bucket, number>> = {
  "1m": 1,
  "15m": 15,
  "1h": 60,
};

// When the bucket that the time is in began by the clock of this device, or
// the one that is so many after it. Weeks begin on Mondays.
export function startOf(at: Date, bucket: Bucket, after = 0): Date {
  const length = minutes[bucket];
  if (length) {
    const past = (at.getMinutes() % length) * 60_000;
    const whole = at.getTime() - past - (at.getTime() % 60_000);
    return new Date(whole + after * length * 60_000);
  }
  const week = bucket === "1w";
  return new Date(
    at.getFullYear(),
    at.getMonth(),
    at.getDate() - (week ? (at.getDay() + 6) % 7 : 0) + after * (week ? 7 : 1),
  );
}

const isDay = (value: unknown): value is string =>
  typeof value === "string" &&
  /^\d{4}-\d\d-\d\d$/.test(value) &&
  dayOf(midnight(value)) === value;

// The days that an address names, if it does.
export function daysSearch({
  from,
  to,
}: Record<string, unknown>): Partial<Days> {
  return isDay(from) && isDay(to) && from <= to ? { from, to } : {};
}

// A day or two show their hours, and more than two months their weeks.
export function windowOf(period: Period, now: Date): Window {
  if (typeof period === "string") {
    const { bucket, bars } = presets.find(({ value }) => value === period)!;
    return { since: startOf(now, bucket, 1 - bars).toISOString(), bucket };
  }
  const since = midnight(period.from);
  const until = startOf(midnight(period.to), "1d", 1);
  const days = Math.round((until.getTime() - since.getTime()) / 86_400_000);
  return {
    since: since.toISOString(),
    until: until.toISOString(),
    bucket: days <= 2 ? "1h" : days <= 60 ? "1d" : "1w",
  };
}

// The days that a period has, but for one of some hours.
export function daysOf(period: Period, now: Date): Days | undefined {
  if (typeof period !== "string") return period;
  const { since, bucket } = windowOf(period, now);
  if (minutes[bucket]) return undefined;
  return { from: dayOf(new Date(since)), to: dayOf(now) };
}

export function periodName(period: Period, now = new Date()): string {
  return typeof period === "string"
    ? presets.find(({ value }) => value === period)!.name
    : dates(midnight(period.from), midnight(period.to), now);
}

// The time that a bar stands for: Today 14:00 – 15:00, Mon, Dec 22, or
// Dec 21 – 27.
export function barName(start: Date, end: Date, bucket: Bucket, now: Date) {
  const name =
    bucket === "1d"
      ? weekday(start)
      : bucket === "1w"
        ? dates(start, new Date(end.getTime() - 1), now)
        : dayAndTime(start.toISOString(), now) +
          (bucket === "1m" ? "" : ` – ${clockTime(end)}`);
  return start <= now && now < end ? `${name}, so far` : name;
}

// What the bars begin and end with.
export function endNames({ since, until, bucket }: Window, now: Date) {
  const start = new Date(since);
  const day = (at: Date) =>
    dayOf(at) === dayOf(now) ? "Today" : dates(at, at, now);
  if (!until)
    return minutes[bucket]
      ? [dayAndTime(since, now), "Now"]
      : [day(start), bucket === "1w" ? "This week" : "Today"];
  const last = new Date(Date.parse(until) - 1);
  return dayOf(start) === dayOf(last)
    ? ["00:00", "24:00"]
    : [day(start), day(last)];
}
