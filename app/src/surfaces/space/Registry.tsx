import { useQueries } from "@tanstack/react-query";
import { Link, type LinkOptions } from "@tanstack/react-router";
import { RefreshCw } from "lucide-react";
import { type ReactNode, useState } from "react";
import type { Agent } from "../../client/api.ts";
import page from "../../shell/Page.module.css";
import { Find } from "../../ui/Find.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import { byName, finds } from "../../ui/lists.ts";
import { Segmented } from "../../ui/Segmented.tsx";
import { Table } from "../../ui/Table.tsx";
import table from "../../ui/Table.module.css";
import { outcome, type providerCheckQuery } from "./checks.ts";
import { Answers, Used } from "./Form.tsx";
import { Directory } from "./Directory.tsx";
import styles from "./Registry.module.css";

// What a space has registered of a kind, in a table: where each is, how many
// agents use it, and for the space's editors, who check it, how it answers.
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
  return (
    <Directory
      title={title}
      count={items.length}
      shown={shown.length}
      none={none}
      kind={providers ? "provider" : "server"}
      adds={adds}
      reset={() => {
        setSought("");
        setFilter("all");
      }}
      filters={
        <>
          <Find
            label={finding}
            placeholder={`Name, ${providers ? "model" : "tool"} or agent`}
            value={sought}
            onChange={setSought}
          />
          <Segmented
            plain
            label="Filter connections"
            value={filter}
            choices={[
              { value: "all", name: "All" },
              ...(checkable.length || filter === "issues"
                ? [
                    {
                      value: "issues" as const,
                      name: "Issues",
                      count: issues.length,
                    },
                  ]
                : []),
              { value: "unused", name: "Unused", count: unused.length },
            ]}
            onChange={setFilter}
          />
          {checks.length > 0 && (
            <span className={page.end}>
              <IconButton
                glyph={RefreshCw}
                label="Recheck connections"
                disabled={checks.some((c) => c.isFetching)}
                onClick={() => checks.forEach((c) => void c.refetch())}
              />
            </span>
          )}
        </>
      }
    >
      <div className={styles.room}>
        <Table
          label={title}
          columns={[
            { name: "Name" },
            { name: providers ? "Endpoint" : "Endpoint or command" },
            { name: "Used by" },
            { name: "Connection" },
          ]}
          className={styles.table}
        >
          {shown.map(({ item, local, to, what, users }) => {
            const check = status.get(item.id);
            return (
              <div role="row" key={item.id} className={table.row}>
                <span role="cell" className={table.name}>
                  <Link
                    {...to}
                    className={table.link}
                    aria-current={item.id === chosen ? "true" : undefined}
                  >
                    {item.name}
                  </Link>
                </span>
                <span role="cell" className={`${table.cell} ${styles.what}`}>
                  {what}
                </span>
                <span
                  role="cell"
                  className={table.cell}
                  data-none={users.length === 0 || undefined}
                  title={users.map((user) => user.name).join(", ")}
                >
                  <Used agents={users} />
                </span>
                <span role="cell">
                  {local ? (
                    <span className={styles.state}>Runs in the sandbox</span>
                  ) : check ? (
                    <Answers check={check} listed={listed} />
                  ) : (
                    <span className={styles.state}>—</span>
                  )}
                </span>
              </div>
            );
          })}
        </Table>
      </div>
    </Directory>
  );
}
