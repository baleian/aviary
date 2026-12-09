import { useQueryClient } from "@tanstack/react-query";
import { useEffect } from "react";
import { follow } from "../client/events.ts";
import { dropSession, keepSession } from "../surfaces/chat/queries.ts";
import { useApi, useMe, useSpace } from "./queries.ts";

// Keeps what the window has read of the open space as it changes there,
// by any client: the server tells the changes for as long as the space is
// open.
export function useSpaceEvents() {
  const api = useApi();
  const queryClient = useQueryClient();
  const me = useMe();
  const space = useSpace()?.name;
  useEffect(() => {
    if (!space) return;
    const read = (...queryKeys: string[][]) => {
      for (const queryKey of queryKeys) {
        void queryClient.invalidateQueries({ queryKey });
      }
    };
    const aborter = new AbortController();
    void follow((signal) => api.spaceEvents(space, signal), {
      // A stream tells only what changes after it opens: what was read
      // before is read again.
      opened: () => {
        read(["sessions"], ["session"], ["agents", space]);
        read(["providers", space], ["mcp-servers", space]);
      },
      told: (event) => {
        if (event.type === "session") {
          keepSession(queryClient, space, me, event.session);
        } else if (event.type === "agent") read(["agents", space]);
        else if (event.type === "provider") {
          // Its values may name other keys of the secret store.
          read(["providers", space], ["store-check", space]);
        } else if (event.type === "mcp_server") {
          // The agents name the servers that they use.
          read(["mcp-servers", space], ["agents", space]);
          read(["store-check", space]);
        } else if (event.type === "space") read(["spaces"], ["me"]);
        else if (event.type === "deleted" && event.kind === "agent") {
          // The agent's sessions ended with it.
          read(["agents", space], ["sessions"], ["session"]);
        } else if (event.type === "deleted" && event.kind === "provider") {
          read(["providers", space], ["store-check", space]);
        } else if (event.type === "deleted" && event.kind === "mcp_server") {
          read(["mcp-servers", space], ["agents", space]);
          read(["store-check", space]);
        } else if (event.type === "deleted" && event.kind === "space") {
          read(["spaces"], ["me"]);
        } else if (event.type === "deleted" && event.kind === "session") {
          dropSession(queryClient, event.id);
        }
      },
      signal: aborter.signal,
    });
    return () => aborter.abort();
  }, [api, queryClient, me, space]);
}
