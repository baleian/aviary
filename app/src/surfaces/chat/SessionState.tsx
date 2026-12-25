import { stateLabels, type State } from "../overview/counts.ts";
import { Dot } from "../../ui/Dot.tsx";
import styles from "./SessionState.module.css";

function dotOf(state: State) {
  if (state === "idle" || state === "ended") return;
  // The color of one that waits is for the person whom it waits for.
  if (state === "waits") return "queued";
  return state === "needs" ? "waiting" : state;
}

// In the sidebar only a session in which something goes on, or went wrong,
// tells how it is.
export function SessionState({ state }: { state: State }) {
  const dot = dotOf(state);
  return (
    dot && (
      <Dot
        state={dot}
        label={state === "waits" ? "Waits for an answer" : undefined}
      />
    )
  );
}

export function StatusLabel({
  state,
  label = stateLabels[state],
}: {
  state: State;
  label?: string;
}) {
  const dot = dotOf(state);
  return (
    <span className={styles.status} data-state={state}>
      {dot && <Dot state={dot} silent />}
      {label}
    </span>
  );
}
