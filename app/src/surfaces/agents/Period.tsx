import { Segmented } from "../../ui/Segmented.tsx";
import { periods, type Workload } from "./workload.ts";
import styles from "./Period.module.css";

export function PeriodPicker({
  workload,
  small,
}: {
  workload: Workload;
  small?: boolean;
}) {
  return (
    <Segmented
      small={small}
      label="Workload period"
      value={workload.period}
      onChange={workload.setPeriod}
      choices={periods}
    />
  );
}

export function WorkloadError({ workload }: { workload: Workload }) {
  if (!workload.query.isError) return null;
  return (
    <p className={styles.error} role="alert">
      Usage is unavailable.{" "}
      <button type="button" onClick={() => workload.query.refetch()}>
        Try again
      </button>
    </p>
  );
}
