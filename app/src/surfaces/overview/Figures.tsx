import { Link } from "@tanstack/react-router";
import type { ReactNode } from "react";
import type { SessionCounts } from "../../client/api.ts";
import { Dot } from "../../ui/Dot.tsx";
import type { Workload } from "../agents/workload.ts";
import { PeriodPicker, WorkloadSummary } from "../agents/WorkloadSummary.tsx";
import type { View } from "../sessions/search.ts";
import styles from "./Figures.module.css";

// The figures of a space, or of an agent of it: how many sessions are in
// each state now, each of which leads to them, and what was asked in a
// period. needs is how many need the person, where that is known better
// than the counts have it.
export function Figures({
  space,
  agent,
  counts,
  needs = counts?.needs_response,
  workload,
}: {
  space: string;
  agent?: string;
  counts?: SessionCounts;
  needs?: number;
  workload: Workload;
}) {
  const now = (name: string, view: View, count?: number, dot?: ReactNode) => (
    <div>
      <dt>
        <Link
          to="/s/$space/sessions"
          params={{ space }}
          search={{
            ...(view !== "open" && { view }),
            ...(agent && { agent: [agent] }),
          }}
        >
          {name}
        </Link>
        {!!count && dot}
      </dt>
      <dd data-none={!count || undefined}>
        {count?.toLocaleString("en-US") ?? "—"}
      </dd>
    </div>
  );
  return (
    <div className={styles.figures}>
      <section aria-label="Sessions now">
        <h2>Now</h2>
        <dl>
          {now("Needs you", "needs", needs, <Dot state="waiting" silent />)}
          {now("Running", "running", counts?.running)}
          {now("Queued", "queued", counts?.queued)}
          {now(
            "Failed",
            "failed",
            counts?.failed,
            <Dot state="failed" silent />,
          )}
          {now("Open", "open", counts?.open)}
        </dl>
      </section>
      <section aria-label="Workload">
        <h2>
          <PeriodPicker small workload={workload} />
        </h2>
        <WorkloadSummary period={counts?.period} />
      </section>
    </div>
  );
}
