import type { Session } from "../../client/api.ts";
import { Dot } from "../../ui/Dot.tsx";
import type { Readying } from "./events.ts";
import styles from "./SandboxState.module.css";

// How the sandbox of a session is, as the app names it.
const names = { awake: "Awake", asleep: "Asleep", lost: "Lost" };
const readied = { starting: "Starting", waking: "Waking" };

// How the session's sandbox is, as a dot and a word. A session has none
// before its first turn has one, and once it has ended. readying is how
// the sandbox is readied for a turn, while it is.
export function SandboxState({
  session,
  readying,
}: {
  session: Session;
  readying?: Readying;
}) {
  const state = session.sandbox;
  return (
    <span className={styles.state}>
      {readying ? (
        <Dot state="running" silent />
      ) : (
        <i data-state={state ?? "none"} />
      )}
      {readying ? readied[readying.state] : state ? names[state] : "None"}
    </span>
  );
}
