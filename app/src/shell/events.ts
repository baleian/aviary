import { useQueryClient } from "@tanstack/react-query";
import { useEffect } from "react";
import type { Session } from "../client/api.ts";
import { follow } from "../client/events.ts";
import { refreshCalls } from "../surfaces/chat/called.ts";
import {
  dropSession,
  keepSession,
  refreshFilters,
} from "../surfaces/chat/queries.ts";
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
        // Usage only learns that it is out of date: see useUsage.
        const refetchType = queryKey[0] === "usage" ? "none" : "active";
        void queryClient.invalidateQueries({ queryKey, refetchType });
      }
    };
    // What a change or the deletion of each kind leaves out of date: the
    // providers' and the servers' values may name other keys of the secret
    // store, and the agents name the servers that they use.
    const changed: Record<string, string[][]> = {
      space: [["spaces"], ["me"]],
      agent: [
        ["agents", space],
        ["counts", space],
        ["usage", space],
        ["recent-sessions", space],
        ["response-count", space],
      ],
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
    // Session events carry no per-agent totals. Coalesce bursts of
    // events before refreshing counts for the directory and overview.
    let totals: ReturnType<typeof setTimeout> | undefined;
    const refreshTotals = () => {
      if (totals !== undefined) return;
      totals = setTimeout(() => {
        totals = undefined;
        read(
          ["agents", space],
          ["counts", space],
          ["usage", space],
          ["recent-sessions", space],
        );
      }, 3000);
    };
    const changes = new Map<string, Session>();
    let filters: ReturnType<typeof setTimeout> | undefined;
    const changedSession = (session: Session) => {
      changes.set(session.id, session);
      if (filters !== undefined) return;
      filters = setTimeout(() => {
        filters = undefined;
        refreshFilters(queryClient, space, changes);
        refreshCalls(queryClient, changes);
        read(["response-count", space]);
        changes.clear();
      }, 250);
    };
    const aborter = new AbortController();
    void follow((signal) => api.spaceEvents(space, signal), {
      // A stream tells only what changes after it opens: what was read
      // before is read again.
      opened: () => {
        read(
          ["sessions"],
          ["session"],
          ["waiting"],
          ["calls"],
          ["counts", space],
          ["usage", space],
          ["recent-sessions", space],
          ["agents", space],
          ["response-count", space],
        );
        read(["providers", space], ["mcp-servers", space]);
      },
      told: (event) => {
        if (event.type === "session") {
          keepSession(queryClient, space, me, event.session);
          changedSession(event.session);
          refreshTotals();
        } else if (event.type === "deleted" && event.kind === "session") {
          dropSession(queryClient, event.id);
          refreshTotals();
        } else if (event.type === "deleted" && event.kind === "agent") {
          // The agent's sessions ended with it.
          read(
            ["agents", space],
            ["sessions"],
            ["session"],
            ["counts", space],
            ["usage", space],
            ["recent-sessions", space],
            ["response-count", space],
          );
        } else {
          const kind = event.type === "deleted" ? event.kind : event.type;
          read(...(changed[kind] ?? []));
          if (kind === "agent")
            void queryClient.invalidateQueries({
              queryKey: ["sessions", { space, filter: {} }],
            });
        }
      },
      signal: aborter.signal,
    });
    return () => {
      clearTimeout(totals);
      clearTimeout(filters);
      aborter.abort();
    };
  }, [api, queryClient, me, space]);
}
