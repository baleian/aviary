import { type KeyboardEvent, type PointerEvent, useState } from "react";
import { type Asked, fresh } from "../../client/api.ts";
import { amount } from "../../ui/when.ts";
import { barName, endNames, periodName, startOf } from "./period.ts";
import { PeriodPicker } from "./PeriodPicker.tsx";
import styles from "./Usage.module.css";
import { tokenDetails, type UsageRead, usePeriod } from "./useUsage.ts";

// A part of the period: its name, what was asked in it, and whether it is over.
type Bar = Asked & { start: string; name: string; over: boolean };

const plain = (count: number) => count.toLocaleString("en-US");
const many = (count: number, one: string) =>
  `${plain(count)} ${one}${count === 1 ? "" : "s"}`;
const share = new Intl.NumberFormat("en-US", {
  style: "percent",
  maximumSignificantDigits: 2,
});

// What is told of the time: how many there are, and what that says of others.
const measures: {
  name: string;
  of: (asked: Asked) => number | undefined;
  note?: (asked: Asked) => string;
  write?: (count: number) => string;
}[] = [
  {
    name: "Requests",
    of: (asked) => asked.requests,
    note: (asked) => `in ${many(asked.distinct_sessions, "session")}`,
  },
  {
    name: "Failed",
    of: (asked) => asked.failed_requests,
    note: (asked) => share.format(asked.failed_requests / asked.requests),
  },
  { name: "Tokens", of: (asked) => fresh(asked.usage), write: amount },
];

// What was asked of the agents of a space, or of one, in the period that the
// person chooses, and how that went over it. Tokens are those that were new
// to the models, and can be unknown even where every request has completed.
export function Usage({ usage }: { usage: UsageRead }) {
  const { query, stats, now, within } = usage;
  const [period] = usePeriod();
  // The bar that the person is at, of which measure.
  const [at, setAt] = useState<{ measure: string; bar: number }>();
  const total = stats?.total.period;
  const bars = (stats?.buckets ?? []).map((bucket, nth, all): Bar => {
    const start = new Date(bucket.start);
    const until = all[nth + 1]?.start ?? within.until;
    const end = until ? new Date(until) : startOf(start, within.bucket, 1);
    const name = barName(start, end, within.bucket, now);
    return { ...bucket, name, over: end <= now };
  });
  const [first, last] = endNames(within, now);
  const name = periodName(period, now);
  return (
    <section aria-label="Usage" className={styles.usage}>
      <header>
        <h2>Usage</h2>
        <PeriodPicker quiet />
      </header>
      <UsageError usage={usage} />
      {!query.isError && (
        <div
          className={styles.measures}
          data-last={query.isPlaceholderData || undefined}
        >
          {measures.map(({ name: measure, of, note, write = plain }) => {
            const count = total && of(total);
            return (
              <figure key={measure}>
                <figcaption>
                  {measure}
                  {!!count && note && <small>{note(total)}</small>}
                  <b
                    data-none={!count || undefined}
                    title={
                      measure === "Tokens" ? tokenDetails(total) : undefined
                    }
                  >
                    {count === undefined ? "—" : write(count)}
                  </b>
                </figcaption>
                <Bars
                  label={`${measure}, ${name}`}
                  bars={bars}
                  of={of}
                  failed={measure === "Failed"}
                  at={at?.bar}
                  told={at?.measure === measure}
                  onAt={(bar) =>
                    setAt(bar === undefined ? undefined : { measure, bar })
                  }
                />
                <div className={styles.ends} aria-hidden>
                  <span>{first}</span>
                  <span>{last}</span>
                </div>
              </figure>
            );
          })}
        </div>
      )}
      <div className={styles.unseen}>
        <table>
          <caption>Usage, {name}</caption>
          <thead>
            <tr>
              {["Time", "Requests", "Sessions", "Failed", "Tokens"].map(
                (column) => (
                  <th key={column}>{column}</th>
                ),
              )}
            </tr>
          </thead>
          <tbody>
            {bars.map((bar) => (
              <tr key={bar.start}>
                <th>{bar.name}</th>
                <td>{bar.requests}</td>
                <td>{bar.distinct_sessions}</td>
                <td>{bar.failed_requests}</td>
                <td>{fresh(bar.usage) ?? "Unknown"}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  );
}

// The parts of the period as bars, as high as each has of the most that one
// has. The one that the person is at stands out, here and in what is beside,
// and where told it says all that is known of its time.
function Bars({
  label,
  bars,
  of,
  failed,
  at,
  told,
  onAt,
}: {
  label: string;
  bars: Bar[];
  of: (asked: Asked) => number | undefined;
  failed: boolean;
  at?: number;
  told: boolean;
  onAt: (bar: number | undefined) => void;
}) {
  const most = Math.max(...bars.map((bar) => of(bar) ?? 0));
  const go = (bar: number) => onAt(Math.max(0, Math.min(bar, bars.length - 1)));
  const point = (event: PointerEvent) => {
    const { left, width } = event.currentTarget.getBoundingClientRect();
    go(Math.floor(((event.clientX - left) / width) * bars.length));
  };
  const key = (event: KeyboardEvent) => {
    if (event.key === "ArrowLeft") go((at ?? bars.length) - 1);
    else if (event.key === "ArrowRight") go((at ?? -1) + 1);
    else if (event.key === "Escape" && at !== undefined) onAt(undefined);
    else return;
    event.preventDefault();
  };
  const bar = at === undefined ? undefined : bars[at];
  return (
    <div
      className={styles.bars}
      data-failed={failed || undefined}
      data-pointed={!!bar || undefined}
      role="img"
      aria-label={label}
      tabIndex={0}
      onKeyDown={key}
      onBlur={() => onAt(undefined)}
      onPointerDown={point}
      onPointerMove={point}
      // A finger leaves as it lifts, and is to read then.
      onPointerLeave={(event) =>
        event.pointerType === "mouse" && onAt(undefined)
      }
    >
      {bars.map((bar, nth) => {
        const count = of(bar);
        return (
          <i
            key={bar.start}
            data-at={at === nth || undefined}
            data-over={bar.over || undefined}
          >
            {!!count && <i style={{ height: `${(100 * count) / most}%` }} />}
          </i>
        );
      })}
      {told && bar && (
        <div
          role="status"
          className={styles.card}
          style={{
            left: `clamp(92px, ${((at! + 0.5) / bars.length) * 100}%, 100% - 92px)`,
          }}
        >
          <b>{bar.name}</b>
          <span>
            {many(bar.requests, "request")}
            {bar.distinct_sessions > 0 &&
              ` in ${many(bar.distinct_sessions, "session")}`}
          </span>
          {bar.failed_requests > 0 && (
            <span data-failed>{plain(bar.failed_requests)} failed</span>
          )}
          {!!fresh(bar.usage) && (
            <span>{amount(fresh(bar.usage)!)} tokens</span>
          )}
        </div>
      )}
    </div>
  );
}

export function UsageError({ usage: { query } }: { usage: UsageRead }) {
  if (!query.isError) return null;
  return (
    <p className={styles.error} role="alert">
      Usage is unavailable.{" "}
      <button type="button" onClick={() => query.refetch()}>
        Try again
      </button>
    </p>
  );
}
