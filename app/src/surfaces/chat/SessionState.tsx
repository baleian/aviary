import type { Session } from "../../client/api.ts";
import { Dot } from "../../ui/Dot.tsx";
import styles from "./SessionState.module.css";
import { when } from "../../ui/when.ts";

// At the end of a session's line: how its newest turn is, if it has not
// ended well, or else when its newest message came.
export function SessionState({ session }: { session: Session }) {
  const turn = session.last_turn;
  if (turn?.waiting) return <Dot state="waiting" />;
  if (turn?.state === "running") return <Dot state="running" />;
  if (turn?.state === "queued") return <Dot state="queued" />;
  if (turn?.state === "failed") return <Dot state="failed" />;
  return <span className={styles.when}>{when(session.active_at)}</span>;
}
