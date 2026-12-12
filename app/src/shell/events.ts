import { useQueryClient } from "@tanstack/react-query";
import { useEffect } from "react";
import { follow } from "../client/events.ts";
import { useApi, useSpace } from "./queries.ts";

// Keeps what the window has read of the open space as it changes there,
// by any client: the server tells the changes for as long as the space is
// open.
export function useSpaceEvents() {
  const api = useApi();
  const queryClient = useQueryClient();
  const space = useSpace()?.name;
  useEffect(() => {
    if (!space) return;
    const read = (...queryKeys: string[][]) => {
      for (const queryKey of queryKeys) {
        void queryClient.invalidateQueries({ queryKey });
      }
    };
    // What a change of each kind leaves out of date: the providers' and
    // the servers' values may name other keys of the secret store, and
    // the agents name the servers that they use.
    const changed: Record<string, string[][]> = {
      space: [["spaces"], ["me"]],
      agent: [["agents", space]],
      provider: [
        ["providers", space],
        ["store-check", space],
      ],
      mcp_server: [
        ["mcp-servers", space],
        ["agents", space],
        ["store-check", space],
      ],
    };
    const aborter = new AbortController();
    void follow((signal) => api.spaceEvents(space, signal), {
      // A stream tells only what changes after it opens: what was read
      // before is read again.
      opened: () =>
        read(["agents", space], ["providers", space], ["mcp-servers", space]),
      told: (event) =>
        read(
          ...(changed[event.type === "deleted" ? event.kind : event.type] ??
            []),
        ),
      signal: aborter.signal,
    });
    return () => aborter.abort();
  }, [api, queryClient, space]);
}
