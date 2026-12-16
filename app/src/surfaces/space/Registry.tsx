import { useQueries } from "@tanstack/react-query";
import { Link, type LinkOptions } from "@tanstack/react-router";
import { ChevronRight, Cpu, Plug, RefreshCw, Terminal } from "lucide-react";
import { type ReactNode, useState } from "react";
import type { Agent } from "../../client/api.ts";
import { Find } from "../../ui/Find.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import { byName, finds } from "../../ui/lists.ts";
import { Segmented } from "../../ui/Segmented.tsx";
import { outcome, type providerCheckQuery } from "./checks.ts";
import { Answers, Used } from "./Form.tsx";
import { Directory } from "./Directory.tsx";
import styles from "./Registry.module.css";

export function Registry<Item extends { id: string; name: string }>({
  title,
  none,
  finding,
  items,
  known,
  chosen,
  adds,
  line,
  listed,
}: {
  title: string;
  none: string;
  finding: string;
  items: Item[];
  known: (item: Item) => (string | undefined)[];
  chosen?: string;
  adds?: LinkOptions;
  listed: "models" | "tools";
  line: (item: Item) => {
    to: LinkOptions;
    what: ReactNode;
    users: Agent[];
    local?: boolean;
    check?: ReturnType<typeof providerCheckQuery>;
  };
}) {
  const [sought, setSought] = useState("");
  const [filter, setFilter] = useState<"all" | "issues" | "unused">("all");
  const rows = items.toSorted(byName).map((item) => ({ item, ...line(item) }));
  // Only editors have checks. A command has no endpoint to check.
  const checkable = rows.flatMap((row) =>
    row.check ? [{ id: row.item.id, query: row.check }] : [],
  );
  const checks = useQueries({ queries: checkable.map((c) => c.query) });
  const status = new Map(checkable.map(({ id }, i) => [id, checks[i]!]));
  const issues = rows.filter(({ item }) => {
    const check = status.get(item.id);
    return check?.isError || (check?.data && !outcome(check.data, listed).well);
  });
  const unused = rows.filter((row) => row.users.length === 0);
  const shown = { all: rows, issues, unused }[filter].filter(
    ({ item, users }) =>
      finds(sought, [
        ...known(item),
        ...users.map((u) => u.name),
        ...(status.get(item.id)?.data?.[listed] ?? []),
      ]),
  );
  const providers = listed === "models";
  const choices = [
    { value: "all", name: "All" },
    ...(checkable.length || filter === "issues"
      ? [{ value: "issues" as const, name: `Issues (${issues.length})` }]
      : []),
    { value: "unused", name: `Unused (${unused.length})` },
  ] as const;
  return (
    <Directory
      title={title}
      count={items.length}
      shown={shown.length}
      none={none}
      kind={providers ? "provider" : "server"}
      glyph={providers ? Cpu : Plug}
      adds={adds}
      subtitle={
        providers
          ? "Model endpoints and the agents that use them."
          : "Tools available to agents through the Model Context Protocol."
      }
      reset={() => {
        setSought("");
        setFilter("all");
      }}
      filters={
        <>
          <Find
            label={finding}
            placeholder={
              providers
                ? checkable.length
                  ? "Search providers, models or agents…"
                  : "Search providers or agents…"
                : checkable.length
                  ? "Search servers, tools or agents…"
                  : "Search servers or agents…"
            }
            value={sought}
            onChange={setSought}
          />
          <Segmented
            label="Filter connections"
            value={filter}
            choices={choices}
            onChange={setFilter}
          />
          {checks.length > 0 && (
            <IconButton
              glyph={RefreshCw}
              label="Recheck connections"
              disabled={checks.some((c) => c.isFetching)}
              onClick={() => checks.forEach((c) => void c.refetch())}
            />
          )}
        </>
      }
    >
      <div className={styles.table}>
        <div className={styles.labels} aria-hidden>
          <span>{providers ? "Provider" : "Server"}</span>
          <span>Used by</span>
          <span>{adds ? "Connection" : ""}</span>
        </div>
        <ul className={styles.rows}>
          {shown.map(({ item, local, to, what, users }) => {
            const check = status.get(item.id);
            return (
              <li key={item.id}>
                <Link
                  {...to}
                  aria-current={item.id === chosen ? "true" : undefined}
                >
                  <span
                    className={styles.symbol}
                    data-local={local || undefined}
                    data-model={providers || undefined}
                  >
                    <Icon
                      glyph={local ? Terminal : providers ? Cpu : Plug}
                      size={18}
                    />
                  </span>
                  <span className={styles.what}>
                    <b>{item.name}</b>
                    <span>{what}</span>
                  </span>
                  <span className={styles.how}>
                    <Used agents={users} />
                    {local ? (
                      <span className={styles.state}>Runs in the sandbox</span>
                    ) : (
                      check && <Answers check={check} listed={listed} />
                    )}
                  </span>
                  <Icon glyph={ChevronRight} size={15} />
                </Link>
              </li>
            );
          })}
        </ul>
      </div>
    </Directory>
  );
}
