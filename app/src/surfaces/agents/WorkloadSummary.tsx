import type { SessionPeriod } from "../../client/api.ts";
import { Segmented } from "../../ui/Segmented.tsx";
import { amount } from "../../ui/when.ts";
import { periods, tokenDetails, type Workload } from "./workload.ts";
import styles from "./WorkloadSummary.module.css";

export function PeriodPicker({ workload }: { workload: Workload }) {
  return (
    <Segmented
      small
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

// The same three figures are comparable in cards, list rows and totals.
// Tokens can be absent even when every request has completed.
export function WorkloadSummary({
  period,
  compact = false,
}: {
  period?: SessionPeriod;
  compact?: boolean;
}) {
  const tokens = period?.usage?.total_tokens;
  return (
    <dl className={styles.metrics} data-compact={compact || undefined}>
      <div>
        <dt>Requests</dt>
        <dd>{period?.requests.toLocaleString("en-US") ?? "—"}</dd>
      </div>
      {!compact && (
        <div title="Sessions that received at least one request in this period">
          <dt>Unique sessions</dt>
          <dd>{period?.distinct_sessions.toLocaleString("en-US") ?? "—"}</dd>
        </div>
      )}
      <div>
        <dt>{compact ? "Failed" : "Failed requests"}</dt>
        <dd data-failed={!!period?.failed_requests || undefined}>
          {period?.failed_requests.toLocaleString("en-US") ?? "—"}
        </dd>
      </div>
      {!compact && (
        <>
          <div title="Requests received in this period that still need an answer">
            <dt>Still waiting</dt>
            <dd>{period?.waiting_requests.toLocaleString("en-US") ?? "—"}</dd>
          </div>
          <div title="Sessions that ended in this period, regardless of when they received their last request">
            <dt>Sessions ended</dt>
            <dd>{period?.ended_sessions.toLocaleString("en-US") ?? "—"}</dd>
          </div>
        </>
      )}
      <div title={tokenDetails(period)}>
        <dt>{compact ? "Tokens" : "Reported tokens"}</dt>
        <dd>{tokens === undefined ? "—" : amount(tokens)}</dd>
      </div>
    </dl>
  );
}
