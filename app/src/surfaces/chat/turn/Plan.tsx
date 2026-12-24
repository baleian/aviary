import { ChevronRight } from "lucide-react";
import { useState } from "react";
import type { PlanEntry } from "../../../client/api.ts";
import { Dot } from "../../../ui/Dot.tsx";
import { Icon } from "../../../ui/Icon.tsx";
import { Tick } from "../../../ui/Tick.tsx";
import styles from "./Plan.module.css";

// How much of a long plan shows around what is done now.
const room = 6;

// How many steps are told apart on the line of a plan.
const few = 12;

// The plan of a turn: what the agent means to do, in order, and how far
// it is. It folds into a line that tells how much of it is done. While a
// long one goes on, what is done now shows with what is next to it. over
// tells that the turn has ended, when nothing of the plan is going on.
export function Plan({
  entries,
  waiting,
  open,
  over,
}: {
  entries: PlanEntry[];
  waiting?: boolean;
  open: boolean;
  over: boolean;
}) {
  const done = entries.filter((entry) => entry.status === "completed").length;
  const current =
    !over && entries.find((entry) => entry.status === "in_progress");
  const [whole, setWhole] = useState(false);
  const long = !over && entries.length > room + 2;
  const next = entries.findIndex((entry) => entry.status !== "completed");
  const from =
    !long || whole
      ? 0
      : Math.min(
          Math.max(0, (next < 0 ? entries.length : next) - 1),
          entries.length - room,
        );
  const shown = entries.slice(from, long && !whole ? from + room : undefined);
  return (
    <details
      className={styles.plan}
      open={open}
      data-over={over || undefined}
      data-waiting={waiting || undefined}
    >
      <summary>
        <span>
          Plan{" "}
          <small>
            {done} of {entries.length}
          </small>
        </span>
        <span className={styles.bar} aria-hidden>
          {entries.length > few ? (
            <i style={{ width: `${(100 * done) / entries.length}%` }} />
          ) : (
            entries.map(({ status }, index) => (
              <i
                key={index}
                data-status={over && status !== "completed" ? "" : status}
              />
            ))
          )}
        </span>
        {current && <span className={styles.current}>{current.content}</span>}
        <Icon glyph={ChevronRight} size={14} />
      </summary>
      <ol>
        {shown.map(({ content, status }, index) => (
          <li key={from + index} data-status={status ?? "pending"}>
            <span className={styles.mark}>
              {status === "in_progress" && waiting && !over ? (
                <Dot state="waiting" silent />
              ) : (
                <Tick
                  state={
                    status === "completed"
                      ? "done"
                      : status === "in_progress" && !over
                        ? "now"
                        : "left"
                  }
                />
              )}
            </span>
            <span>{content}</span>
          </li>
        ))}
      </ol>
      {long && (
        <button
          type="button"
          className={styles.whole}
          onClick={() => setWhole(!whole)}
        >
          {whole ? "Show less" : `Show all ${entries.length}`}
        </button>
      )}
    </details>
  );
}
