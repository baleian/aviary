import type { Tinted } from "../api/queries.ts";
import type { Agent, Project } from "../api/types.ts";
import { cls } from "../lib/cls.ts";
import { initials, label, pick } from "../lib/format.ts";
import { Icon, Use } from "./Icon.tsx";
import type { Who } from "./who.ts";

export function Avatar({
  who,
  size,
}: {
  who: Who;
  size?: "xs" | "sm" | "lg" | "xl";
}) {
  if (!who.known) {
    return (
      <span className={cls("av anon", size)} title={who.title || who.name}>
        <Icon name="user" />
      </span>
    );
  }
  const color = ["", "a2", "a3", "a4"][pick(who.key || who.name, 4)];
  return (
    <span className={cls("av", color, size)} title={who.name}>
      {initials(who.name)}
    </span>
  );
}

export function ProjectTile({
  project,
  size,
}: {
  project: Tinted<Project>;
  size?: "lg";
}) {
  const color = ["", "p2", "p3", "p4"][project.tint % 4];
  return (
    <span className={cls("pt", color, size)} aria-hidden="true">
      {label(project)[0]}
    </span>
  );
}

// AgentTile is an agent's picture: a bird in one of six colors.
export function AgentTile({
  agent,
  size,
}: {
  agent: Tinted<Agent>;
  size?: "xs" | "md" | "xl" | "xxl";
}) {
  return (
    <span className={cls("at", `t${(agent.tint % 6) + 1}`, size)}>
      <Use symbol="bird" />
    </span>
  );
}

export function RoleBadge({ role }: { role: string }) {
  return (
    <span className={`role r-${role}`}>
      {role === "auditor" && <Icon name="eye" />}
      {role}
    </span>
  );
}

// AdminTile stands for the administration where a project shows its tile.
export function AdminTile() {
  return (
    <span className="pt admin" aria-hidden="true">
      <Icon name="shield" />
    </span>
  );
}

export function AdminBadge({ text = "Admin" }: { text?: string }) {
  return (
    <span className="adm">
      <Icon name="shield" />
      {text}
    </span>
  );
}
