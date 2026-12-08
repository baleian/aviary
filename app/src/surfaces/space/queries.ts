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

// A provider as it is when a form of it opens, with its version. It is not
// read again while the form is open, and is read anew for the next.
export const providerQuery = (api: Api, id: string) =>
  queryOptions({
    queryKey: ["provider", id],
    queryFn: ({ signal }) => api.provider(id, signal),
    staleTime: Infinity,
    gcTime: 0,
  });

// An MCP server as it is when a form of it opens, likewise.
export const serverQuery = (api: Api, id: string) =>
  queryOptions({
    queryKey: ["mcp-server", id],
    queryFn: ({ signal }) => api.mcpServer(id, signal),
    staleTime: Infinity,
    gcTime: 0,
  });
