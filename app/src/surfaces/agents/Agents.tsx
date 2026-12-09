import { useSuspenseQuery } from "@tanstack/react-query";
import {
  type ErrorComponentProps,
  Link,
  Outlet,
  useParams,
} from "@tanstack/react-router";
import { Plus, Search } from "lucide-react";
import { useState } from "react";
import type { Agent } from "../../client/api.ts";
import { Notice } from "../../shell/Notice.tsx";
import { Failure } from "../../shell/notices.tsx";
import { Panel } from "../../shell/Panel.tsx";
import { useApi, useMe, useSpace } from "../../shell/queries.ts";
import { editsIn } from "../../shell/roles.ts";
import { Icon } from "../../ui/Icon.tsx";
import { Mark } from "../../ui/Mark.tsx";
import registry from "../space/Registry.module.css";
import styles from "./Agents.module.css";
import { agentsQuery } from "./queries.ts";

// The agents of a space, in the order of their names. A wide panel shows
// them in as many columns as fit, and a space with many has what finds
// one by its name, by what it does or by what runs it. The one that is
// chosen, or a new one, is beside the list. The space's editors register
// them.
export function Agents() {
  const { space } = useParams({ from: "/window/s/$space/agents" });
  const { agent: chosen } = useParams({ strict: false });
  const agents = useSuspenseQuery(agentsQuery(useApi(), space)).data;
  const me = useMe();
  const found = useSpace();
  const [sought, setSought] = useState("");
  const shown = agents
    .filter((agent) =>
      [agent.name, agent.description, agent.harness, agent.model]
        .join("\n")
        .toLowerCase()
        .includes(sought.trim().toLowerCase()),
    )
    .toSorted(byName);
  const tools = found && editsIn(me, found) && (
    <Link to="/s/$space/agents/new" params={{ space }} className={registry.new}>
      <Icon glyph={Plus} />
      New
    </Link>
  );
  return (
    <div className={styles.both}>
      {agents.length === 0 ? (
        <Panel title="Agents" tools={tools}>
          <p className={styles.none}>No agents</p>
        </Panel>
      ) : (
        <Panel title="Agents" count={agents.length} tools={tools}>
          {/* A space with a few needs nothing to find one with. */}
          {agents.length > 7 && (
            <div className={styles.finding}>
              <label className={registry.find}>
                <Icon glyph={Search} />
                <input
                  aria-label="Find an agent"
                  placeholder="Find"
                  value={sought}
                  onChange={({ currentTarget }) =>
                    setSought(currentTarget.value)
                  }
                />
              </label>
            </div>
          )}
          {shown.length === 0 ? (
            <p className={registry.none}>None found</p>
          ) : (
            <ul className={styles.agents}>
              {shown.map((agent) => (
                <Row
                  key={agent.id}
                  agent={agent}
                  chosen={agent.id === chosen}
                />
              ))}
            </ul>
          )}
        </Panel>
      )}
      <Outlet />
    </div>
  );
}

function Row({ agent, chosen }: { agent: Agent; chosen: boolean }) {
  const open = agent.open_sessions ?? 0;
  return (
    <li>
      <Link
        to="/s/$space/agents/$agent"
        params={{ space: agent.space, agent: agent.id }}
        aria-current={chosen ? "true" : undefined}
      >
        <Mark name={agent.name} />
        <div className={styles.what}>
          <b>{agent.name}</b>
          {agent.description && <span>{agent.description}</span>}
        </div>
        <div className={styles.how}>
          <span>
            {agent.harness} · {agent.model}
          </span>
          {open > 0 && (
            <span>
              {open === 1 ? "1 open session" : `${open} open sessions`}
            </span>
          )}
        </div>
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

const names = new Intl.Collator(undefined, {
  sensitivity: "base",
  numeric: true,
});

function byName(a: Agent, b: Agent): number {
  return names.compare(a.name, b.name) || a.id.localeCompare(b.id);
}
