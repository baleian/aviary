import { useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import type { SessionCounts, SessionPeriod } from "../../client/api.ts";
import { useApi } from "../../shell/queries.ts";
import { useSettings, type Settings } from "../../shell/settings.ts";
import { dayAndTime } from "../../ui/when.ts";

export const periods = [
  { value: "today", name: "Today" },
  { value: "week", name: "7 days" },
  { value: "month", name: "30 days" },
] as const;

// Calendar days including today, beginning at local midnight even across DST.
export function periodStart(period: Settings["workload"], now: Date) {
  const days = { today: 1, week: 7, month: 30 }[period];
  return new Date(
    now.getFullYear(),
    now.getMonth(),
    now.getDate() - days + 1,
  ).toISOString();
}

// The overview, directory and open agent share one space-wide snapshot.
export function useWorkload(space: string) {
  const api = useApi();
  const [{ workload }, change] = useSettings();
  const [now, setNow] = useState(() => new Date());
  useEffect(() => {
    const update = () => setNow(new Date());
    const timer = setInterval(update, 60000);
    window.addEventListener("focus", update);
    return () => {
      clearInterval(timer);
      window.removeEventListener("focus", update);
    };
  }, []);
  const since = periodStart(workload, now);
  const query = useQuery({
    queryKey: ["workload", space, since],
    queryFn: ({ signal }) => api.sessionStats(space, since, signal),
    staleTime: 15000,
  });
  const stats = query.isError ? undefined : query.data;
  const byAgent = new Map(stats?.agents.map((row) => [row.agent_id, row]));
  return {
    stats,
    byAgent,
    query,
    now,
    period: workload,
    setPeriod: (workload: Settings["workload"]) => change({ workload }),
    interval:
      stats &&
      `${dayAndTime(stats.since, now)} – ${dayAndTime(stats.until, now)}`,
  };
}

export function tokenDetails(period: SessionPeriod | undefined) {
  if (!period) return undefined;
  const tokens = period.usage?.total_tokens;
  if (tokens === undefined)
    return period.requests ? "No token usage reported" : "No requests";
  const { input_tokens: input, output_tokens: output } = period.usage!;
  const parts = [
    input !== undefined && `${input.toLocaleString("en-US")} in`,
    output !== undefined && `${output.toLocaleString("en-US")} out`,
  ].filter(Boolean);
  return `${parts.join(", ") || `${tokens.toLocaleString("en-US")} tokens`}, reported for ${period.reported_requests} of ${period.requests} requests`;
}

export type Workload = ReturnType<typeof useWorkload>;

export function sortValue(
  stats: SessionCounts | undefined,
  order: "requests" | "failed" | "tokens" | "recent",
) {
  if (!stats) return -1;
  switch (order) {
    case "requests":
      return stats.period.requests;
    case "failed":
      return stats.period.failed_requests;
    case "tokens":
      return stats.period.usage?.total_tokens ?? -1;
    case "recent":
      return stats.last_active_at ? Date.parse(stats.last_active_at) : -1;
  }
}
