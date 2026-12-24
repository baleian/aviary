import { useSuspenseQuery } from "@tanstack/react-query";
import {
  type ErrorComponentProps,
  Link,
  linkOptions,
  useParams,
} from "@tanstack/react-router";
import { SquarePen } from "lucide-react";
import { useState } from "react";
import type { Agent, SessionCounts } from "../../client/api.ts";
import { Notice } from "../../shell/Notice.tsx";
import { Failure } from "../../shell/notices.tsx";
import page from "../../shell/Page.module.css";
import { useApi, useMe, useSpace } from "../../shell/queries.ts";
import { editsIn } from "../../shell/roles.ts";
import { useSettings } from "../../shell/settings.ts";
import { Dot } from "../../ui/Dot.tsx";
import { Find } from "../../ui/Find.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { byName, finds } from "../../ui/lists.ts";
import { Mark } from "../../ui/Mark.tsx";
import { Segmented } from "../../ui/Segmented.tsx";
import { Select } from "../../ui/Select.tsx";
import { type Column, Table } from "../../ui/Table.tsx";
import table from "../../ui/Table.module.css";
import { Tooltip } from "../../ui/Tooltip.tsx";
import { amount, dayAndTime } from "../../ui/when.ts";
import { ago, type Counted, counted, needing } from "../overview/counts.ts";
import { Directory } from "../space/Directory.tsx";
import { AgentCard } from "./AgentCard.tsx";
import cardStyles from "./AgentCard.module.css";
import styles from "./Agents.module.css";
import { moodOf } from "./mood.ts";
import { PeriodPicker, WorkloadError } from "./Period.tsx";
import { agentsQuery } from "./queries.ts";
import { sortValue, tokenDetails, useWorkload } from "./workload.ts";

// What the agents are in the order of. The most active are those that need
// the person, then those that work, and so on.
const orders = [
  { value: "active", name: "Most active" },
  { value: "name", name: "Name" },
  { value: "open", name: "Open sessions" },
  { value: "requests", name: "Requests" },
  { value: "failed", name: "Failed requests" },
  { value: "tokens", name: "Tokens" },
  { value: "recent", name: "Last active" },
] as const;
type Order = (typeof orders)[number]["value"];

const columns: Column<Order>[] = [
  { name: "Agent", order: "name" },
  { name: "Model" },
  { name: "MCP servers" },
  { name: "Open", number: true, order: "open" },
  { name: "Requests", number: true, order: "requests" },
  { name: "Failed", number: true, order: "failed" },
  { name: "Tokens", number: true, order: "tokens" },
  { name: "Last active", number: true, order: "recent" },
  { name: "" },
];

// The agents of the space, as cards or in a table: what each is and runs
// on, how it is now, and how much it is used.
export function Agents() {
  const { space } = useParams({ from: "/window/s/$space/agents" });
  const agents = useSuspenseQuery(agentsQuery(useApi(), space)).data;
  const workload = useWorkload(space);
  const [{ agentsAs }, change] = useSettings();
  const found = useSpace();
  const me = useMe();
  const edits = found && editsIn(me, found);
  const [sought, setSought] = useState("");
  const [harness, setHarness] = useState("");
  const [order, setOrder] = useState<Order>("active");
  const harnesses = [...new Set(agents.map((a) => a.harness))].sort();
  const by = ({ agent, stats }: Counted) =>
    order === "open"
      ? opened(agent, stats)
      : order === "active" || order === "name"
        ? 0
        : sortValue(stats, order);
  const shown = counted(agents, workload.byAgent, [])
    .filter(
      ({ agent }) =>
        (!harness || agent.harness === harness) &&
        finds(sought, [
          agent.name,
          agent.description,
          agent.harness,
          agent.model,
          ...(agent.mcp_server_names ?? []),
        ]),
    )
    .toSorted((a, b) =>
      order === "active" ? 0 : by(b) - by(a) || byName(a.agent, b.agent),
    );
  const cards = agentsAs === "cards";
  return (
    <Directory
      title="Agents"
      kind="agent"
      none="No agents yet"
      about="Give one a model, the tools it may use and what it is for."
      count={agents.length}
      shown={shown.length}
      pages
      adds={
        edits
          ? linkOptions({ to: "/s/$space/agents/new", params: { space } })
          : undefined
      }
      tools={
        <Segmented
          label="Show agents as"
          value={agentsAs}
          choices={[
            { value: "cards", name: "Cards" },
            { value: "table", name: "Table" },
          ]}
          onChange={(agentsAs) => change({ agentsAs })}
        />
      }
      reset={() => {
        setSought("");
        setHarness("");
      }}
      filters={
        <>
          <Find
            label="Find an agent"
            placeholder="Name, model or MCP server"
            value={sought}
            onChange={setSought}
          />
          {harnesses.length > 1 && (
            <Select
              label="Filter by harness"
              value={harness}
              choices={[
                { value: "", name: "All harnesses" },
                ...harnesses.map((value) => ({ value, name: value })),
              ]}
              onChange={setHarness}
            />
          )}
          <Select
            label="Order"
            value={order}
            choices={orders}
            onChange={setOrder}
          />
          <span className={page.end}>
            <WorkloadError workload={workload} />
            {/* Of cards, only those in the order of it tell what was asked. */}
            {(!cards || ["requests", "failed", "tokens"].includes(order)) && (
              <PeriodPicker workload={workload} />
            )}
          </span>
        </>
      }
    >
      {cards ? (
        <ul className={cardStyles.list}>
          {shown.map((row) => (
            <li key={row.agent.id}>
              <Card row={row} order={order} now={workload.now} />
            </li>
          ))}
        </ul>
      ) : (
        <Table
          label="Agents"
          columns={columns}
          order={order}
          onOrder={(order) => setOrder(order ?? "active")}
          className={styles.agents}
        >
          {shown.map(({ agent, stats }) => (
            <Row key={agent.id} agent={agent} stats={stats} />
          ))}
        </Table>
      )}
    </Directory>
  );
}

// What a card says at its foot: how many sessions are open, or how much
// there is of what the cards are in the order of.
function said({ agent, stats }: Counted, order: Order) {
  const { period, last_active_at: active } = stats ?? {};
  const many = (count = 0, what: string) =>
    count > 0 ? `${count.toLocaleString("en-US")} ${what}` : undefined;
  switch (order) {
    case "requests":
      return many(period?.requests, "requests");
    case "failed":
      return many(period?.failed_requests, "failed");
    case "tokens": {
      const tokens = period?.usage?.total_tokens;
      return tokens ? `${amount(tokens)} tokens` : undefined;
    }
    case "recent":
      return active && (ago(active) === "now" ? "now" : `${ago(active)} ago`);
    default:
      return many(opened(agent, stats), "open");
  }
}

function Card({ row, order, now }: { row: Counted; order: Order; now: Date }) {
  const { agent, stats } = row;
  return (
    <AgentCard
      name={
        <Link
          to="/s/$space/agents/$agent"
          params={{ space: agent.space, agent: agent.id }}
        >
          {agent.name}
        </Link>
      }
      bird={agent.name}
      description={agent.description}
      model={agent.model}
      aside={said(row, order)}
      state={moodOf(stats, now)}
      badge={
        stats?.needs_response ? (
          <>
            <Dot state="waiting" silent />
            {needing(stats.needs_response)}
          </>
        ) : stats?.running ? (
          <>
            <Dot state="running" silent />
            Working
          </>
        ) : stats?.failed ? (
          <>
            <Dot state="failed" silent />
            {stats.failed} failed
          </>
        ) : undefined
      }
      acts={<Chat agent={agent} className={styles.start} named />}
    />
  );
}

// Begins a chat with the agent.
function Chat({
  agent,
  className,
  named = false,
}: {
  agent: Agent;
  className?: string;
  named?: boolean;
}) {
  const link = (
    <Link
      className={className}
      aria-label={`Chat with ${agent.name}`}
      to="/s/$space/chat/new"
      params={{ space: agent.space }}
      state={{ agent: agent.id }}
    >
      <Icon glyph={SquarePen} size={named ? 14 : 16} />
      {named && "New chat"}
    </Link>
  );
  return named ? link : <Tooltip label="New chat">{link}</Tooltip>;
}

const opened = (agent: Agent, stats?: SessionCounts) =>
  stats?.open ?? agent.open_sessions ?? 0;

function Row({ agent, stats }: { agent: Agent; stats?: SessionCounts }) {
  const servers = agent.mcp_server_names ?? [];
  const period = stats?.period;
  const tokens = period?.usage?.total_tokens;
  const active = stats?.last_active_at;
  const open = opened(agent, stats);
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
          {agent.description && (
            <small title={agent.description}>{agent.description}</small>
          )}
        </span>
        {!!stats?.needs_response && (
          <span className={styles.needs}>
            <Dot state="waiting" silent />
            {needing(stats.needs_response)}
          </span>
        )}
      </span>
      <span role="cell" className={table.lines}>
        <span className={table.cell} title={agent.model}>
          {agent.model}
        </span>
        <small>{agent.harness}</small>
      </span>
      <span
        role="cell"
        className={table.cell}
        data-none={servers.length === 0 || undefined}
        title={servers.join(", ")}
      >
        {servers.join(", ") || "—"}
      </span>
      <span {...number(open)} aria-label={`${open} open sessions`}>
        {open}
      </span>
      <span {...number(period?.requests)}>
        {period?.requests.toLocaleString("en-US") ?? "—"}
      </span>
      <span
        {...number(period?.failed_requests)}
        data-failed={!!period?.failed_requests || undefined}
      >
        {period?.failed_requests.toLocaleString("en-US") ?? "—"}
      </span>
      <span {...number(tokens)} title={tokenDetails(period)}>
        {tokens === undefined ? "—" : amount(tokens)}
      </span>
      <span {...number(active ? 1 : 0)} title={active && dayAndTime(active)}>
        {active ? ago(active) : "—"}
      </span>
      <span role="cell" className={table.over}>
        <Chat agent={agent} className={styles.chat} />
      </span>
    </div>
  );
}

export function AgentsFailed({ error }: ErrorComponentProps) {
  return <Failure title="Could not load the agents" error={error} />;
}

// The address names an agent that the space does not have.
export function NoSuchAgent() {
  return (
    <Notice title="No such agent">
      <p>It may have been deleted.</p>
    </Notice>
  );
}
