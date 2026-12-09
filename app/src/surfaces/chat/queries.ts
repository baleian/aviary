import {
  type InfiniteData,
  infiniteQueryOptions,
  type QueryClient,
  queryOptions,
} from "@tanstack/react-query";
import { type Api, type Me, pageSize, type Session } from "../../client/api.ts";

// A page of a list of sessions, and whether the list has more after it.
interface Page {
  sessions: Session[];
  more: boolean;
}

// Which sessions a list has: those that have not ended, those that have,
// or both.
export type Which = "open" | "ended" | "both";

// The sessions of a space, a page at a time, those that got a message last
// first: with agents, the sessions of those agents alone. A list has the
// sessions that have not ended unless which says otherwise.
export const sessionsQuery = (
  api: Api,
  space: string,
  mine: boolean,
  agents: readonly string[] = [],
  which: Which = "open",
) =>
  infiniteQueryOptions({
    // The agents of a list are in the order of their IDs, in whatever
    // order they were chosen.
    queryKey: [
      "sessions",
      agents.length > 0
        ? { space, mine, which, agents: agents.toSorted() }
        : { space, mine, which },
    ],
    queryFn: async ({ pageParam, signal }): Promise<Page> => {
      const sessions = await api.sessions(
        space,
        {
          before: pageParam,
          mine,
          agents,
          ...(which !== "both" && { ended: which === "ended" }),
        },
        signal,
      );
      return { sessions, more: sessions.length === pageSize.sessions };
    },
    initialPageParam: undefined as Session | undefined,
    getNextPageParam: (page, pages) =>
      page.more ? pages.flatMap((other) => other.sessions).at(-1) : undefined,
  });

// The few sessions of an agent that got a message last, of those that
// have not ended.
export const recentQuery = (api: Api, agent: string, mine: boolean) =>
  queryOptions({
    queryKey: ["sessions", { agent, mine, which: "open" }],
    queryFn: ({ signal }) => api.recent(agent, mine, signal),
  });

// The MCP servers of a space, which its editors read.
export const serversQuery = (api: Api, space: string) =>
  queryOptions({
    queryKey: ["mcp-servers", space],
    queryFn: ({ signal }) => api.mcpServers(space, signal),
  });

export const sessionQuery = (api: Api, id: string) =>
  queryOptions({
    queryKey: ["session", id],
    queryFn: ({ signal }) => api.session(id, signal),
  });

// The turns of a session, a page at a time, newest first.
export const turnsQuery = (api: Api, session: string) =>
  infiniteQueryOptions({
    queryKey: ["turns", session],
    queryFn: ({ pageParam, signal }) => api.turns(session, pageParam, signal),
    initialPageParam: undefined as number | undefined,
    getNextPageParam: (page) =>
      page.length < pageSize.turns ? undefined : page.at(-1)?.seq,
  });

// Keeps a session of the space as the server tells that it is now: in
// what was read of it, and in the lists that were read, where it belongs
// in each.
export function keepSession(
  queryClient: QueryClient,
  space: string,
  me: Me,
  session: Session,
) {
  if (queryClient.getQueryState(["session", session.id])) {
    queryClient.setQueryData(["session", session.id], session);
  }
  const own = session.owner?.subject === me.subject;
  for (const { queryKey } of queryClient
    .getQueryCache()
    .findAll({ queryKey: ["sessions"] })) {
    const of = queryKey[1] as {
      space?: string;
      agent?: string;
      agents?: string[];
      mine: boolean;
      which: Which;
    };
    if (of.space !== undefined && of.space !== space) continue;
    const listed =
      (of.agent === undefined || of.agent === session.agent_id) &&
      (of.agents === undefined || of.agents.includes(session.agent_id)) &&
      (!of.mine || own) &&
      (of.which === "both" ||
        (of.which === "ended") === (session.ended_at !== undefined));
    queryClient.setQueryData<InfiniteData<Page> | Session[]>(
      queryKey,
      (read) => {
        if (!read) return read;
        if (Array.isArray(read)) {
          return among(read, session, listed, false).slice(0, pageSize.recent);
        }
        return { ...read, pages: paged(read.pages, session, listed) };
      },
    );
  }
}

// Forgets a session whose record is deleted: in the lists that were read,
// and what was read of it.
export function dropSession(queryClient: QueryClient, id: string) {
  queryClient.setQueriesData<InfiniteData<Page> | Session[]>(
    { queryKey: ["sessions"] },
    (read) => {
      if (!read) return read;
      const without = (sessions: Session[]) =>
        sessions.filter((session) => session.id !== id);
      if (Array.isArray(read)) return without(read);
      return {
        ...read,
        pages: read.pages.map((page) => ({
          ...page,
          sessions: without(page.sessions),
        })),
      };
    },
  );
  queryClient.removeQueries({ queryKey: ["session", id] });
  queryClient.removeQueries({ queryKey: ["turns", id] });
}

// Whether a comes before b in a list: the one that got a message later.
function before(a: Session, b: Session): boolean {
  return a.active_at === b.active_at ? a.id > b.id : a.active_at > b.active_at;
}

// The sessions with the session where it belongs, if it is listed, and
// else without it. A session that comes after all of a list with more to
// read is on a page that was not read.
function among(
  sessions: Session[],
  session: Session,
  listed: boolean,
  more: boolean,
): Session[] {
  const rest = sessions.filter((other) => other.id !== session.id);
  const at = rest.findIndex((other) => before(session, other));
  if (!listed || (at === -1 && more && rest.length > 0)) return rest;
  return rest.toSpliced(at === -1 ? rest.length : at, 0, session);
}

// The pages with the session where it belongs. Each page after the first
// keeps as many sessions as it had.
function paged(pages: Page[], session: Session, listed: boolean): Page[] {
  const more = pages.at(-1)?.more ?? false;
  const all = among(
    pages.flatMap((page) => page.sessions),
    session,
    listed,
    more,
  );
  let end = all.length;
  return pages
    .toReversed()
    .map((page, index) => {
      const size = index === pages.length - 1 ? end : page.sessions.length;
      const start = Math.max(end - size, 0);
      const sessions = all.slice(start, end);
      end = start;
      return { ...page, sessions };
    })
    .toReversed();
}
