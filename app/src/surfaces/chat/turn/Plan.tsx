import { ChevronRight, Pause } from "lucide-react";
import type { PlanEntry } from "../../../client/api.ts";
import { Icon } from "../../../ui/Icon.tsx";
import { Tick } from "../../../ui/Tick.tsx";
import styles from "./Plan.module.css";

// The plan of a turn: what the agent means to do, in order, and how far
// it is. It folds into a line that tells how much of it is done. over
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
  return (
    <details
      className={styles.plan}
      open={open}
      data-over={over || undefined}
      data-waiting={waiting || undefined}
    >
      <summary>
        <span>
          Plan · {done} of {entries.length}
        </span>
        {entries.length > 0 && (
          <span aria-hidden className={styles.progress}>
            <span style={{ width: (done / entries.length) * 100 + "%" }} />
          </span>
        )}
        {current && <span className={styles.current}>{current.content}</span>}
        <Icon glyph={ChevronRight} size={14} />
      </summary>
      <ol>
        {entries.map(({ content, status }, index) => (
          <li key={index} data-status={status ?? "pending"}>
            <span className={styles.mark}>
              {status === "in_progress" && waiting && !over ? (
                <Icon glyph={Pause} size={13} />
              ) : (
                <Tick
                  state={
                    status === "completed"
                      ? "done"
                      : status === "in_progress" && !over
                        ? "running"
                        : "left"
                  }
                />
              )}
            </span>
            <span>{content}</span>
          </li>
        ))}
      </ol>
    </details>
  );
}
