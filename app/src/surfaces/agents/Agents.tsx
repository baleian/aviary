import { useSuspenseQuery } from "@tanstack/react-query";
import {
  type ErrorComponentProps,
  Link,
  linkOptions,
  useParams,
} from "@tanstack/react-router";
import {
  Bird,
  Cpu,
  LayoutGrid,
  List,
  MessageSquarePlus,
  MessagesSquare,
  Plug,
} from "lucide-react";
import { useState } from "react";
import type { Agent } from "../../client/api.ts";
import { Notice } from "../../shell/Notice.tsx";
import { Failure } from "../../shell/notices.tsx";
import { useSettings } from "../../shell/settings.ts";
import { Select } from "../../ui/Select.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import { Directory } from "../space/Directory.tsx";
import { useApi, useMe, useSpace } from "../../shell/queries.ts";
import { editsIn } from "../../shell/roles.ts";
import { Find } from "../../ui/Find.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { byName, finds } from "../../ui/lists.ts";
import { Mark } from "../../ui/Mark.tsx";
import styles from "./Agents.module.css";
import { agentsQuery } from "./queries.ts";

const orders = [
  { value: "name", name: "Name A–Z" },
  { value: "open", name: "Most open sessions" },
  { value: "updated", name: "Last updated" },
] as const;

export function Agents() {
  const { space } = useParams({ from: "/window/s/$space/agents" });
  const { agent: chosen } = useParams({ strict: false });
  const agents = useSuspenseQuery(agentsQuery(useApi(), space)).data;
  const found = useSpace();
  const me = useMe();
  const edits = found && editsIn(me, found);
  const [settings, change] = useSettings();
  const [sought, setSought] = useState("");
  const [harness, setHarness] = useState("");
  const [order, setOrder] = useState<(typeof orders)[number]["value"]>("name");
  const harnesses = [...new Set(agents.map((a) => a.harness))].sort();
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
    .toSorted((a, b) => {
      if (order === "open")
        return (b.open_sessions ?? 0) - (a.open_sessions ?? 0) || byName(a, b);
      if (order === "updated")
        return (
          Date.parse(b.updated_at) - Date.parse(a.updated_at) || byName(a, b)
        );
      return byName(a, b);
    });
  return (
    <Directory
      title="Agents"
      count={agents.length}
      shown={shown.length}
      glyph={Bird}
      none="No agents"
      kind="agent"
      subtitle="Browse agents by model, harness or connected tools."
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
            placeholder="Search agents…"
            value={sought}
            onChange={setSought}
          />
          <Select
            label="Filter by harness"
            value={harness}
            choices={[
              { value: "", name: "All harnesses" },
              ...harnesses.map((value) => ({ value, name: value })),
            ]}
            onChange={setHarness}
          />
          <Select
            label="Sort agents"
            value={order}
            choices={orders}
            onChange={setOrder}
          />
          <div className={styles.layout}>
            <IconButton
              label="Card view"
              glyph={LayoutGrid}
              pressed={settings.directory === "cards"}
              onClick={() => change({ directory: "cards" })}
            />
            <IconButton
              label="List view"
              glyph={List}
              pressed={settings.directory === "list"}
              onClick={() => change({ directory: "list" })}
            />
          </div>
        </>
      }
    >
      <ul className={styles.agents} data-view={settings.directory}>
        {shown.map((agent) => (
          <Row key={agent.id} agent={agent} chosen={chosen === agent.id} />
        ))}
      </ul>
    </Directory>
  );
}

function Row({ agent, chosen }: { agent: Agent; chosen: boolean }) {
  const open = agent.open_sessions ?? 0;
  const servers = agent.mcp_servers?.length ?? 0;
  return (
    <li className={styles.row} data-chosen={chosen || undefined}>
      <Link
        className={styles.detail}
        to="/s/$space/agents/$agent"
        params={{ space: agent.space, agent: agent.id }}
        aria-current={chosen ? "true" : undefined}
      >
        <Mark name={agent.name} large />
        <div className={styles.identity}>
          <b title={agent.name}>{agent.name}</b>
          <span
            className={styles.model}
            title={agent.harness + " · " + agent.model}
          >
            <Icon glyph={Cpu} size={13} />
            {agent.harness} · {agent.model}
          </span>
        </div>
        <span className={styles.description}>
          {agent.description || "No description"}
        </span>
        <span className={styles.meta}>
          <span>
            <Icon glyph={MessagesSquare} size={14} />
            {open === 0
              ? "0 open"
              : open === 1
                ? "1 open session"
                : open + " open sessions"}
          </span>
          {servers > 0 && (
            <span title={agent.mcp_server_names?.join(", ")}>
              <Icon glyph={Plug} size={14} />
              {servers} MCP
            </span>
          )}
        </span>
      </Link>
      <Link
        className={styles.chat}
        aria-label={`Chat with ${agent.name}`}
        to="/s/$space/chat/new"
        params={{ space: agent.space }}
        state={{ agent: agent.id }}
      >
        <Icon glyph={MessageSquarePlus} size={15} />
        <span>Chat</span>
      </Link>
    </li>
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
