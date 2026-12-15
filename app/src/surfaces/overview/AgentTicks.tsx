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
  ago,
  type Counted,
  sessionTitle,
  stateLabels,
  type State,
} from "./counts.ts";
import styles from "./Overview.module.css";
import table from "./AgentTicks.module.css";

const limit = 20;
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
  { value: "turns", name: "Most turns" },
  { value: "tokens", name: "Most tokens" },
  { value: "recent", name: "Last active" },
  { value: "open", name: "Most open" },
] as const;

export function AgentTicks({
  rows,
  loading,
  loaded,
  partial,
  fetching,
  more,
}: {
  rows: Counted[];
  loading: boolean;
  loaded: number;
  partial: boolean;
  fetching: boolean;
  more: () => void;
}) {
  const space = useSpace()!;
  const [order, setOrder] =
    useState<(typeof orders)[number]["value"]>("priority");
  const ordered =
    order === "priority"
      ? rows
      : rows.toSorted((a, b) => {
          if (order === "recent")
            return (
              (b.active ? Date.parse(b.active) : 0) -
              (a.active ? Date.parse(a.active) : 0)
            );
          if (order === "open")
            return (b.agent.open_sessions ?? 0) - (a.agent.open_sessions ?? 0);
          return (b[order] ?? -1) - (a[order] ?? -1);
        });
  return (
    <section aria-label="Agents" className={styles.panel}>
      <header className={styles.head}>
        <h2>Agent workload</h2>
        <span>{rows.length}</span>
        <div className={table.sort}>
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
              <span>Turns</span>
              <span>Tokens</span>
              <span>Last active</span>
            </div>
            <ul className={table.agents}>
              {ordered.map((row) => (
                <AgentRow row={row} key={row.agent.id} loading={loading} />
              ))}
            </ul>
          </div>
          {!loading && (
            <footer className={table.scope}>
              <span>
                Up to {limit} recent sessions per row, newest on the right.
                Turns and reported tokens cover{" "}
                {partial ? "the latest " : "all "}
                {loaded} {loaded === 1 ? "session" : "sessions"} in this space.
              </span>
              {partial && (
                <button type="button" disabled={fetching} onClick={more}>
                  {fetching ? "Loading…" : "Load more"}
                </button>
              )}
            </footer>
          )}
        </>
      )}
    </section>
  );
}

function AgentRow({ row, loading }: { row: Counted; loading: boolean }) {
  const {
    agent,
    needs,
    waits,
    running,
    queued,
    failed,
    unseen,
    active,
    sessions,
    turns,
    tokens,
  } = row;
  const open = agent.open_sessions ?? 0;
  const recent = sessions.slice(0, limit).reverse();
  const going = [
    needs > 0 && (needs === 1 ? "Needs you" : `${needs} need you`),
    running > 0 && `${running} running`,
    queued > 0 && `${queued} queued`,
    waits > 0 && `${waits} waiting`,
    failed > 0 && `${failed} failed`,
  ].filter(Boolean);
  const label = loading
    ? "—"
    : going.length
      ? going.join(" · ")
      : unseen
        ? "Unknown"
        : row.idle
          ? `${row.idle} idle`
          : "No open sessions";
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
            title={
              [
                ...going,
                row.idle > 0 && `${row.idle} idle`,
                unseen > 0 && `${unseen} unknown`,
              ]
                .filter(Boolean)
                .join(" · ") || label
            }
            data-attention={
              needs > 0 ? "needs" : failed > 0 ? "failed" : undefined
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
        {sessions.length > limit && <small>+{sessions.length - limit}</small>}
        {!recent.length && <small>—</small>}
        {recent.map(({ session, state }, index) => {
          const n = session.last_turn?.seq ?? 0;
          const tokens = session.usage?.total_tokens;
          const title = [
            sessionTitle(session),
            stateLabels[state],
            `#${recent.length - index} from latest`,
            `${n} ${n === 1 ? "turn" : "turns"}`,
            tokens !== undefined && `${amount(tokens)} tokens`,
            dayAndTime(session.active_at),
          ]
            .filter(Boolean)
            .join(" · ");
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
        <b>
          {loading || (!sessions.length && unseen)
            ? "—"
            : turns.toLocaleString("en-US")}
        </b>
        <small> turns</small>
      </span>
      <span
        className={table.metric}
        title={
          tokens !== undefined
            ? `${tokens.toLocaleString("en-US")} reported tokens`
            : undefined
        }
      >
        <b>{tokens === undefined ? "—" : amount(tokens)}</b>
        <small> tokens</small>
      </span>
      <span className={table.time} title={active && dayAndTime(active)}>
        {active ? ago(active) : "—"}
      </span>
    </li>
  );
}
