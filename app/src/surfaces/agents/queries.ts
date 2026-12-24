import { queryOptions } from "@tanstack/react-query";
import type { Api, SessionCounts, SessionStats } from "../../client/api.ts";

export const agentsQuery = (api: Api, space: string) =>
  queryOptions({
    queryKey: ["agents", space],
    queryFn: ({ signal }) => api.agents(space, signal),
  });

// How the sessions of the space and of each of its agents are now.
export const countsQuery = (api: Api, space: string) =>
  queryOptions({
    queryKey: ["counts", space],
    queryFn: ({ signal }) => api.sessionStats(space, signal),
    staleTime: 15_000,
  });

// Those counts by agent. What could not be read is not told as it was.
export const byAgent = (counts: {
  data?: SessionStats;
  isError: boolean;
}): ReadonlyMap<string, SessionCounts> =>
  new Map(
    counts.isError ? [] : counts.data?.agents.map((row) => [row.agent_id, row]),
  );

// An agent as it is when it is opened, with what its sessions used and its
// version. It is read anew each time it opens.
export const agentQuery = (api: Api, id: string) =>
  queryOptions({
    queryKey: ["agent", id],
    queryFn: ({ signal }) => api.agent(id, signal),
    staleTime: Infinity,
    gcTime: 0,
  });

// The harnesses that the installation's agents can use.
export const harnessesQuery = (api: Api) =>
  queryOptions({
    queryKey: ["harnesses"],
    queryFn: ({ signal }) => api.harnesses(signal),
    staleTime: Infinity,
  });
