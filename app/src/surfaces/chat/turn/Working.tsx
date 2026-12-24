import { useNow } from "../../../ui/now.ts";
import { lasted } from "../../../ui/when.ts";
import { Wings } from "../../../ui/Wings.tsx";
import styles from "./TurnView.module.css";

// That the agent goes on, and for how long it has.
export function Working({ from }: { from?: string }) {
  return (
    <>
      <Wings />
      <span className={styles.working}>Working</span>
      {from && <Elapsed from={from} />}
    </>
  );
}

function Elapsed({ from }: { from: string }) {
  return <span className={styles.elapsed}>{lasted(from, useNow())}</span>;
}
