import type { Work } from "../../client/api.ts";
import { Dot } from "../../ui/Dot.tsx";
import { usePast } from "../../ui/now.ts";
import { unsure } from "./background.ts";
import styles from "./WorkState.module.css";

// How a work is. That someone asked to stop it does not say that it
// stopped, nor why it ended.
function told(
  work: Work,
  late: boolean,
): [string, ("background" | "waiting" | "running" | "queued")?] {
  if (work.ended_at) {
    if (work.state === "unknown") return [unsure(work)];
    if (work.stop_reason === "cancelled") return ["Stopped"];
    return [work.cancel ? "Ended after stop" : "Ended"];
  }
  if (work.cancel) {
    return late ? ["Stop not confirmed", "queued"] : ["Stopping", "running"];
  }
  if (work.state === "waiting") return ["Needs input", "waiting"];
  if (work.state === "unknown") return ["Status unknown", "queued"];
  return ["Running", "background"];
}

export function WorkState({ work }: { work: Work }) {
  const late = usePast(work.cancel?.at, work.cancel?.confirm_by);
  const [words, dot] = told(work, late);
  return (
    <span className={styles.state} data-dot={dot}>
      {dot && <Dot state={dot} silent />}
      {words}
    </span>
  );
}
