import { useSuspenseQuery } from "@tanstack/react-query";
import {
  type ErrorComponentProps,
  Link,
  linkOptions,
  useParams,
} from "@tanstack/react-router";
import { MessageSquarePlus } from "lucide-react";
import { useState } from "react";
import type { Agent, SessionCounts } from "../../client/api.ts";
import { Notice } from "../../shell/Notice.tsx";
import { Failure } from "../../shell/notices.tsx";
import page from "../../shell/Page.module.css";
import { useApi, useMe, useSpace } from "../../shell/queries.ts";
import { editsIn } from "../../shell/roles.ts";
import { Find } from "../../ui/Find.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { byName, finds } from "../../ui/lists.ts";
import { Mark } from "../../ui/Mark.tsx";
import { Select } from "../../ui/Select.tsx";
import { type Column, Table } from "../../ui/Table.tsx";
import table from "../../ui/Table.module.css";
import { Tooltip } from "../../ui/Tooltip.tsx";
import { amount, dayAndTime } from "../../ui/when.ts";
import { ago } from "../overview/counts.ts";
import { Directory } from "../space/Directory.tsx";
import styles from "./Agents.module.css";
import { agentsQuery } from "./queries.ts";
import { sortValue, tokenDetails, useWorkload } from "./workload.ts";
import { PeriodPicker, WorkloadError } from "./WorkloadSummary.tsx";

type Order = "name" | "open" | "requests" | "failed" | "tokens" | "recent";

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

// The agents of the space, in a table: what each is and runs on, and how
// much it is used.
export function Agents() {
  const { space } = useParams({ from: "/window/s/$space/agents" });
  const agents = useSuspenseQuery(agentsQuery(useApi(), space)).data;
  const workload = useWorkload(space);
  const found = useSpace();
  const me = useMe();
  const edits = found && editsIn(me, found);
  const [sought, setSought] = useState("");
  const [harness, setHarness] = useState("");
  const [order, setOrder] = useState<Order>("name");
  const harnesses = [...new Set(agents.map((a) => a.harness))].sort();
  const statsOf = (agent: Agent) => workload.byAgent.get(agent.id);
  const by = (agent: Agent) =>
    order === "name"
      ? 0
      : order === "open"
        ? opened(agent, statsOf(agent))
        : sortValue(statsOf(agent), order);
  const shown = agents
    .filter(
      (a) =>
        (!harness || a.harness === harness) &&
        finds(sought, [
          a.name,
          a.description,
          a.harness,
          a.model,
          ...(a.mcp_server_names ?? []),
        ]),
    )
    .toSorted((a, b) => by(b) - by(a) || byName(a, b));
  return (
    <Directory
      title="Agents"
      kind="agent"
      none="No agents"
      count={agents.length}
      shown={shown.length}
      pages
      adds={
        edits
          ? linkOptions({ to: "/s/$space/agents/new", params: { space } })
          : undefined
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
          <span className={page.end}>
            <WorkloadError workload={workload} />
            <PeriodPicker workload={workload} />
          </span>
        </>
      }
    >
      <Table
        label="Agents"
        columns={columns}
        order={order}
        onOrder={(order) => setOrder(order ?? "name")}
        className={styles.agents}
      >
        {shown.map((agent) => (
          <Row key={agent.id} agent={agent} stats={statsOf(agent)} />
        ))}
      </Table>
    </Directory>
  );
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
        <Mark name={agent.name} />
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
        <Tooltip label="New chat">
          <Link
            className={styles.chat}
            aria-label={`Chat with ${agent.name}`}
            to="/s/$space/chat/new"
            params={{ space: agent.space }}
            state={{ agent: agent.id }}
          >
            <Icon glyph={MessageSquarePlus} />
          </Link>
        </Tooltip>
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
