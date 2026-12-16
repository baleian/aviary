import { Link } from "@tanstack/react-router";
import { ArrowRight, ArrowUpRight } from "lucide-react";
import { useState } from "react";
import { useSpace } from "../../shell/queries.ts";
import { Icon } from "../../ui/Icon.tsx";
import { Mark } from "../../ui/Mark.tsx";
import { Select } from "../../ui/Select.tsx";
import { Tooltip } from "../../ui/Tooltip.tsx";
import { amount, dayAndTime } from "../../ui/when.ts";
import {
  activityLabel,
  ago,
  type Counted,
  sessionTitle,
  stateLabels,
  type State,
} from "./counts.ts";
import {
  type Workload,
  workloadOrders,
  sortValue,
  tokenDetails,
} from "../agents/workload.ts";
import { PeriodPicker, WorkloadSummary } from "../agents/WorkloadSummary.tsx";
import styles from "./Overview.module.css";
import table from "./AgentTicks.module.css";

const states: State[] = [
  "idle",
  "running",
  "queued",
  "needs",
  "waits",
  "failed",
  "ended",
];
const orders = [
  { value: "priority", name: "Priority" },
  ...workloadOrders,
  { value: "open", name: "Most open" },
] as const;

export function AgentTicks({
  rows,
  workload,
}: {
  rows: Counted[];
  workload: Workload;
}) {
  const total = workload.stats?.total.period;
  const peak = rows.reduce(
    (max, row) => Math.max(max, row.stats?.period.requests ?? 0),
    0,
  );
  const space = useSpace()!;
  const [order, setOrder] =
    useState<(typeof orders)[number]["value"]>("priority");
  const ordered =
    order === "priority"
      ? rows
      : rows.toSorted((a, b) => {
          if (order === "open")
            return (
              (b.stats?.open ?? b.agent.open_sessions ?? 0) -
              (a.stats?.open ?? a.agent.open_sessions ?? 0)
            );
          return sortValue(b.stats, order) - sortValue(a.stats, order);
        });
  return (
    <section aria-label="Agents" className={styles.panel}>
      <header className={`${styles.head} ${table.head}`}>
        <h2>Agent workload</h2>
        <span>{rows.length}</span>
        <div className={table.sort}>
          <PeriodPicker workload={workload} />
          <Select
            label="Sort agent workload"
            choices={orders}
            value={order}
            onChange={setOrder}
          />
        </div>
        <Link
          className={table.all}
          to="/s/$space/agents"
          params={{ space: space.name }}
        >
          View all <Icon glyph={ArrowUpRight} size={14} />
        </Link>
      </header>
      {!rows.length ? (
        <p className={styles.none}>No agents in this space yet.</p>
      ) : (
        <>
          <div className={table.total}>
            <WorkloadSummary period={total} />
          </div>
          <div className={table.legend}>
            {states.map((state) => (
              <span key={state}>
                <i data-kind={state} />
                {stateLabels[state]}
              </span>
            ))}
          </div>
          <div key={order} className={table.scroll}>
            <div className={table.columns} aria-hidden>
              <span>Agent</span>
              <span>
                Recent sessions <ArrowRight size={13} /> Latest
              </span>
              <span>Open</span>
              <span>Requests</span>
              <span title="Failed requests in the selected period">Failed</span>
              <span>Tokens</span>
              <span>Last active</span>
            </div>
            <ul className={table.agents}>
              {ordered.map((row) => (
                <AgentRow row={row} key={row.agent.id} peak={peak} />
              ))}
            </ul>
          </div>
          <footer className={table.scope}>
            <span>Last 20 sessions per agent · Newest on the right</span>
            {total && (
              <span>
                {workload.interval} · Token usage reported for{" "}
                {total.reported_requests.toLocaleString("en-US")} of{" "}
                {total.requests.toLocaleString("en-US")} requests
              </span>
            )}
          </footer>
        </>
      )}
    </section>
  );
}

function AgentRow({ row, peak }: { row: Counted; peak: number }) {
  const { agent, stats, sessions } = row;
  const open = stats?.open ?? agent.open_sessions ?? 0;
  const period = stats?.period;
  const tokens = period?.usage?.total_tokens;
  const recent = sessions.toReversed();
  const active = stats?.last_active_at ?? sessions[0]?.active_at;
  const label = stats ? activityLabel(stats) : "—";
  return (
    <li>
      <Link
        className={table.who}
        to="/s/$space/agents/$agent"
        params={{ space: agent.space, agent: agent.id }}
      >
        <Mark name={agent.name} />
        <span>
          <b title={agent.name}>{agent.name}</b>
          <small
            title={label}
            data-attention={
              stats?.needs_response
                ? "needs"
                : stats?.failed
                  ? "failed"
                  : undefined
            }
          >
            {label}
          </small>
        </span>
      </Link>
      <div
        className={table.ticks}
        role="group"
        aria-label={`Recent sessions for ${agent.name}, newest on the right`}
      >
        {!recent.length && <small>—</small>}
        {recent.map((session, index) => {
          const state =
            session.status === "waiting"
              ? session.needs_response
                ? "needs"
                : "waits"
              : session.status;
          const title = [
            sessionTitle(session),
            state === "unknown" ? "Unknown" : stateLabels[state],
            `#${recent.length - index} from latest`,
            dayAndTime(session.active_at),
          ].join(" · ");
          return (
            <Tooltip label={title} key={session.id}>
              <Link
                className={table.tick}
                data-kind={state}
                to="/s/$space/chat/$session"
                params={{ space: agent.space, session: session.id }}
              />
            </Tooltip>
          );
        })}
      </div>
      <span className={table.metric} aria-label={`${open} open sessions`}>
        <b>{open}</b>
        <small> open</small>
      </span>
      <span className={table.metric}>
        <b>{period?.requests.toLocaleString("en-US") ?? "—"}</b>
        <small> requests</small>
        {period && peak > 0 && (
          <span className={table.track} aria-hidden>
            {period.requests > 0 && (
              <i style={{ width: `${(100 * period.requests) / peak}%` }} />
            )}
          </span>
        )}
      </span>
      <span
        className={table.metric}
        data-failed={!!period?.failed_requests || undefined}
      >
        <b>{period?.failed_requests.toLocaleString("en-US") ?? "—"}</b>
        <small> failed</small>
      </span>
      <span className={table.metric} title={tokenDetails(period)}>
        <b>{tokens === undefined ? "—" : amount(tokens)}</b>
        <small> tokens</small>
      </span>
      <span className={table.time} title={active && dayAndTime(active)}>
        {active ? ago(active) : "—"}
      </span>
    </li>
  );
}
