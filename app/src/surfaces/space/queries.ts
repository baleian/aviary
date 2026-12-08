import { queryOptions } from "@tanstack/react-query";
import type { Api } from "../../client/api.ts";

// The model providers of a space, which its editors read.
export const providersQuery = (api: Api, space: string) =>
  queryOptions({
    queryKey: ["providers", space],
    queryFn: ({ signal }) => api.providers(space, signal),
  });

// What a check of the space's secret store finds, which its editors ask
// for. It is asked again whenever the page that shows it opens.
export const storeCheckQuery = (api: Api, space: string) =>
  queryOptions({
    queryKey: ["store-check", space],
    queryFn: ({ signal }) => api.checkStore(space, signal),
    gcTime: 0,
  });
