import { queryOptions } from "@tanstack/react-query";
import type { Api, Versioned } from "../../client/api.ts";

// The model providers of a space.
export const providersQuery = (api: Api, space: string) =>
  queryOptions({
    queryKey: ["providers", space],
    queryFn: ({ signal }) => api.providers(space, signal),
  });

// The MCP servers of a space.
export const serversQuery = (api: Api, space: string) =>
  queryOptions({
    queryKey: ["mcp-servers", space],
    queryFn: ({ signal }) => api.mcpServers(space, signal),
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
// read again while the form is open, and is read anew for the next. Those
// who only read it see it as the list has it, which follows its changes.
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

// What those who only read something see of it: as the list has it, which
// follows its changes, or as it was read alone until the list has it. There
// is none once the list, read since, has it no longer.
export function latest<Kept extends { id: string }>(
  list: { data: Kept[]; dataUpdatedAt: number },
  one: { data: Versioned<Kept>; dataUpdatedAt: number },
): Kept | undefined {
  const listed = list.data.find(({ id }) => id === one.data.value.id);
  if (listed) return listed;
  return list.dataUpdatedAt > one.dataUpdatedAt ? undefined : one.data.value;
}
