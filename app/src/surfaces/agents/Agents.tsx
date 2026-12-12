import { useSuspenseQuery } from "@tanstack/react-query";
import {
  type ErrorComponentProps,
  Link,
  Outlet,
  useParams,
} from "@tanstack/react-router";
import { Plus } from "lucide-react";
import { useState } from "react";
import type { Agent } from "../../client/api.ts";
import { Notice } from "../../shell/Notice.tsx";
import { Failure } from "../../shell/notices.tsx";
import { Panel } from "../../shell/Panel.tsx";
import { useApi, useMe, useSpace } from "../../shell/queries.ts";
import { editsIn } from "../../shell/roles.ts";
import { Find } from "../../ui/Find.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { byName, few, finds } from "../../ui/lists.ts";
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
      finds(sought, [
        agent.name,
        agent.description,
        agent.harness,
        agent.model,
      ]),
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
          {agents.length > few && (
            <div className={styles.finding}>
              <Find label="Find an agent" value={sought} onChange={setSought} />
            </div>
          )}
          {shown.length === 0 ? (
            <p className={styles.none}>None found</p>
          ) : (
            <ul className={styles.agents}>
              {shown.map((agent) => (
                <li key={agent.id}>
                  <Row agent={agent} chosen={agent.id === chosen} />
                </li>
              ))}
            </ul>
          )}
        </Panel>
      )}
      <Outlet />
    </div>
  );
}

// An agent: its name over what it does, beside what runs it.
function Row({ agent, chosen }: { agent: Agent; chosen: boolean }) {
  const open = agent.open_sessions ?? 0;
  return (
    <Link
      to="/s/$space/agents/$agent"
      params={{ space: agent.space, agent: agent.id }}
      className={styles.row}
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
          <span>{open === 1 ? "1 open session" : `${open} open sessions`}</span>
        )}
      </div>
    </Link>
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
