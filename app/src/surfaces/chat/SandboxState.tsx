import type { Session } from "../../client/api.ts";
import styles from "./SandboxState.module.css";

// How the sandbox of a session is, as the app names it.
const names = { awake: "Awake", asleep: "Asleep", lost: "Lost" };

// How the session's sandbox is, as a dot and a word. A session has none
// before its first turn has one, and once it has ended.
export function SandboxState({ session }: { session: Session }) {
  const state = session.sandbox;
  return (
    <span className={styles.state}>
      <i data-state={state ?? "none"} />
      {state ? names[state] : "None"}
    </span>
  );
}
