import { Link } from "@tanstack/react-router";
import type { ReactNode } from "react";
import type { SessionCounts, SessionPeriod } from "../../client/api.ts";
import { Dot } from "../../ui/Dot.tsx";
import { amount } from "../../ui/when.ts";
import { tokenDetails, type Workload } from "../agents/workload.ts";
import { PeriodPicker } from "../agents/Period.tsx";
import type { View } from "../sessions/search.ts";
import styles from "./Figures.module.css";

// How many sessions of a space, or of an agent of it, are in each state
// now, on a line. Each number leads to the sessions. needs is how many need
// the person, where that is known better than the counts have it.
export function Now({
  space,
  agent,
  counts,
  needs = counts?.needs_response,
}: {
  space: string;
  agent?: string;
  counts?: SessionCounts;
  needs?: number;
}) {
  const now = (name: string, view: View, count?: number, dot?: ReactNode) => (
    <div>
      <dt>
        {!!count && dot}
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
      </dt>
      <dd data-none={!count || undefined}>
        {count?.toLocaleString("en-US") ?? "—"}
      </dd>
    </div>
  );
  return (
    <section aria-label="Sessions now">
      <dl className={styles.now}>
        {now("Needs you", "needs", needs, <Dot state="waiting" silent />)}
        {now(
          "Running",
          "running",
          counts?.running,
          <Dot state="running" silent />,
        )}
        {now(
          "In background",
          "background",
          counts?.background,
          <Dot state="background" silent />,
        )}
        {now("Queued", "queued", counts?.queued)}
        {now("Failed", "failed", counts?.failed, <Dot state="failed" silent />)}
        {now("Open", "open", counts?.open)}
      </dl>
    </section>
  );
}

// What was asked of the agents of a space, or of one, in the period that
// the person chooses. Tokens can be absent even when every request has
// completed.
export function Usage({
  period,
  workload,
}: {
  period?: SessionPeriod;
  workload: Workload;
}) {
  const {
    requests,
    failed_requests: failed,
    distinct_sessions: active,
  } = period ?? {};
  const tokens = period?.usage?.total_tokens;
  const figure = (name: string, count?: number, title?: string) => (
    <div title={title}>
      <dt>{name}</dt>
      <dd data-none={!count || undefined}>
        {count === undefined
          ? "—"
          : name === "Tokens"
            ? amount(count)
            : count.toLocaleString("en-US")}
      </dd>
    </div>
  );
  return (
    <section aria-label="Workload" className={styles.usage}>
      <header>
        <h2>Usage</h2>
        <PeriodPicker small workload={workload} />
      </header>
      <dl>
        {figure("Requests", requests)}
        {figure("Tokens", tokens, tokenDetails(period))}
        {figure(
          "Active sessions",
          active,
          "Sessions that received at least one request in this period",
        )}
        {figure(
          "Failed requests",
          failed,
          requests && failed
            ? `${((100 * failed) / requests).toFixed(1)}% of requests`
            : undefined,
        )}
      </dl>
    </section>
  );
}
