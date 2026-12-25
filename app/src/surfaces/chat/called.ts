import {
  type InfiniteData,
  infiniteQueryOptions,
  type QueryClient,
  queryOptions,
  useInfiniteQuery,
  type UseInfiniteQueryResult,
  useQuery,
} from "@tanstack/react-query";
import { useEffect, useMemo } from "react";
import {
  type Agent,
  type Api,
  type Call,
  pageSize,
  type Session,
  type Turn,
  type Work,
} from "../../client/api.ts";
import { useApi } from "../../shell/queries.ts";
import { agentQuery, agentsQuery } from "../agents/queries.ts";
import { stateOf } from "../overview/counts.ts";
import { endedQuery, once, useBackground } from "./background.ts";
import { sessionQuery } from "./queries.ts";

// What the agent of a session asked of others, newest first.
export const callsQuery = (api: Api, session: string) =>
  infiniteQueryOptions({
    queryKey: ["calls", session],
    queryFn: ({ pageParam, signal }) => api.calls(session, pageParam, signal),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (page) =>
      page.length === pageSize.calls ? page.at(-1)!.turn.id : undefined,
  });

// Reads again the calls that the changed sessions tell of: those that they
// made, and those that they were called in.
export function refreshCalls(
  client: QueryClient,
  changes: ReadonlyMap<string, Session>,
) {
  const called = [...changes.values()].some(
    ({ last_turn: turn }) => turn?.parent_turn,
  );
  void client.invalidateQueries({
    queryKey: ["calls"],
    predicate: ({ queryKey, state }) =>
      called ||
      changes.has(queryKey[1] as string) ||
      !!(state.data as InfiniteData<Call[]> | undefined)?.pages.some((page) =>
        page.some(({ session }) => changes.has(session.id)),
      ),
  });
}

// The agents that the turns of a session gave work to, by the turn, in the
// order in which they began: the subagents of its harness, and the agents
// that it called over A2A, each with its last call in a session.
interface CalledAgents {
  subagents: ReadonlyMap<string, readonly Work[]>;
  calls: ReadonlyMap<string, readonly Call[]>;
}

export function useCalled(
  space: string,
  session: string,
  turns: readonly Turn[],
): CalledAgents {
  const api = useApi();
  const agents = useQuery(agentsQuery(api, space)).data;
  // What the turns that show called, and what of it has ended, is after the
  // first of them began.
  const from = turns[0]?.created_at;
  const { work } = useBackground(session);
  const ended = useInfiniteQuery(endedQuery(api, session));
  useReading(ended, from, ended.data?.pages.at(-1)?.work.at(-1)?.ended_at);
  const made = useInfiniteQuery({
    ...callsQuery(api, session),
    // The space tells of the changes in its own sessions only.
    refetchInterval: ({ state }) =>
      agents &&
      state.data?.pages.some((page) =>
        page.some(
          (call) =>
            !call.turn.ended_at &&
            !agents.some(({ id }) => id === call.session.agent_id),
        ),
      )
        ? 5000
        : false,
  });
  useReading(made, from, made.data?.pages.at(-1)?.at(-1)?.turn.created_at);
  const subagents = useMemo(() => {
    const all = once([
      ...work,
      ...(ended.data?.pages.flatMap((page) => page.work) ?? []),
    ]).filter((one) => one.kind === "subagent" && one.turn_id);
    const of = new Map<string, Work[]>();
    for (const one of all.sort((a, b) => (a.id < b.id ? -1 : 1))) {
      of.set(one.turn_id!, [...(of.get(one.turn_id!) ?? []), one]);
    }
    return of;
  }, [work, ended.data]);
  const calls = useMemo(() => {
    const of = new Map<string, Map<string, Call>>();
    for (const call of made.data?.pages.flat().toReversed() ?? []) {
      const by = call.turn.parent_turn!;
      if (!of.has(by)) of.set(by, new Map());
      of.get(by)!.set(call.session.id, call);
    }
    return new Map([...of].map(([turn, last]) => [turn, [...last.values()]]));
  }, [made.data]);
  return { subagents, calls };
}

// Reads the pages of a list, newest first, until one ends before the time.
function useReading(
  {
    hasNextPage,
    isFetching,
    isError,
    fetchNextPage,
  }: Pick<
    UseInfiniteQueryResult,
    "hasNextPage" | "isFetching" | "isError" | "fetchNextPage"
  >,
  from: string | undefined,
  last: string | undefined,
) {
  const more =
    hasNextPage && !isFetching && !isError && !!from && !!last && last > from;
  useEffect(() => {
    if (more) void fetchNextPage();
  }, [more, fetchNextPage]);
}

// The words of the message that began a turn, which stay.
export const askedQuery = (api: Api, session: string, turn: string) =>
  queryOptions({
    queryKey: ["asked", session, turn],
    queryFn: async ({ signal }) =>
      (await api.turn(session, turn, signal))?.message.parts
        .flatMap((part) => part.text ?? [])
        .join(" ")
        .trim() ?? "",
    staleTime: Infinity,
  });

// How a call is. What else goes on in its session counts if it waits for
// an answer or still works, but not the turns that others began there.
export const stateOfCall = ({ turn, session }: Call, acts: boolean) =>
  stateOf(
    {
      ...session,
      ended_at: undefined,
      last_turn: turn,
      waiting_turn_id:
        session.waiting_turn_id === turn.id ? turn.id : undefined,
    },
    acts,
  );

// A session whose agent called over A2A, and that agent.
export interface Calling {
  session: Session;
  agent: Agent;
}

// None if no agent called, or while the person cannot read its session.
export function useCaller(parent: string | undefined): Calling | undefined {
  const api = useApi();
  const session = useQuery({
    ...sessionQuery(api, parent ?? ""),
    enabled: !!parent,
  }).data;
  const agent = useQuery({
    ...agentQuery(api, session?.agent_id ?? ""),
    enabled: !!session,
  }).data?.value;
  return parent && session && agent ? { session, agent } : undefined;
}
