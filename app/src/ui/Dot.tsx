import styles from "./Dot.module.css";

// How something is, as a dot: it runs, it waits for a person, it waits in
// a queue, it failed, or it is well. A dot beside words that say the same
// is silent.
export function Dot({
  state,
  silent = false,
}: {
  state: "running" | "waiting" | "queued" | "failed" | "well";
  silent?: boolean;
}) {
  return silent ? (
    <i className={`${styles.dot} ${styles[state]}`} aria-hidden />
  ) : (
    <i
      className={`${styles.dot} ${styles[state]}`}
      role="img"
      aria-label={names[state]}
    />
  );
}

const names = {
  running: "Running",
  waiting: "Waits for an answer",
  queued: "Queued",
  failed: "Failed",
  well: "Well",
};
