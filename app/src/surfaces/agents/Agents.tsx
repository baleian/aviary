import { useSuspenseQuery } from "@tanstack/react-query";
import { type ErrorComponentProps, useParams } from "@tanstack/react-router";
import { useState } from "react";
import type { Agent } from "../../client/api.ts";
import { Failure } from "../../shell/notices.tsx";
import { Panel } from "../../shell/Panel.tsx";
import { useApi } from "../../shell/queries.ts";
import { Find } from "../../ui/Find.tsx";
import { few, finds } from "../../ui/finds.ts";
import { Mark } from "../../ui/Mark.tsx";
import styles from "./Agents.module.css";
import { agentsQuery } from "./queries.ts";

// The agents of a space, in the order of their names. A wide panel shows
// them in as many columns as fit, and a space with many has what finds
// one by its name, by what it does or by what runs it.
export function Agents() {
  const { space } = useParams({ from: "/window/s/$space/agents" });
  const agents = useSuspenseQuery(agentsQuery(useApi(), space)).data;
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
  if (agents.length === 0) {
    return (
      <Panel title="Agents">
        <p className={styles.none}>No agents</p>
      </Panel>
    );
  }
  return (
    <Panel title="Agents" count={agents.length}>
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
              <Row agent={agent} />
            </li>
          ))}
        </ul>
      )}
    </Panel>
  );
}

// An agent: its name over what it does, beside what runs it.
function Row({ agent }: { agent: Agent }) {
  const open = agent.open_sessions ?? 0;
  return (
    <div className={styles.row}>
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
    </div>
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
