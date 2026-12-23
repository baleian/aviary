import { stateLabels, type State } from "../overview/counts.ts";
import { Dot } from "../../ui/Dot.tsx";
import styles from "./SessionState.module.css";
import { when } from "../../ui/when.ts";

function dotOf(state: State) {
  if (state === "idle" || state === "ended") return;
  if (state === "background") return "well";
  return state === "needs" || state === "waits" ? "waiting" : state;
}

// In the sidebar, idle and archived sessions show when they were active.
export function SessionState({ state, at }: { state: State; at: string }) {
  const dot = dotOf(state);
  return dot ? (
    <Dot state={dot} />
  ) : (
    <time dateTime={at} className={styles.when}>
      {when(at)}
    </time>
  );
}

export function StatusLabel({ state }: { state: State }) {
  const dot = dotOf(state);
  return (
    <span className={styles.status} data-state={state}>
      {dot && <Dot state={dot} silent />}
      {stateLabels[state]}
    </span>
  );
}
