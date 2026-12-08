import { infiniteQueryOptions, queryOptions } from "@tanstack/react-query";
import { type Api, pageSize, type Session } from "../../client/api.ts";

// The sessions of a space, a page at a time, those that got a message last
// first.
export const sessionsQuery = (api: Api, space: string, mine: boolean) =>
  infiniteQueryOptions({
    queryKey: ["sessions", space, { mine }],
    queryFn: ({ pageParam, signal }) =>
      api.sessions(space, { before: pageParam, mine }, signal),
    initialPageParam: undefined as Session | undefined,
    getNextPageParam: (page) =>
      page.length < pageSize.sessions ? undefined : page.at(-1),
  });

// The few sessions of an agent that got a message last.
export const recentQuery = (api: Api, agent: string, mine: boolean) =>
  queryOptions({
    queryKey: ["sessions", "of", agent, { mine }],
    queryFn: ({ signal }) => api.recent(agent, mine, signal),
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
