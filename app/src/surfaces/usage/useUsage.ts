import { useQuery } from "@tanstack/react-query";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { useEffect, useState } from "react";
import type { SessionPeriod } from "../../client/api.ts";
import { useApi } from "../../shell/queries.ts";
import { useSettings } from "../../shell/settings.ts";
import { type Period, windowOf } from "./period.ts";

// The time now, by the minute.
export function useMinute(): Date {
  const [now, setNow] = useState(() => new Date());
  useEffect(() => {
    const update = () => setNow(new Date());
    const timer = setInterval(update, 60_000);
    window.addEventListener("focus", update);
    return () => {
      clearInterval(timer);
      window.removeEventListener("focus", update);
    };
  }, []);
  return now;
}

// The period that the overview, the agents and each of them show: the days
// that the address names, or the period until now that the device keeps.
export function usePeriod(): [Period, (period: Period) => void] {
  const [{ period }, change] = useSettings();
  const { from, to } = useSearch({ strict: false });
  const navigate = useNavigate();
  const choose = (chosen: Period) => {
    const named = typeof chosen === "string";
    if (named) change({ period: chosen });
    const days = named ? { from: undefined, to: undefined } : chosen;
    void navigate({
      to: ".",
      search: (kept) => ({ ...kept, ...days }),
      replace: true,
    });
  };
  return [from && to ? { from, to } : period, choose];
}

// What was asked of the agents of a space, or of one, in that period. It is
// not read for what is covered by another page.
export function useUsage(
  space: string,
  { agent, covered = false }: { agent?: string; covered?: boolean } = {},
) {
  const api = useApi();
  const now = useMinute();
  const [period] = usePeriod();
  const within = windowOf(period, now);
  const query = useQuery({
    queryKey: ["usage", space, agent, within],
    queryFn: async ({ signal }) => {
      const began = performance.now();
      const stats = await api.usage(space, within, agent, signal);
      return { ...stats, took: performance.now() - began };
    },
    enabled: !covered,
    staleTime: 60_000,
    // Adding up many requests is work for the server. What changed is read
    // again a few seconds later, but the longer it took, up to a minute, the
    // longer after the last time.
    refetchInterval: ({ state }) => {
      if (!state.isInvalidated) return false;
      const rest = Math.min(100 * (state.data?.took ?? 0), 60_000);
      return Math.max(state.dataUpdatedAt + rest - Date.now(), 3000);
    },
    // Another period takes the place of the one before once it is read, but
    // never that of other agents.
    placeholderData: (last, of) =>
      of?.queryKey[1] === space && of.queryKey[2] === agent ? last : undefined,
  });
  const stats = query.isError ? undefined : query.data;
  return {
    query,
    stats,
    within,
    now,
    byAgent: new Map(stats?.agents.map((row) => [row.agent_id, row.period])),
  };
}
export type UsageRead = ReturnType<typeof useUsage>;

// What the number of tokens is made of.
export function tokenDetails(period?: SessionPeriod) {
  if (!period) return undefined;
  const { usage, requests, reported_requests: told } = period;
  if (usage?.total_tokens === undefined)
    return requests ? "No token usage reported" : "No requests";
  const { total_tokens: all, cached_read_tokens: cached } = usage;
  const parts = [
    `${all.toLocaleString("en-US")} in all`,
    cached && `${cached.toLocaleString("en-US")} read from cache`,
    `reported for ${told} of ${requests} requests`,
  ];
  return parts.filter(Boolean).join(", ");
}
