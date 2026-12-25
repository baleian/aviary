import {
  type InfiniteData,
  infiniteQueryOptions,
  type Query,
  type QueryClient,
  queryOptions,
  useQuery,
} from "@tanstack/react-query";
import {
  type Api,
  type Me,
  type Turn,
  type ItemPage,
  pageSize,
  type Session,
  type SessionFilters,
  waitingTurn,
  waits,
} from "../../client/api.ts";
import { owns } from "../../shell/roles.ts";
import { keepFollowUps } from "./background.ts";

// A page of a list of sessions, and whether the list has more after it.
interface Page {
  sessions: Session[];
  more: boolean;
}

// Which sessions a list has: those that have not ended, those that have,
// or both.
export type Which = "open" | "ended" | "both";

// The sessions of a space, a page at a time: with agents, the sessions of
// those agents alone. A list has the sessions that have not ended unless
// which says otherwise.
export const sessionsQuery = (
  api: Api,
  space: string,
  mine: boolean,
  agents: readonly string[] = [],
  which: Which = "open",
  filters: SessionFilters = {},
) => {
  const q = filters.q?.trim();
  const filter: SessionFilters = {
    ...(q && { q }),
    ...(filters.status?.length && {
      status: [...new Set(filters.status)].sort(),
    }),
    ...(filters.needsResponse && { needsResponse: true }),
    ...(filters.order && { order: filters.order }),
  };
  // Apart from the filters: a session tells this itself, so the events of the
  // space keep the list.
  const { called } = filters;
  return infiniteQueryOptions({
    // The agents of a list are in the order of their IDs, in whatever
    // order they were chosen.
    queryKey: [
      "sessions",
      {
        space,
        mine,
        which,
        ...(called !== undefined && { called }),
        ...(agents.length > 0 && { agents: agents.toSorted() }),
        ...(Object.keys(filter).length > 0 && { filter }),
      },
    ] as const,
    queryFn: async ({ pageParam, signal }): Promise<Page> => {
      const sessions = await api.sessions(
        space,
        {
          ...filter,
          called,
          before: pageParam,
          mine,
          agents,
          ...(which !== "both" && { ended: which === "ended" }),
        },
        signal,
      );
      return { sessions, more: sessions.length === pageSize.sessions };
    },
    // A search may produce many short-lived keys as the person types.
    ...(q && { gcTime: 30000 }),
    initialPageParam: undefined as Session | undefined,
    getNextPageParam: (page, pages) =>
      page.more ? pages.flatMap((other) => other.sessions).at(-1) : undefined,
  });
};

// How many open sessions of a scope are in each state.
export const countsQuery = (
  api: Api,
  space: string,
  mine: boolean,
  agents: readonly string[] = [],
) =>
  queryOptions({
    queryKey: ["response-count", space, mine, agents.toSorted()],
    queryFn: ({ signal }) => api.sessionCounts(space, mine, agents, signal),
    retry: false,
  });

// A short last page already gives the exact count. Only ask for a total
// when a full page may hide more. An unavailable or inconsistent count
// leaves the action usable without suggesting how many requests remain.
export function useResponseCount(
  api: Api,
  space: string,
  mine: boolean,
  agents: readonly string[],
  loaded: number,
  more: boolean,
) {
  const stats = useQuery({
    ...countsQuery(api, space, mine, agents),
    enabled: more,
  });
  const count = stats.isError ? undefined : stats.data?.needs_response;
  return more && count !== undefined && count >= loaded ? count : undefined;
}

// A session can move while the next page is in flight. Keep its newest entry.
export function listedSessions(
  data: InfiniteData<Page> | undefined,
): Session[] {
  const seen = new Set<string>();
  return (
    data?.pages
      .flatMap((page) => page.sessions)
      .filter(({ id }) => {
        if (seen.has(id)) return false;
        seen.add(id);
        return true;
      }) ?? []
  );
}

// Item pages are a transport detail. Keep one revision, including the
// first page's absolute item positions, while reading the rest of a turn.
export async function remainingItems(
  api: Api,
  session: string,
  turn: Turn,
  signal: AbortSignal,
): Promise<ItemPage> {
  const items = [...(turn.items ?? [])];
  const sources = [...(turn.sources ?? [])];
  const excerpts = (turn.excerpts ?? []).filter(
    (ref) => ref.item <= items.length,
  );
  const requests = new Map(turn.surface_requests?.map((q) => [q.request, q]));
  let next = turn.next_item;
  while (next !== undefined) {
    const page = await api.items(session, turn, next, signal);
    items.push(...(page.items ?? []));
    sources.push(...(page.sources ?? []));
    excerpts.push(...(page.excerpts ?? []));
    for (const q of page.surface_requests ?? []) requests.set(q.request, q);
    next = page.next_item;
  }
  return {
    items,
    sources,
    excerpts,
    surface_requests: [...requests.values()],
    next_item: undefined,
  };
}

async function whole(
  api: Api,
  session: string,
  turn: Turn,
  signal: AbortSignal,
): Promise<Turn> {
  return turn.next_item
    ? { ...turn, ...(await remainingItems(api, session, turn, signal)) }
    : turn;
}

// The turn that waits for the person. A queue of newer messages can put it
// outside the first page.
export const requestQuery = (api: Api, session: Session) => {
  const id = waitingTurn(session);
  return queryOptions({
    queryKey: ["waiting", session.id, id],
    queryFn: async ({ signal }) => {
      const turn = id ? await api.turn(session.id, id, signal) : null;
      return turn?.waiting ? whole(api, session.id, turn, signal) : null;
    },
    enabled: !!id,
  });
};

// A turn that is far before those that were read, with what followed it.
export const farTurnQuery = (api: Api, session: string, id?: string) =>
  queryOptions({
    queryKey: ["far-turn", session, id],
    queryFn: async ({ client, signal }) => {
      const read = await api.turn(session, id!, signal);
      const [turn] = keepFollowUps(client, session, read ? [read] : []);
      return turn ? whole(api, session, turn, signal) : null;
    },
    enabled: !!id,
  });

// The few sessions of an agent that got a message last, of those that
// have not ended and no agent opened.
export const recentQuery = (api: Api, agent: string, mine: boolean) =>
  queryOptions({
    queryKey: ["sessions", { agent, mine, which: "open", called: false }],
    queryFn: ({ signal }) => api.recent(agent, mine, signal),
  });

export const sessionQuery = (api: Api, id: string) =>
  queryOptions({
    queryKey: ["session", id],
    queryFn: ({ signal }) => api.session(id, signal),
  });

// Sessions of the space, each as sessionQuery has it. Those that are read at
// the same moment share a request. One that its answer lacks is read alone,
// which tells whether it is gone.
export const sessionQueries = (
  api: Api,
  space: string,
  ids: readonly string[],
) => {
  const wanted: string[] = [];
  let answer: Promise<Session[]>;
  return ids.map((id) =>
    queryOptions({
      ...sessionQuery(api, id),
      queryFn: async ({ signal }) => {
        if (wanted.push(id) === 1)
          answer = Promise.resolve()
            .then(() =>
              api.sessionsNamed(space, wanted.splice(0).slice(0, 100)),
            )
            .catch(() => []);
        const read = (await answer).find((session) => session.id === id);
        return read ?? api.session(id, signal);
      },
    }),
  );
};

// The turns of a session, a page at a time, newest first.
export const turnsQuery = (api: Api, session: string) =>
  infiniteQueryOptions({
    queryKey: ["turns", session],
    queryFn: async ({ client, pageParam, signal }) =>
      keepFollowUps(
        client,
        session,
        await api.turns(session, pageParam, signal),
      ),
    initialPageParam: undefined as number | undefined,
    getNextPageParam: (page) => {
      const oldest = page.at(-1)?.seq;
      return oldest && oldest > 1 ? oldest : undefined;
    },
  });

// Changes what was read as the server tells. A read that is on its way may
// bring what there was before, which is then changed the same.
function change<T>(
  queryClient: QueryClient,
  { queryKey, promise }: Query,
  to: (read: T | undefined) => T | undefined,
) {
  const write = () => void queryClient.setQueryData<T>(queryKey, to);
  write();
  void promise?.then(write, () => {});
}

// Keeps a session of the space as the server tells that it is now: in
// what was read of it, and in the lists that were read, where it belongs
// in each.
export function keepSession(
  queryClient: QueryClient,
  space: string,
  me: Me,
  session: Session,
) {
  const cache = queryClient.getQueryCache();
  const read = cache.find({ queryKey: ["session", session.id] });
  if (read) change(queryClient, read, () => session);
  const own = owns(me, session);
  for (const query of cache.findAll({ queryKey: ["sessions"] })) {
    const of = query.queryKey[1] as {
      space?: string;
      agent?: string;
      agents?: string[];
      mine: boolean;
      which: Which;
      called?: boolean;
      filter?: SessionFilters;
    };
    // Only the server knows which sessions match a search or may be
    // answered. The space stream refreshes these lists together. One that
    // has ended is in none of those that are open.
    if (of.filter && !(session.ended_at && of.which === "open")) continue;
    if (of.space !== undefined && of.space !== space) continue;
    const listed =
      (of.agent === undefined || of.agent === session.agent_id) &&
      (of.agents === undefined || of.agents.includes(session.agent_id)) &&
      (!of.mine || own) &&
      (of.called === undefined || of.called === !!session.parent_session) &&
      (of.which === "both" ||
        (of.which === "ended") === (session.ended_at !== undefined));
    change<InfiniteData<Page> | Session[]>(queryClient, query, (read) => {
      if (!read) return read;
      if (Array.isArray(read)) {
        return among(read, session, listed, false).slice(0, pageSize.recent);
      }
      return { ...read, pages: paged(read.pages, session, listed) };
    });
  }
}

// Refresh filtered lists after a burst of events. Requests are rare. A
// change to an unrelated session should not repeatedly fetch the inbox.
export function refreshFilters(
  client: QueryClient,
  space: string,
  changes: ReadonlyMap<string, Session>,
) {
  const waiting = [...changes.values()].some(waits);
  void client.invalidateQueries({
    queryKey: ["sessions", { space }],
    predicate: (query) => {
      const { filter } = query.queryKey[1] as { filter?: SessionFilters };
      if (!filter) return false;
      if (
        !filter.needsResponse ||
        waiting ||
        query.state.fetchStatus === "fetching"
      )
        return true;
      const data = query.state.data as InfiniteData<Page> | undefined;
      return (
        !data ||
        data.pages.some((page) =>
          page.sessions.some(({ id }) => changes.has(id)),
        )
      );
    },
  });
  // A single turn can ask more than once, including on another surface.
  if (waiting)
    void client.invalidateQueries({
      queryKey: ["waiting"],
      predicate: ({ queryKey }) => changes.has(queryKey[1] as string),
    });
}

// Forgets a session whose record is deleted: in the lists that were read,
// and what was read of it.
export function dropSession(queryClient: QueryClient, id: string) {
  const without = (sessions: Session[]) =>
    sessions.filter((session) => session.id !== id);
  for (const query of queryClient
    .getQueryCache()
    .findAll({ queryKey: ["sessions"] })) {
    change<InfiniteData<Page> | Session[]>(queryClient, query, (read) => {
      if (!read) return read;
      if (Array.isArray(read)) return without(read);
      return {
        ...read,
        pages: read.pages.map((page) => ({
          ...page,
          sessions: without(page.sessions),
        })),
      };
    });
  }
  for (const read of [
    "session",
    "turns",
    "far-turn",
    "sought-turn",
    "waiting",
    "background",
    "ended-work",
    "output",
    "work-events",
  ]) {
    queryClient.removeQueries({ queryKey: [read, id] });
  }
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
