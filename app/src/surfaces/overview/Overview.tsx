import { useInfiniteQuery, useSuspenseQuery } from "@tanstack/react-query";
import { useParams } from "@tanstack/react-router";
import { useEffect } from "react";
import type { Session } from "../../client/api.ts";
import { Panel } from "../../shell/Panel.tsx";
import { useApi, useMe } from "../../shell/queries.ts";
import { actsIn } from "../../shell/roles.ts";
import { Dot } from "../../ui/Dot.tsx";
import { daysAgo } from "../../ui/when.ts";
import { agentsQuery } from "../agents/queries.ts";
import { sessionsQuery } from "../chat/queries.ts";
import { Activity } from "./Activity.tsx";
import { AgentTicks } from "./AgentTicks.tsx";
import { type Counted, counted } from "./counts.ts";
import { Needing } from "./Needing.tsx";
import styles from "./Overview.module.css";

// How many of the sessions that were active last the overview reads at
// most, and how far back.
const most = 200;

// What goes on in a space: how many sessions need the person, run, are
// open and ended today, the agents with a tick for each of their sessions,
// and what happened last in the sessions. It counts the sessions that were
// active within a day, as many as it reads at most, and takes how many
// each agent has open from the server, which counts them all.
export function Overview() {
  const { space } = useParams({ from: "/window/s/$space/overview" });
  const api = useApi();
  const me = useMe();
  const agents = useSuspenseQuery(agentsQuery(api, space)).data;
  const read = useInfiniteQuery(sessionsQuery(api, space, false, [], "both"));
  const sessions = (read.data?.pages ?? []).flatMap((page) => page.sessions);
  // More of them are read until they reach back a day.
  const { hasNextPage, isFetchingNextPage, fetchNextPage } = read;
  const oldest = sessions.at(-1)?.active_at;
  useEffect(() => {
    if (
      hasNextPage &&
      !isFetchingNextPage &&
      sessions.length < most &&
      oldest !== undefined &&
      daysAgo(oldest) < 1
    ) {
      void fetchNextPage();
    }
  }, [hasNextPage, isFetchingNextPage, fetchNextPage, sessions.length, oldest]);

  const acts = (session: Session) => actsIn(me, session);
  const rows = counted(agents, sessions, acts);
  const sum = (of: (row: Counted) => number) =>
    rows.reduce((total, row) => total + of(row), 0);
  const names = new Map(agents.map((agent) => [agent.id, agent.name]));
  // The sessions that wait for the person, the one that waited longest
  // first.
  const needing = sessions
    .filter((session) => !session.ended_at && session.last_turn?.waiting)
    .filter(acts)
    .toReversed();
  return (
    <Panel title="Overview">
      <div className={styles.overview}>
        <dl className={styles.stats}>
          <Stat name="Need you" count={sum((row) => row.needs)} dot="waiting" />
          <Stat
            name="Running"
            count={sum((row) => row.running)}
            dot="running"
          />
          <Stat
            name="Open sessions"
            count={sum((row) => row.agent.open_sessions ?? 0)}
          />
          <Stat name="Ended today" count={sum((row) => row.ended)} />
        </dl>
        <div className={styles.grid}>
          <AgentTicks rows={rows} count={agents.length} />
          <div className={styles.beside}>
            {needing.length > 0 && (
              <Needing space={space} sessions={needing} names={names} />
            )}
            <Activity
              space={space}
              sessions={sessions}
              acts={acts}
              names={names}
              loading={read.isPending}
            />
          </div>
        </div>
      </div>
    </Panel>
  );
}

// One of the numbers at the top, over what it counts.
function Stat({
  name,
  count,
  dot,
}: {
  name: string;
  count: number;
  dot?: "waiting" | "running";
}) {
  return (
    <div>
      <dd>{count}</dd>
      <dt>
        {dot === "waiting" && <Dot state="waiting" silent />}
        {dot === "running" && <i className={styles.runs} />}
        {name}
      </dt>
    </div>
  );
}
