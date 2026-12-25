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
import { Button } from "../../ui/Button.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import { looks } from "../../ui/looks.ts";
import { when } from "../../ui/when.ts";
import { agentsQuery, byAgent, countsQuery } from "../agents/queries.ts";
import { listedSessions, sessionsQuery } from "../chat/queries.ts";
import { Usage } from "../usage/Usage.tsx";
import { useUsage } from "../usage/useUsage.ts";
import { Activity } from "./Activity.tsx";
import { AgentTicks } from "./AgentTicks.tsx";
import { counted } from "./counts.ts";
import { Now } from "./Figures.tsx";
import { Flock } from "./Flock.tsx";
import { headline } from "./headline.ts";
import { Needing } from "./Needing.tsx";
import styles from "./Overview.module.css";

const all = new Intl.ListFormat("en");

// What goes on in the space, told in a sentence over its agents on a wire:
// how many sessions are in each state now, what waits for the person, each
// agent with its latest sessions, what was asked of them in a period, and
// what happened last.
export function Overview() {
  const { space } = useParams({ from: "/window/s/$space/overview" });
  const api = useApi();
  const me = useMe();
  const agents = useSuspenseQuery(agentsQuery(api, space));
  const client = useQueryClient();
  const counts = useQuery(countsQuery(api, space));
  const usage = useUsage(space);
  const recent = useQuery({
    queryKey: ["recent-sessions", space],
    queryFn: ({ signal }) => api.recentSessions(space, signal),
    staleTime: 15000,
  });
  const stats = counts.isError ? undefined : counts.data;
  const total = stats?.total;
  const requests = useInfiniteQuery(
    sessionsQuery(api, space, false, [], "open", {
      needsResponse: true,
      order: "waiting",
    }),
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
    byAgent(counts),
    usage.byAgent,
    recent.isError ? [] : (recent.data ?? []),
  );
  const names = new Map(agents.data.map((agent) => [agent.id, agent.name]));
  const refresh = () => {
    void agents.refetch();
    void counts.refetch();
    void usage.query.refetch();
    void recent.refetch();
    void client.invalidateQueries({ queryKey: ["sessions", { space }] });
  };
  const unavailable = [
    agents.isError && "agent list",
    counts.isError && "session counts",
    recent.isError && "recent sessions",
    requests.isError && "pending requests",
  ].filter((what) => what !== false);
  const empty = rows.length === 0;
  return (
    <section className={page.page} aria-label="Overview">
      <div className={`${page.scroll} ${styles.whole}`}>
        <div className={styles.hero}>
          <Heading
            // Nothing is said of the agents before it is known.
            title={
              empty || stats ? headline(rows) : counts.isError ? "Overview" : ""
            }
            tools={
              <>
                {stats && (
                  <span className={styles.updated}>
                    Updated {when(stats.observed_at, usage.now)}
                  </span>
                )}
                <IconButton
                  label="Refresh"
                  glyph={RefreshCw}
                  disabled={
                    recent.isFetching ||
                    counts.isFetching ||
                    usage.query.isFetching ||
                    agents.isFetching ||
                    requests.isFetching
                  }
                  onClick={refresh}
                />
              </>
            }
          />
          {empty ? (
            <div className={styles.empty}>
              <p>
                {edits
                  ? "Give one a model, the tools it may use and what it is for. It will land on this wire."
                  : "An editor of the space adds them."}
              </p>
              {edits && (
                <Link
                  to="/s/$space/agents/new"
                  params={{ space }}
                  {...looks("primary")}
                >
                  <Icon glyph={Plus} />
                  New agent
                </Link>
              )}
            </div>
          ) : (
            <div className={styles.now}>
              <Now space={space} counts={total} needs={pending} />
            </div>
          )}
          <Flock space={space} rows={rows} now={usage.now} />
        </div>
        {unavailable.length > 0 && (
          <p role="alert" className={styles.error}>
            Could not load the {all.format(unavailable)}
            <Button small onClick={refresh}>
              Try again
            </Button>
          </p>
        )}
        <div className={styles.content} data-empty={empty || undefined}>
          {!empty && (
            <div className={styles.main}>
              {needing.length > 0 && (
                <Needing
                  key={`needs ${space}`}
                  space={space}
                  sessions={needing}
                  names={names}
                  count={pending}
                />
              )}
              <AgentTicks rows={rows} />
            </div>
          )}
          {/* The sessions of a deleted agent stay. */}
          {(!empty || !!recent.data?.length) && (
            <div className={styles.side}>
              {!empty && <Usage usage={usage} />}
              <Activity
                key={`activity ${space}`}
                space={space}
                acts={acts}
                names={names}
              />
            </div>
          )}
        </div>
      </div>
    </section>
  );
}
