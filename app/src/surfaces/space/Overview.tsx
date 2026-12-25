import { useQuery } from "@tanstack/react-query";
import { Link, linkOptions, type LinkOptions } from "@tanstack/react-router";
import { ChevronRight } from "lucide-react";
import type { ReactNode } from "react";
import { Group, Page, Row } from "../../shell/Page.tsx";
import { useApi, useMe, useSpace } from "../../shell/queries.ts";
import { roleName } from "../../shell/roles.ts";
import { Icon } from "../../ui/Icon.tsx";
import { agentsQuery } from "../agents/queries.ts";
import styles from "./Overview.module.css";
import { providersQuery, serversQuery } from "./queries.ts";

const day = new Intl.DateTimeFormat("en-US", {
  year: "numeric",
  month: "short",
  day: "numeric",
});

// What a space is: the caller's role in it with what it lets them do, and
// what the space has, each of which has pages of its own.
export function Overview() {
  // The route found the space.
  const space = useSpace()!;
  const me = useMe();
  const api = useApi();
  const agents = useQuery(agentsQuery(api, space.name)).data;
  const providers = useQuery(providersQuery(api, space.name)).data;
  const servers = useQuery(serversQuery(api, space.name)).data;
  const role = me.admin
    ? "Administrator"
    : space.role
      ? roleName(space.role)
      : undefined;
  const changes = me.admin || space.role === "editor";
  const vault = space.secret_provider?.vault;
  const params = { space: space.name };
  return (
    <Page title="Space settings">
      <Group title="General">
        <Row name="Name">{space.name}</Row>
        {role && (
          <Row
            name="Your role"
            note={
              changes
                ? "You can talk to its agents, and register and change what it has."
                : "You can talk to its agents. An editor changes what it has."
            }
          >
            {role}
          </Row>
        )}
        <Row name="Created">{day.format(new Date(space.created_at))}</Row>
      </Group>
      <Group title="In this space">
        <Row name="Agents">
          <To to={linkOptions({ to: "/s/$space/agents", params })}>
            {agents?.length}
          </To>
        </Row>
        <Row name="Model providers">
          <To to={linkOptions({ to: "/s/$space/manage/providers", params })}>
            {providers?.length}
          </To>
        </Row>
        <Row name="MCP servers">
          <To to={linkOptions({ to: "/s/$space/manage/mcp-servers", params })}>
            {servers?.length}
          </To>
        </Row>
        <Row
          name="Secret store"
          note={
            vault
              ? undefined
              : "Whoever runs the installation can declare one for the space."
          }
        >
          {vault ? (
            <To
              to={linkOptions({ to: "/s/$space/manage/secret-store", params })}
            >
              {vault.path}
            </To>
          ) : (
            "None"
          )}
        </Row>
      </Group>
    </Page>
  );
}

function To({ to, children }: { to: LinkOptions; children: ReactNode }) {
  return (
    <Link {...to} className={styles.to}>
      {children ?? "—"}
      <Icon glyph={ChevronRight} size={14} />
    </Link>
  );
}
