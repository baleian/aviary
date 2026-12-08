import { queryOptions } from "@tanstack/react-query";
import type { Api } from "../../client/api.ts";

export const agentsQuery = (api: Api, space: string) =>
  queryOptions({
    queryKey: ["agents", space],
    queryFn: ({ signal }) => api.agents(space, signal),
  });
