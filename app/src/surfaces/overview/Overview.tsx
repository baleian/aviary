import {
  useInfiniteQuery,
  useQuery,
  useQueryClient,
  useSuspenseQuery,
} from "@tanstack/react-query";
import { Link, useParams } from "@tanstack/react-router";
import { Plus, RefreshCw } from "lucide-react";
import type { Session } from "../../client/api.ts";
import { Heading } from "../../shell/Heading.tsx";
import page from "../../shell/Page.module.css";
import { useApi, useMe, useSpace } from "../../shell/queries.ts";
import { actsIn, editsIn } from "../../shell/roles.ts";
import { Wire } from "../../ui/Birds.tsx";
import { Button } from "../../ui/Button.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import { looks } from "../../ui/looks.ts";
import { when } from "../../ui/when.ts";
import { agentsQuery } from "../agents/queries.ts";
import { useWorkload } from "../agents/workload.ts";
import { listedSessions, sessionsQuery } from "../chat/queries.ts";
import { Activity } from "./Activity.tsx";
import { AgentTicks } from "./AgentTicks.tsx";
import { counted } from "./counts.ts";
import { Figures } from "./Figures.tsx";
import { Needing } from "./Needing.tsx";
import styles from "./Overview.module.css";

const all = new Intl.ListFormat("en");

// What goes on in the space: how many sessions are in each state now and
// what was asked of the agents in a period, what waits for the person,
// each agent with its latest sessions, and what happened last.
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
  // The route found the space.
  const edits = editsIn(me, useSpace()!);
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
  const unavailable = [
    agents.isError && "agent list",
    workload.query.isError && "workload statistics",
    recent.isError && "recent sessions",
    requests.isError && "pending requests",
  ].filter((what) => what !== false);
  return (
    <section className={page.page} aria-label="Overview">
      <Heading
        title="Overview"
        tools={
          <>
            {workload.stats && (
              <span className={styles.updated}>
                Updated {when(workload.stats.observed_at, workload.now)}
              </span>
            )}
            <IconButton
              label="Refresh"
              glyph={RefreshCw}
              disabled={
                recent.isFetching ||
                workload.query.isFetching ||
                agents.isFetching ||
                requests.isFetching
              }
              onClick={refresh}
            />
          </>
        }
      />
      <div className={page.scroll}>
        {unavailable.length > 0 && (
          <p role="alert" className={styles.error}>
            Could not load the {all.format(unavailable)}
            <Button small onClick={refresh}>
              Try again
            </Button>
          </p>
        )}
        <Figures
          space={space}
          counts={total}
          needs={pending}
          workload={workload}
        />
        <div className={styles.content}>
          {needing.length > 0 && (
            <Needing
              key={`needs ${space}`}
              space={space}
              sessions={needing}
              names={names}
              count={pending}
            />
          )}
          {rows.length > 0 ? (
            <AgentTicks rows={rows} />
          ) : (
            <div className={page.none}>
              <Wire />
              <h2>No agents</h2>
              {edits ? (
                <Link
                  to="/s/$space/agents/new"
                  params={{ space }}
                  {...looks("primary")}
                >
                  <Icon glyph={Plus} />
                  New agent
                </Link>
              ) : (
                <p>An editor of the space adds them.</p>
              )}
            </div>
          )}
          {/* The sessions of a deleted agent stay. */}
          {(rows.length > 0 || !!recent.data?.length) && (
            <Activity
              key={`activity ${space}`}
              space={space}
              acts={acts}
              names={names}
            />
          )}
        </div>
      </div>
    </section>
  );
}
