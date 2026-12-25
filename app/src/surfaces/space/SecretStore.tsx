import { useQuery, useSuspenseQuery } from "@tanstack/react-query";
import { Link, linkOptions, type LinkOptions } from "@tanstack/react-router";
import { Cpu, type LucideIcon, Plug, RefreshCw } from "lucide-react";
import { useState } from "react";
import type { McpServer, Provider, Space, Value } from "../../client/api.ts";
import { Heading } from "../../shell/Heading.tsx";
import page from "../../shell/Page.module.css";
import { useApi, useMe, useSpace } from "../../shell/queries.ts";
import { editsIn } from "../../shell/roles.ts";
import { Button } from "../../ui/Button.tsx";
import { Dot } from "../../ui/Dot.tsx";
import { Find } from "../../ui/Find.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import { finds } from "../../ui/lists.ts";
import { Segmented } from "../../ui/Segmented.tsx";
import { Table } from "../../ui/Table.tsx";
import table from "../../ui/Table.module.css";
import { ConnectionTabs } from "./ConnectionTabs.tsx";
import { providersQuery, serversQuery, storeCheckQuery } from "./queries.ts";
import styles from "./SecretStore.module.css";

type Vault = NonNullable<NonNullable<Space["secret_provider"]>["vault"]>;

// The secret store that the space declares: where it is, and the keys of
// it that the values of the space's model providers and MCP servers name,
// each with what names it. Its editors see whether the store is reached
// and has each key.
export function SecretStore() {
  // The route found the space.
  const space = useSpace()!;
  const vault = space.secret_provider?.vault;
  return (
    <section className={page.page} aria-label="Secret store">
      {vault ? (
        <Keys key={space.name} space={space} vault={vault} />
      ) : (
        <>
          <Heading title="Connections" tabs={<ConnectionTabs />} />
          <div className={page.none}>
            <h2>No secret store</h2>
            <p>
              This space does not declare one, so it keeps the keys of its
              connections itself.
            </p>
          </div>
        </>
      )}
    </section>
  );
}

function Keys({ space, vault }: { space: Space; vault: Vault }) {
  const api = useApi();
  const checks = editsIn(useMe(), space);
  const providers = useSuspenseQuery(providersQuery(api, space.name)).data;
  const servers = useSuspenseQuery(serversQuery(api, space.name)).data;
  const check = useQuery({
    ...storeCheckQuery(api, space.name),
    enabled: checks,
  });
  const [sought, setSought] = useState("");
  const [filter, setFilter] = useState<"all" | "missing">("all");
  // A store that is not reached tells of no key whether it has it.
  const has = new Map(
    check.data?.reached
      ? check.data.keys?.map(({ key, present }) => [key, present])
      : [],
  );
  const all = keysOf(space.name, providers, servers);
  const missing = all.filter(({ key }) => has.get(key) === false);
  const ordered = [...missing, ...all.filter((one) => !missing.includes(one))];
  const shown = (filter === "missing" ? missing : ordered).filter(
    ({ key, users }) => finds(sought, [key, ...users.map((user) => user.name)]),
  );
  return (
    <>
      <Heading title="Connections" tabs={<ConnectionTabs />} />
      <dl className={styles.place}>
        {checks && (
          <div>
            <dt>Connection</dt>
            <dd role="status">
              <Connection check={check} />
              <IconButton
                glyph={RefreshCw}
                label="Check again"
                disabled={check.isFetching}
                onClick={() => void check.refetch()}
              />
            </dd>
          </div>
        )}
        <div>
          <dt>Kind</dt>
          <dd>Vault or OpenBao</dd>
        </div>
        <div>
          <dt>Address</dt>
          <dd>
            <code>{vault.address}</code>
          </dd>
        </div>
        <div>
          <dt>Mount</dt>
          <dd>
            <code>{vault.mount}</code>
          </dd>
        </div>
        <div>
          <dt>Path</dt>
          <dd>
            <code>{vault.path}</code>
          </dd>
        </div>
      </dl>
      {all.length > 0 && (
        <div className={page.toolbar}>
          <Find
            label="Find a key"
            placeholder="Key, provider or server"
            value={sought}
            onChange={setSought}
          />
          {checks && (
            <Segmented
              plain
              label="Filter keys"
              value={filter}
              choices={[
                { value: "all", name: "All" },
                { value: "missing", name: "Missing", count: missing.length },
              ]}
              onChange={setFilter}
            />
          )}
        </div>
      )}
      <div className={page.scroll}>
        {all.length === 0 ? (
          <div className={page.none}>
            <h2>No keys in use</h2>
            <p>
              A model provider or an MCP server can name a key of this store in
              place of keeping one.
            </p>
          </div>
        ) : shown.length === 0 ? (
          <div className={page.none}>
            <h2>None found</h2>
            <Button
              onClick={() => {
                setSought("");
                setFilter("all");
              }}
            >
              Clear filters
            </Button>
          </div>
        ) : (
          <div className={styles.room}>
            <Table
              label="Keys"
              columns={[
                { name: "Key" },
                { name: "Used by" },
                ...(checks ? [{ name: "Status" }] : []),
              ]}
              className={`${styles.keys} ${checks ? "" : styles.read}`}
            >
              {shown.map(({ key, users }) => (
                <div role="row" key={key} className={table.row}>
                  <span role="cell" className={styles.key}>
                    <code>{key}</code>
                  </span>
                  <span role="cell" className={styles.users}>
                    {users.map(({ name, header, glyph, to }) => (
                      <span key={`${name} ${header}`}>
                        <Icon glyph={glyph} size={14} />
                        <Link {...to}>{name}</Link>
                        {header && <small>{header} header</small>}
                      </span>
                    ))}
                  </span>
                  {checks && (
                    <span role="cell">
                      <Status has={has.get(key)} checking={check.isFetching} />
                    </span>
                  )}
                </div>
              ))}
            </Table>
          </div>
        )}
      </div>
    </>
  );
}

function Connection({
  check,
}: {
  check: {
    isFetching: boolean;
    error: Error | null;
    data?: { reached: boolean; reason?: string };
  };
}) {
  if (check.isFetching) {
    return (
      <span className={styles.state}>
        <Dot state="running" silent />
        Checking
      </span>
    );
  }
  if (check.data?.reached && !check.error) {
    return (
      <span className={styles.state}>
        <Dot state="well" silent />
        Reached
      </span>
    );
  }
  const reason = check.error ? check.error.message : check.data?.reason;
  return (
    <span className={styles.state} data-failed>
      <Dot state="failed" silent />
      {check.error ? "Not checked" : "Not reached"}
      {reason && <span title={reason}>{reason}</span>}
    </span>
  );
}

// Whether the store has a key, once it is known.
function Status({ has, checking }: { has?: boolean; checking: boolean }) {
  if (has === undefined) {
    return (
      <span className={styles.state} data-unknown>
        {checking ? "Checking" : "Unknown"}
      </span>
    );
  }
  return (
    <span className={styles.state} data-failed={!has || undefined}>
      <Dot state={has ? "well" : "failed"} silent />
      {has ? "Found" : "Missing"}
    </span>
  );
}

// What names a key: a provider or an MCP server, and the header whose
// value the key is unless it is the provider's own key.
interface User {
  name: string;
  header?: string;
  glyph: LucideIcon;
  to: LinkOptions;
}

// The keys that the values of the space's providers and MCP servers name,
// in the order of their names.
function keysOf(
  space: string,
  providers: Provider[],
  servers: McpServer[],
): { key: string; users: User[] }[] {
  const keys = new Map<string, User[]>();
  const named = (value: Value | undefined, user: User) => {
    if (!value || !("secret" in value) || !("key" in value.secret)) return;
    const { key } = value.secret;
    keys.set(key, [...(keys.get(key) ?? []), user]);
  };
  for (const { id, name, api_key, headers } of providers) {
    const user = {
      name,
      glyph: Cpu,
      to: linkOptions({
        to: "/s/$space/manage/providers/$provider",
        params: { space, provider: id },
      }),
    };
    named(api_key, user);
    headers?.forEach((one) => named(one, { ...user, header: one.name }));
  }
  for (const { id, name, headers } of servers) {
    const user = {
      name,
      glyph: Plug,
      to: linkOptions({
        to: "/s/$space/manage/mcp-servers/$server",
        params: { space, server: id },
      }),
    };
    headers?.forEach((one) => named(one, { ...user, header: one.name }));
  }
  return [...keys]
    .map(([key, users]) => ({ key, users }))
    .sort((a, b) => a.key.localeCompare(b.key));
}
