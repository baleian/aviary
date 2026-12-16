import { useInfiniteQuery, useSuspenseQuery } from "@tanstack/react-query";
import { useParams } from "@tanstack/react-router";
import {
  Activity as Pulse,
  CircleAlert,
  MessagesSquare,
  Inbox,
  RefreshCw,
  type LucideIcon,
} from "lucide-react";
import { useEffect, useState, useRef } from "react";
import type { Session } from "../../client/api.ts";
import { Heading } from "../../shell/Heading.tsx";
import { useApi, useMe } from "../../shell/queries.ts";
import { actsIn } from "../../shell/roles.ts";
import { Icon } from "../../ui/Icon.tsx";
import { Button } from "../../ui/Button.tsx";
import { agentsQuery } from "../agents/queries.ts";
import { sessionsQuery } from "../chat/queries.ts";
import { Activity } from "./Activity.tsx";
import { AgentTicks } from "./AgentTicks.tsx";
import { type Counted, counted } from "./counts.ts";
import { Needing } from "./Needing.tsx";
import styles from "./Overview.module.css";

const most = 200;

// The agent list counts all open sessions. Other states come from the
// latest sessions, which the server pages in order of last activity.
export function Overview() {
  const { space } = useParams({ from: "/window/s/$space/overview" });
  const api = useApi();
  const me = useMe();
  const agents = useSuspenseQuery(agentsQuery(api, space));
  const read = useInfiniteQuery(sessionsQuery(api, space, false, [], "both"));
  const sessions = (read.data?.pages ?? []).flatMap((page) => page.sessions);
  const { hasNextPage, isFetching, isError, fetchNextPage } = read;
  useEffect(() => {
    if (hasNextPage && !isFetching && !isError && sessions.length < most)
      void fetchNextPage();
  }, [hasNextPage, isFetching, isError, sessions.length, fetchNextPage]);
  const attention = useRef<HTMLDivElement>(null);
  const [now, setNow] = useState(() => new Date());
  useEffect(() => {
    const tick = setInterval(() => setNow(new Date()), 60000);
    return () => clearInterval(tick);
  }, []);
  const acts = (session: Session) => actsIn(me, session);
  const rows = counted(agents.data, sessions, acts, now);
  const sum = (of: (row: Counted) => number) =>
    rows.reduce((total, row) => total + of(row), 0);
  const names = new Map(agents.data.map((agent) => [agent.id, agent.name]));
  const needing = sessions
    .filter(
      (session) =>
        names.has(session.agent_id) &&
        !session.ended_at &&
        session.last_turn?.waiting,
    )
    .filter(acts)
    .toReversed();
  const refresh = () => {
    setNow(new Date());
    void agents.refetch();
    void read.refetch();
  };
  const loading = read.isPending || (!read.data && read.isError);
  const queued = sum((row) => row.queued);
  const others = sum((row) => row.waits);
  return (
    <section className={styles.overview} aria-label="Overview">
      <div className={styles.content}>
        <Heading
          title="Overview"
          subtitle={
            <>
              Sessions and agent workload in <strong>{space}</strong>
              {hasNextPage && (
                <>
                  {" "}
                  · Open counts include all sessions. Other metrics cover the
                  latest {sessions.length} sessions.
                </>
              )}
            </>
          }
          tools={
            <Button
              disabled={isFetching || agents.isFetching}
              onClick={refresh}
            >
              <Icon glyph={RefreshCw} size={14} />
              Refresh
            </Button>
          }
        />
        {(isError || agents.isError) && (
          <p role="alert" className={styles.error}>
            Some session data is unavailable. Refresh to try again.
          </p>
        )}
        <div className={styles.stats}>
          <Stat
            name="Open sessions"
            count={sum((row) => row.agent.open_sessions ?? 0)}
            loading={false}
            glyph={MessagesSquare}
            tone="open"
            note={loading ? "" : `${sum((row) => row.ended)} ended today`}
          />
          <Stat
            name="Running"
            count={sum((row) => row.running)}
            loading={loading}
            glyph={Pulse}
            tone="running"
            note={`${queued} queued`}
          />
          <Stat
            name="Awaiting you"
            count={needing.length}
            loading={loading}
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
            count={sum((row) => row.failed)}
            loading={loading}
            glyph={CircleAlert}
            tone="failed"
            note="Latest turn failed"
          />
        </div>
        <AgentTicks
          rows={rows}
          loading={loading}
          loaded={sessions.length}
          partial={hasNextPage}
          fetching={isFetching}
          more={() => void fetchNextPage()}
        />
        <div className={styles.beside}>
          {needing.length > 0 && (
            <div tabIndex={-1} ref={attention}>
              <Needing space={space} sessions={needing} names={names} />
            </div>
          )}
          <Activity
            space={space}
            sessions={sessions}
            acts={acts}
            names={names}
            loading={read.isPending}
            failed={isError}
          />
        </div>
      </div>
    </section>
  );
}

function Stat({
  name,
  count,
  loading,
  glyph,
  tone,
  note,
  review,
}: {
  name: string;
  count: number;
  loading: boolean;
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
      <strong>{loading ? "—" : count}</strong>
      <span>{name}</span>
      <small>{loading ? "" : note}</small>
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
