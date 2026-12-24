import { Link } from "@tanstack/react-router";
import { useState } from "react";
import { fresh, type SessionSummary } from "../../client/api.ts";
import { Caption } from "../../ui/Caption.tsx";
import { Mark } from "../../ui/Mark.tsx";
import { type Column, Table } from "../../ui/Table.tsx";
import table from "../../ui/Table.module.css";
import { amount, dayAndTime } from "../../ui/when.ts";
import { periodName } from "../usage/period.ts";
import { tokenDetails, usePeriod } from "../usage/useUsage.ts";
import styles from "./AgentTicks.module.css";
import {
  activityLabel,
  ago,
  type Counted,
  orderedBy,
  sessionTitle,
  stateLabels,
  type State,
} from "./counts.ts";
import overview from "./Overview.module.css";

const states: State[] = [
  "needs",
  "waits",
  "running",
  "background",
  "queued",
  "failed",
  "idle",
  "ended",
];

type Order = "requests" | "failed" | "tokens" | "recent" | "open";
// note says when that was which was asked.
const columns = (note: string): Column<Order>[] => [
  { name: "Agent" },
  { name: "Latest sessions", note: "Up to 20, the newest on the right" },
  { name: "Open", number: true, order: "open" },
  { name: "Requests", number: true, order: "requests", note },
  { name: "Failed", number: true, order: "failed", note },
  { name: "Tokens", number: true, order: "tokens", note },
  { name: "Last active", number: true, order: "recent" },
];

// How a session is, as its tick tells.
const tickOf = ({ status, needs_response }: SessionSummary) =>
  status !== "waiting" ? status : needs_response ? "needs" : "waits";

const opened = ({ agent, stats }: Counted) =>
  stats?.open ?? agent.open_sessions ?? 0;

// The agents of the space, each with its latest sessions and what was
// asked of it in the period: those that need the person first, unless the
// person puts them in another order.
export function AgentTicks({ rows }: { rows: Counted[] }) {
  const [order, setOrder] = useState<Order>();
  const [period] = usePeriod();
  const ordered = !order
    ? rows
    : rows.toSorted((a, b) =>
        order === "open"
          ? opened(b) - opened(a)
          : orderedBy(b, order) - orderedBy(a, order),
      );
  // The legend names what is drawn.
  const drawn = new Set<string>(
    rows.flatMap(({ sessions }) => sessions.map(tickOf)),
  );
  return (
    <section aria-label="Agents" className={styles.room}>
      <header className={overview.head}>
        <h2>Agents</h2>
        <span>{rows.length}</span>
        <div className={styles.legend}>
          {states
            .filter((state) => drawn.has(state))
            .map((state) => (
              <span key={state}>
                <i data-kind={state} />
                {stateLabels[state]}
              </span>
            ))}
        </div>
      </header>
      <Table
        label="Agents"
        columns={columns(periodName(period))}
        order={order}
        onOrder={setOrder}
        className={styles.agents}
      >
        {ordered.map((row) => (
          <AgentRow row={row} key={row.agent.id} />
        ))}
      </Table>
    </section>
  );
}

function AgentRow({ row }: { row: Counted }) {
  const { agent, stats, asked, sessions } = row;
  const open = opened(row);
  const tokens = fresh(asked?.usage);
  const recent = sessions.toReversed();
  const active = stats?.last_active_at ?? sessions[0]?.active_at;
  const label = stats ? activityLabel(stats) : "—";
  const number = (count?: number) => ({
    role: "cell",
    className: table.number,
    "data-none": !count || undefined,
  });
  return (
    <div role="row" className={table.row}>
      <span role="cell" className={table.name}>
        <Mark name={agent.name} size={18} busy={!!stats?.running} />
        <span className={table.lines}>
          <Link
            className={table.link}
            to="/s/$space/agents/$agent"
            params={{ space: agent.space, agent: agent.id }}
          >
            {agent.name}
          </Link>
          <small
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
      </span>
      <span role="cell">
        <span
          className={`${styles.ticks} ${table.over}`}
          role="group"
          aria-label={`Recent sessions for ${agent.name}, newest on the right`}
        >
          {recent.map((session, index) => {
            const state = tickOf(session);
            const title = sessionTitle(session);
            const now = state === "unknown" ? "Unknown" : stateLabels[state];
            const last = dayAndTime(session.active_at);
            return (
              <Caption key={session.id} name={title} note={`${now} · ${last}`}>
                <Link
                  aria-label={`${title} · ${now} · #${recent.length - index} from latest · ${last}`}
                  className={styles.tick}
                  data-kind={state}
                  to="/s/$space/chat/$session"
                  params={{ space: agent.space, session: session.id }}
                />
              </Caption>
            );
          })}
        </span>
      </span>
      <span {...number(open)} aria-label={`${open} open sessions`}>
        {open.toLocaleString("en-US")}
      </span>
      <span {...number(asked?.requests)}>
        {asked?.requests.toLocaleString("en-US") ?? "—"}
      </span>
      <span
        {...number(asked?.failed_requests)}
        data-failed={!!asked?.failed_requests || undefined}
      >
        {asked?.failed_requests.toLocaleString("en-US") ?? "—"}
      </span>
      <span {...number(tokens)} title={tokenDetails(asked)}>
        {tokens === undefined ? "—" : amount(tokens)}
      </span>
      <span {...number(active ? 1 : 0)} title={active && dayAndTime(active)}>
        {active ? ago(active) : "—"}
      </span>
    </div>
  );
}
