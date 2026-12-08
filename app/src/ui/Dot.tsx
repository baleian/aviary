import styles from "./Dot.module.css";

// How something is, as a dot: it runs, it waits for a person, it waits in
// a queue, or it failed.
export function Dot({
  state,
}: {
  state: "running" | "waiting" | "queued" | "failed";
}) {
  return (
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
};
