import {
  useInfiniteQuery,
  useQuery,
  useQueryClient,
  useSuspenseQuery,
} from "@tanstack/react-query";
import { useParams } from "@tanstack/react-router";
import {
  Activity as Pulse,
  CircleAlert,
  MessagesSquare,
  Inbox,
  RefreshCw,
  type LucideIcon,
} from "lucide-react";
import { useRef } from "react";
import type { Session } from "../../client/api.ts";
import { Heading } from "../../shell/Heading.tsx";
import { useApi, useMe } from "../../shell/queries.ts";
import { actsIn } from "../../shell/roles.ts";
import { Icon } from "../../ui/Icon.tsx";
import { Button } from "../../ui/Button.tsx";
import { when } from "../../ui/when.ts";
import { useWorkload } from "../agents/workload.ts";
import { agentsQuery } from "../agents/queries.ts";
import { listedSessions, sessionsQuery } from "../chat/queries.ts";
import { Activity } from "./Activity.tsx";
import { AgentTicks } from "./AgentTicks.tsx";
import { counted } from "./counts.ts";
import { Needing } from "./Needing.tsx";
import styles from "./Overview.module.css";

export function Overview() {
  const { space } = useParams({ from: "/window/s/$space/overview" });
  const api = useApi();
  const me = useMe();
  const agents = useSuspenseQuery(agentsQuery(api, space));
  const client = useQueryClient();
  const workload = useWorkload(space);
  const recent = useQuery({
    queryKey: ["recent-sessions", space],
    queryFn: ({ signal }) => api.recentSessions(space, signal),
    staleTime: 15000,
  });
  const total = workload.stats?.total;
  const requests = useInfiniteQuery(
    sessionsQuery(api, space, false, [], "open", { needsResponse: true }),
  );
  const needing = listedSessions(requests.data);
  // A complete inbox reflects answers immediately, before stats refresh.
  const pending =
    requests.data && !requests.isError && !requests.hasNextPage
      ? needing.length
      : total && total.needs_response >= needing.length
        ? total.needs_response
        : undefined;
  const attention = useRef<HTMLDivElement>(null);
  const acts = (session: Session) => actsIn(me, session);
  const rows = counted(
    agents.data,
    workload.byAgent,
    recent.isError ? [] : (recent.data ?? []),
  );
  const names = new Map(agents.data.map((agent) => [agent.id, agent.name]));
  const refresh = () => {
    void agents.refetch();
    void workload.query.refetch();
    void recent.refetch();
    void client.invalidateQueries({ queryKey: ["sessions", { space }] });
  };
  const others = total && total.waiting - total.needs_response;
  const unavailable = [
    agents.isError && "agent list",
    workload.query.isError && "workload statistics",
    recent.isError && "recent sessions",
    requests.isError && "pending requests",
  ].filter(Boolean);
  return (
    <section className={styles.overview} aria-label="Overview">
      <div className={styles.content}>
        <Heading
          title="Overview"
          subtitle={
            <>
              Live session status in <strong>{space}</strong>
              {workload.stats && (
                <> · Updated {when(workload.stats.observed_at, workload.now)}</>
              )}
            </>
          }
          tools={
            <Button
              disabled={
                recent.isFetching ||
                workload.query.isFetching ||
                agents.isFetching ||
                requests.isFetching
              }
              onClick={refresh}
            >
              <Icon glyph={RefreshCw} size={14} />
              Refresh
            </Button>
          }
        />
        {unavailable.length > 0 && (
          <p role="alert" className={styles.error}>
            Could not load {unavailable.join(", ")}. Refresh to try again.
          </p>
        )}
        <div className={styles.stats}>
          <Stat
            name="Open sessions"
            count={total?.open}
            glyph={MessagesSquare}
            tone="open"
            note={total ? `${total.idle} idle` : ""}
          />
          <Stat
            name="Running"
            count={total?.running}
            glyph={Pulse}
            tone="running"
            note={total ? `${total.queued} queued` : ""}
          />
          <Stat
            name="Awaiting you"
            count={pending}
            glyph={Inbox}
            tone="needs"
            note={others ? `${others} waiting on others` : "Pending replies"}
            review={
              needing.length
                ? () => {
                    attention.current?.scrollIntoView({ block: "start" });
                    attention.current?.focus({ preventScroll: true });
                  }
                : undefined
            }
          />
          <Stat
            name="Failed"
            count={total?.failed}
            glyph={CircleAlert}
            tone="failed"
            note="Latest turn failed"
          />
        </div>
        <AgentTicks rows={rows} workload={workload} />
        <div className={styles.beside}>
          {needing.length > 0 && (
            <div tabIndex={-1} ref={attention}>
              <Needing
                key={space}
                space={space}
                sessions={needing}
                names={names}
                count={pending}
                more={
                  requests.hasNextPage && pending !== needing.length
                    ? () => requests.fetchNextPage()
                    : undefined
                }
                fetching={requests.isFetching}
              />
            </div>
          )}
          <Activity key={space} space={space} acts={acts} names={names} />
        </div>
      </div>
    </section>
  );
}

function Stat({
  name,
  count,
  glyph,
  tone,
  note,
  review,
}: {
  name: string;
  count?: number;
  glyph: LucideIcon;
  tone: string;
  note: string;
  review?: () => void;
}) {
  return (
    <div className={styles.stat} data-tone={tone}>
      <span>
        <Icon glyph={glyph} size={18} />
      </span>
      <strong>{count ?? "—"}</strong>
      <span>{name}</span>
      <small>{count === undefined ? "" : note}</small>
      {review && (
        <button
          type="button"
          onClick={review}
          aria-label="Review pending requests"
        >
          Review
        </button>
      )}
    </div>
  );
}
