import { Popover } from "@base-ui/react/popover";
import { useQueries, useQuery, useQueryClient } from "@tanstack/react-query";
import { ChevronDown, Plug, Search, SlidersHorizontal } from "lucide-react";
import { useRef, useState } from "react";
import type { Agent, McpServer, Session } from "../../client/api.ts";
import { useApi, useMe, useSpace } from "../../shell/queries.ts";
import { Icon } from "../../ui/Icon.tsx";
import menu from "../../ui/menu.module.css";
import { Switch } from "../../ui/Switch.tsx";
import { Tooltip } from "../../ui/Tooltip.tsx";
import { serverCheckQuery } from "../space/checks.ts";
import { serversQuery } from "../space/queries.ts";
import { keepSession } from "./queries.ts";
import styles from "./Servers.module.css";

// The MCP servers of the session's next turns, where the person writes:
// how many are on, and from there the servers of the space, to turn on and
// off for the session, and to give it its agent's again. Those who may not
// change them see which are on. agent is the session's, of the space. It
// is not there where none is on and the space has none.
export function Servers({
  space,
  session,
  agent,
  manage = false,
}: {
  space: string;
  session: Session;
  agent?: Agent;
  manage?: boolean;
}) {
  const api = useApi();
  const me = useMe();
  const role = useSpace()?.role;
  // Session administrators and owners with edit access can manage servers
  // from either the composer or the session panel.
  const changes =
    !session.ended_at &&
    (me.kind === "anyone" ||
      me.admin ||
      (session.owner?.subject === me.subject && role === "editor"));
  const queryClient = useQueryClient();
  const [open, setOpen] = useState(false);
  const [find, setFind] = useState("");
  const [refused, setRefused] = useState<string>();
  // The servers that were on when the list opened: where each is in the
  // list stays as it was then.
  const [first, setFirst] = useState<readonly string[]>([]);
  const on = (session.mcp_servers ?? []).map((server) => server.id);
  const agents = agent?.mcp_servers ?? [];
  // The space's servers, which those who may change the session's read.
  const servers = useQuery({ ...serversQuery(api, space), enabled: changes });
  const field = useRef<HTMLInputElement>(null);

  // Has the session as the server answers that it is now, or says why the
  // server refused.
  const kept = (asked: Promise<Session>) => {
    setRefused(undefined);
    asked.then(
      (session) => keepSession(queryClient, space, me, session),
      (error: unknown) =>
        setRefused(error instanceof Error ? error.message : String(error)),
    );
  };
  // The tools of each server at a URL, as a check of it lists them, while
  // the list is open: a server is found by its tools too.
  const checks = useQueries({
    queries: (servers.data ?? []).map((server) => ({
      ...serverCheckQuery(api, server),
      enabled: open && server.transport !== "stdio",
    })),
  });
  const tools = new Map(
    (servers.data ?? []).map((server, at) => [
      server.id,
      checks[at]?.data?.tools,
    ]),
  );
  const sought = find.trim().toLowerCase();
  const named = (servers.data ?? []).filter(
    (server) =>
      server.name.toLowerCase().includes(sought) ||
      (sought !== "" &&
        tools
          .get(server.id)
          ?.some((tool) => tool.toLowerCase().includes(sought))),
  );
  const groups: [string, McpServer[]][] = [
    ["On", named.filter((server) => first.includes(server.id))],
    ["Off", named.filter((server) => !first.includes(server.id))],
  ];
  // Whether the session has other servers than its agent.
  const own =
    on.length !== agents.length || on.some((id) => !agents.includes(id));

  // Nothing to show where none is on and the space has none to turn on.
  if (manage && !changes) return null;
  if (on.length === 0 && !(changes && servers.data?.length)) return null;
  return (
    <Popover.Root
      open={open}
      onOpenChange={(open) => {
        if (open) {
          setFirst(on);
          setFind("");
          setRefused(undefined);
        }
        setOpen(open);
      }}
    >
      {manage ? (
        <Popover.Trigger
          className={styles.manage}
          aria-label="Manage MCP servers"
        >
          <Icon glyph={SlidersHorizontal} size={13} /> Manage
        </Popover.Trigger>
      ) : (
        <Tooltip label="MCP servers">
          <Popover.Trigger className={styles.trigger}>
            <Icon glyph={Plug} />
            {on.length > 0 && on.length}
            <Icon glyph={ChevronDown} size={14} />
          </Popover.Trigger>
        </Tooltip>
      )}
      <Popover.Portal>
        <Popover.Positioner
          side={manage ? "bottom" : "top"}
          align={manage ? "end" : "start"}
          sideOffset={8}
        >
          <Popover.Popup
            className={`${menu.popup} ${styles.popup}`}
            aria-label="MCP servers"
            initialFocus={field}
          >
            {changes ? (
              <>
                <label className={styles.find}>
                  <Icon glyph={Search} />
                  <input
                    ref={field}
                    value={find}
                    placeholder="Find a server or a tool"
                    onChange={(event) => setFind(event.target.value)}
                  />
                </label>
                <div className={styles.list}>
                  {servers.isPending && (
                    <p className={styles.note}>Loading the servers</p>
                  )}
                  {servers.isError && (
                    <p className={styles.note}>{servers.error.message}</p>
                  )}
                  {servers.isSuccess && named.length === 0 && (
                    <p className={styles.note}>No such server</p>
                  )}
                  {groups.map(
                    ([name, group]) =>
                      group.length > 0 && (
                        <section key={name} aria-label={name}>
                          <h3>
                            {name} <span>{group.length}</span>
                          </h3>
                          {group.map((server) => (
                            <div key={server.id} className={styles.row}>
                              <span className={styles.name}>{server.name}</span>
                              {agents.includes(server.id) && (
                                <span className={styles.of}>Agent</span>
                              )}
                              {tools.get(server.id) && (
                                <span className={styles.tools}>
                                  {tools.get(server.id)!.length === 1
                                    ? "1 tool"
                                    : `${tools.get(server.id)!.length} tools`}
                                </span>
                              )}
                              <Switch
                                label={server.name}
                                on={on.includes(server.id)}
                                onChange={(enabled) =>
                                  kept(
                                    api.serve(session.id, server.id, enabled),
                                  )
                                }
                              />
                            </div>
                          ))}
                        </section>
                      ),
                  )}
                </div>
                <p className={styles.foot} data-refused={refused && ""}>
                  {refused ?? "From the next message"}
                  {own && (
                    <button
                      type="button"
                      onClick={() => kept(api.serveAgents(session.id))}
                    >
                      Reset to the agent's
                    </button>
                  )}
                </p>
              </>
            ) : (
              <>
                <div className={styles.list}>
                  {on.length === 0 && <p className={styles.note}>None</p>}
                  {(session.mcp_servers ?? []).map((server) => (
                    <div key={server.id} className={styles.row}>
                      <span className={styles.name}>{server.name}</span>
                    </div>
                  ))}
                </div>
                <p className={styles.foot}>
                  The editors of the space change these
                </p>
              </>
            )}
          </Popover.Popup>
        </Popover.Positioner>
      </Popover.Portal>
    </Popover.Root>
  );
}
