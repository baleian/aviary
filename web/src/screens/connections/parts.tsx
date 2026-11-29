import type { ReactNode } from "react";
import type { Tinted } from "../../api/queries.ts";
import type { Agent } from "../../api/types.ts";
import { label } from "../../lib/format.ts";
import { AgentTile } from "../../ui/Avatar.tsx";
import { Icon } from "../../ui/Icon.tsx";

// Users lists the agents that use a connection.
export function Users({ agents }: { agents: Tinted<Agent>[] }) {
  if (!agents.length) return <div className="used">Not used yet</div>;
  return (
    <div className="used">
      Used by
      {agents.slice(0, 3).map((agent) => (
        <span key={agent.id} className="usr">
          <AgentTile agent={agent} size="xs" />
          {label(agent)}
        </span>
      ))}
      {agents.length > 3 && `and ${agents.length - 3} more`}
    </div>
  );
}

// Find is a search box that filters a list.
export function Find({
  value,
  onChange,
  placeholder,
}: {
  value: string;
  onChange: (value: string) => void;
  placeholder: string;
}) {
  return (
    <label className="inp-i find">
      <Icon name="search" />
      <input
        className="inp"
        placeholder={placeholder}
        aria-label={placeholder}
        value={value}
        onChange={(event) => onChange(event.target.value)}
      />
    </label>
  );
}

// Head is a project page's header: the project, the title and the page's
// actions.
export function Head({
  over,
  title,
  action,
}: {
  over: string;
  title: ReactNode;
  action?: ReactNode;
}) {
  return (
    <div className="pg-h">
      <div>
        <p className="over">{over}</p>
        <h1 className="h1">{title}</h1>
      </div>
      {action && <div className="act">{action}</div>}
    </div>
  );
}

// None is shown in place of a list when nothing matches the search.
export function None({ sought, what }: { sought: string; what: string }) {
  return (
    <p className="sub none-found">
      No {what} matches “{sought.trim()}”.
    </p>
  );
}
