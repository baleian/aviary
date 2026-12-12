import { ChevronRight } from "lucide-react";
import type { PlanEntry } from "../../../client/api.ts";
import { Icon } from "../../../ui/Icon.tsx";
import { Tick } from "../../../ui/Tick.tsx";
import styles from "./Plan.module.css";

// The plan of a turn: what the agent means to do, in order, and how far
// it is. It folds into a line that tells how much of it is done. over
// tells that the turn has ended, when nothing of the plan is going on.
export function Plan({
  entries,
  open,
  over,
}: {
  entries: PlanEntry[];
  open: boolean;
  over: boolean;
}) {
  const done = entries.filter((entry) => entry.status === "completed").length;
  return (
    <details className={styles.plan} open={open}>
      <summary>
        Plan · {done} of {entries.length}
        <Icon glyph={ChevronRight} size={14} />
      </summary>
      <ol>
        {entries.map(({ content, status }, index) => (
          <li key={index} data-status={status ?? "pending"}>
            <span className={styles.mark}>
              <Tick
                state={
                  status === "completed"
                    ? "done"
                    : status === "in_progress" && !over
                      ? "running"
                      : "left"
                }
              />
            </span>
            <span>{content}</span>
          </li>
        ))}
      </ol>
    </details>
  );
}
