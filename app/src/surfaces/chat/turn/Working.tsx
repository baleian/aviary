import { useNow } from "../../../ui/now.ts";
import { lasted } from "../../../ui/when.ts";
import { Mark } from "../../../ui/Mark.tsx";
import styles from "./TurnView.module.css";

// That the agent goes on, by its mark, whose feathers beat, what it is at if
// that is known, and for how long it has.
export function Working({
  agent,
  at,
  from,
}: {
  agent?: string;
  at?: string;
  from?: string;
}) {
  return (
    <>
      <Mark name={agent} size={18} busy />
      <span className={styles.working}>{at ?? "Working"}</span>
      {from && <Elapsed from={from} />}
    </>
  );
}

function Elapsed({ from }: { from: string }) {
  return <span className={styles.elapsed}>{lasted(from, useNow())}</span>;
}
