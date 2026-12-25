import { Check, X } from "lucide-react";
import { Dot } from "./Dot.tsx";
import { Icon } from "./Icon.tsx";
import styles from "./Tick.module.css";

const names = {
  done: "Done",
  failed: "Failed",
  left: "Not done",
  now: "In progress",
};

// How far a step is, as a mark in a box of one size: done, failed, not
// done, going on, or now, for one that others are the steps of, whose marks
// tell that they go on. label names it otherwise, as "Allowed", and a mark
// beside words that say the same is silent.
export function Tick({
  state,
  label,
  silent = false,
}: {
  state: "done" | "failed" | "left" | "now" | "running";
  label?: string;
  silent?: boolean;
}) {
  if (state === "running") {
    return (
      <span className={styles.tick}>
        <Dot state="running" silent={silent} />
      </span>
    );
  }
  return (
    <i
      className={`${styles.tick} ${styles[state]}`}
      role="img"
      aria-label={label ?? names[state]}
    >
      {state === "done" && <Icon glyph={Check} size={10} bold />}
      {state === "failed" && <Icon glyph={X} size={10} bold />}
    </i>
  );
}
