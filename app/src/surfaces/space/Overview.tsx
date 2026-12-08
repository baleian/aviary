import { useQuery, useSuspenseQuery } from "@tanstack/react-query";
import { Link, useParams } from "@tanstack/react-router";
import { ChevronRight } from "lucide-react";
import type {
  Header,
  McpServer,
  Provider,
  Space,
  Value,
} from "../../client/api.ts";
import { Page, Row } from "../../shell/Page.tsx";
import { useApi, useMe, useSpace } from "../../shell/queries.ts";
import { editsIn, roleName } from "../../shell/roles.ts";
import { Button } from "../../ui/Button.tsx";
import { Dot } from "../../ui/Dot.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { agentsQuery } from "../agents/queries.ts";
import { serversQuery } from "../chat/queries.ts";
import styles from "./Overview.module.css";
import { providersQuery, storeCheckQuery } from "./queries.ts";

const day = new Intl.DateTimeFormat("en-US", {
  year: "numeric",
  month: "short",
  day: "numeric",
});

// What a space is: the caller's role in it, how much it has registered,
// and the secret store that it declares. Its editors see its model
// providers and MCP servers, and whether the store has the keys that their
// values name.
export function Overview() {
  const { space: name } = useParams({ from: "/window/s/$space/manage/" });
  // The route found the space.
  const space = useSpace()!;
  const me = useMe();
  const api = useApi();
  const edits = editsIn(me, space);
  const agents = useSuspenseQuery(agentsQuery(api, name)).data;
  const providers = useQuery({
    ...providersQuery(api, name),
    enabled: edits,
  }).data;
  const servers = useQuery({ ...serversQuery(api, name), enabled: edits }).data;
  const role = me.admin
    ? "Administrator"
    : space.role
      ? roleName(space.role)
      : undefined;
  return (
    <Page title={space.name}>
      {role && <Row name="Your role">{role}</Row>}
      <Row name="Created">{day.format(new Date(space.created_at))}</Row>
      <Link
        to="/s/$space/agents"
        params={{ space: name }}
        className={styles.to}
      >
        <span>Agents</span>
        <Counted count={agents.length} />
        <Icon glyph={ChevronRight} size={14} />
      </Link>
      {edits && (
        <>
          <Link
            to="/s/$space/manage/providers"
            params={{ space: name }}
            replace
            state={(state) => state}
            className={styles.to}
          >
            <span>Model providers</span>
            <Counted count={providers?.length} />
            <Icon glyph={ChevronRight} size={14} />
          </Link>
          <Link
            to="/s/$space/manage/mcp-servers"
            params={{ space: name }}
            replace
            state={(state) => state}
            className={styles.to}
          >
            <span>MCP servers</span>
            <Counted count={servers?.length} />
            <Icon glyph={ChevronRight} size={14} />
          </Link>
        </>
      )}
      <Store
        space={space}
        // Who names a key is known once both are read.
        named={edits && providers && servers ? { providers, servers } : null}
        checks={edits}
      />
    </Page>
  );
}

// How many there are, once that is known.
function Counted({ count }: { count?: number }) {
  return <span className={styles.count}>{count ?? ""}</span>;
}

// The secret store that the space declares: where it is, and for those who
// check it whether it is reached and which of the keys that the space's
// values name it has, those that it lacks first.
function Store({
  space,
  named,
  checks,
}: {
  space: Space;
  named: { providers: Provider[]; servers: McpServer[] } | null;
  checks: boolean;
}) {
  const vault = space.secret_provider?.vault;
  const check = useQuery({
    ...storeCheckQuery(useApi(), space.name),
    enabled: checks && vault !== undefined,
  });
  if (!vault) return <Row name="Secret store">None</Row>;
  const keys = (check.data?.keys ?? []).toSorted(
    (a, b) => Number(a.present) - Number(b.present),
  );
  const missing = keys.filter((key) => !key.present).length;
  return (
    <section className={styles.store} aria-label="Secret store">
      <h2>Secret store</h2>
      <dl className={styles.facts}>
        <dt>Kind</dt>
        <dd>Vault or OpenBao</dd>
        <dt>Address</dt>
        <dd>{vault.address}</dd>
        <dt>Mount</dt>
        <dd>{vault.mount}</dd>
        <dt>Path</dt>
        <dd>{vault.path}</dd>
      </dl>
      {checks && (
        <div className={styles.check}>
          {check.isFetching ? (
            <span className={styles.state}>
              <Dot state="running" silent />
              Checking
            </span>
          ) : check.error ? (
            <span className={styles.state}>
              <Dot state="failed" silent />
              {check.error.message}
            </span>
          ) : check.data?.reached ? (
            <span className={styles.state}>
              <i className={styles.well} aria-hidden />
              Reached
              {keys.length > 0 && (
                <span className={styles.aside}>
                  {keys.length === 1 ? "1 key" : `${keys.length} keys`}
                  {missing > 0 && `, ${missing} missing`}
                </span>
              )}
            </span>
          ) : (
            <span className={styles.state}>
              <Dot state="failed" silent />
              Not reached
              {check.data?.reason && (
                <span className={styles.aside}>{check.data.reason}</span>
              )}
            </span>
          )}
          <Button
            tone="quiet"
            disabled={check.isFetching}
            onClick={() => void check.refetch()}
          >
            Check again
          </Button>
        </div>
      )}
      {keys.length > 0 && (
        <ul className={styles.keys} aria-label="Keys">
          {keys.map(({ key, present }) => (
            <li key={key}>
              {present ? (
                <i className={styles.well} aria-hidden />
              ) : (
                <Dot state="failed" silent />
              )}
              <code>{key}</code>
              <span className={styles.users}>
                {named ? usersOf(key, named).join(", ") : ""}
              </span>
              {!present && <b>Missing</b>}
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

// What names the key of the secret store, of the space's providers and MCP
// servers: each by its name, with the header whose value the key is unless
// it is the provider's own key.
function usersOf(
  key: string,
  { providers, servers }: { providers: Provider[]; servers: McpServer[] },
): string[] {
  const names = (value: Value) =>
    "secret" in value && "key" in value.secret && value.secret.key === key;
  const headers = (resource: { name: string; headers?: Header[] }) =>
    (resource.headers ?? [])
      .filter(names)
      .map((header) => `${resource.name} (${header.name})`);
  return [
    ...providers.flatMap((provider) => [
      ...(provider.api_key && names(provider.api_key) ? [provider.name] : []),
      ...headers(provider),
    ]),
    ...servers.flatMap(headers),
  ];
}
