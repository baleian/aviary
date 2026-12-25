import styles from "./Dot.module.css";

// How something is, as a dot: it runs, it runs beside what a person looks
// at, it waits for a person, it waits in a queue, it failed, it is well, or
// it is over. A dot beside words that say the same is silent, and label
// names one whose state means something else where it is.
export function Dot({
  state,
  silent = false,
  label = names[state],
}: {
  state:
    | "running"
    | "background"
    | "waiting"
    | "queued"
    | "failed"
    | "well"
    | "over";
  silent?: boolean;
  label?: string;
}) {
  return silent ? (
    <i className={`${styles.dot} ${styles[state]}`} aria-hidden />
  ) : (
    <i
      className={`${styles.dot} ${styles[state]}`}
      role="img"
      aria-label={label}
    />
  );
}

const names = {
  running: "Running",
  background: "In background",
  waiting: "Waits for an answer",
  queued: "Queued",
  failed: "Failed",
  well: "Well",
  over: "Ended",
};
