import { queryOptions } from "@tanstack/react-query";
import type { Api } from "../../client/api.ts";

export const agentsQuery = (api: Api, space: string) =>
  queryOptions({
    queryKey: ["agents", space],
    queryFn: ({ signal }) => api.agents(space, signal),
  });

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
