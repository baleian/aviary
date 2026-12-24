import type { SessionPeriod } from "../../client/api.ts";
import { Segmented } from "../../ui/Segmented.tsx";
import { amount } from "../../ui/when.ts";
import { periods, tokenDetails, type Workload } from "./workload.ts";
import styles from "./WorkloadSummary.module.css";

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
      Workload unavailable.{" "}
      <button type="button" onClick={() => workload.query.refetch()}>
        Try again
      </button>
    </p>
  );
}

// What was asked of the agents in a period. Tokens can be absent even when
// every request has completed.
export function WorkloadSummary({ period }: { period?: SessionPeriod }) {
  const { requests, failed_requests: failed } = period ?? {};
  const tokens = period?.usage?.total_tokens;
  return (
    <dl className={styles.metrics}>
      <div>
        <dt>Requests</dt>
        <dd data-none={!requests || undefined}>
          {requests?.toLocaleString("en-US") ?? "—"}
        </dd>
      </div>
      <div
        title={
          requests && failed
            ? `${((100 * failed) / requests).toFixed(1)}% of requests`
            : undefined
        }
      >
        <dt>Failed requests</dt>
        <dd
          data-none={!failed || undefined}
          data-failed={!!failed || undefined}
        >
          {failed?.toLocaleString("en-US") ?? "—"}
        </dd>
      </div>
      <div title="Sessions that received at least one request in this period">
        <dt>Active sessions</dt>
        <dd data-none={!period?.distinct_sessions || undefined}>
          {period?.distinct_sessions.toLocaleString("en-US") ?? "—"}
        </dd>
      </div>
      <div title={tokenDetails(period)}>
        <dt>Tokens</dt>
        <dd data-none={!tokens || undefined}>
          {tokens === undefined ? "—" : amount(tokens)}
        </dd>
      </div>
    </dl>
  );
}
