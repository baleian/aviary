import { useSuspenseQuery } from "@tanstack/react-query";
import { type ErrorComponentProps, useParams } from "@tanstack/react-router";
import type { Agent } from "../../client/api.ts";
import { Failure } from "../../shell/notices.tsx";
import { Panel } from "../../shell/Panel.tsx";
import { useApi } from "../../shell/queries.ts";
import { Mark } from "../../ui/Mark.tsx";
import styles from "./Agents.module.css";
import { agentsQuery } from "./queries.ts";

// The agents of a space, in the order of their names. A wide panel shows
// them in as many columns as fit.
export function Agents() {
  const { space } = useParams({ from: "/window/s/$space/agents" });
  const agents = useSuspenseQuery(agentsQuery(useApi(), space)).data;
  if (agents.length === 0) {
    return (
      <Panel title="Agents">
        <p className={styles.none}>No agents</p>
      </Panel>
    );
  }
  return (
    <Panel title="Agents" count={agents.length}>
      <ul className={styles.agents}>
        {agents.toSorted(byName).map((agent) => (
          <Row key={agent.id} agent={agent} />
        ))}
      </ul>
    </Panel>
  );
}

function Row({ agent }: { agent: Agent }) {
  const open = agent.open_sessions ?? 0;
  return (
    <li>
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
    </li>
  );
}

export function AgentsFailed({ error }: ErrorComponentProps) {
  return <Failure title="Could not load the agents" error={error} />;
}

const names = new Intl.Collator(undefined, {
  sensitivity: "base",
  numeric: true,
});

function byName(a: Agent, b: Agent): number {
  return names.compare(a.name, b.name) || a.id.localeCompare(b.id);
}
