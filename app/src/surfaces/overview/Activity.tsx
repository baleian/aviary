import { useInfiniteQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ChevronRight } from "lucide-react";
import { useState } from "react";
import type { Session } from "../../client/api.ts";
import { useApi } from "../../shell/queries.ts";
import { listedSessions, sessionsQuery } from "../chat/queries.ts";
import { Dot } from "../../ui/Dot.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { Segmented } from "../../ui/Segmented.tsx";
import {
  ago,
  type Happened,
  happened,
  sessionTitle,
  type State,
} from "./counts.ts";
import styles from "./Overview.module.css";

const filters = [
  { value: "all", name: "All" },
  { value: "running", name: "Running" },
  { value: "needs", name: "Needs you" },
  { value: "failed", name: "Failed" },
  { value: "ended", name: "Ended" },
] as const;

// What happened last in the sessions, the newest first, of all of them or
// of those that the person chooses: those that need them, that failed, or
// that ended. loading tells that the sessions are still read. names has
// the names of the agents, by their IDs.
export function Activity({
  space,
  sessions,
  acts,
  names,
  loading,
  failed,
}: {
  space: string;
  sessions: Session[];
  acts: (session: Session) => boolean;
  names: Map<string, string>;
  loading: boolean;
  failed: boolean;
}) {
  const [expanded, setExpanded] = useState(false);
  const [filter, setFilter] =
    useState<(typeof filters)[number]["value"]>("all");
  // The unfiltered feed shares the workload sample. A selected state has
  // its own cursor, including requests older than the sample.
  const filtered = useInfiniteQuery({
    ...sessionsQuery(
      useApi(),
      space,
      false,
      [],
      filter === "ended" ? "ended" : "open",
      filter === "needs"
        ? { needsResponse: true }
        : filter === "running" || filter === "failed"
          ? { status: [filter] }
          : {},
    ),
    enabled: filter !== "all",
  });
  const all = filter === "all";
  const told = happened(all ? sessions : listedSessions(filtered.data), acts);
  return (
    <section className={styles.panel} aria-label="Activity">
      <header className={styles.head}>
        <h2>Activity</h2>
        <span className={styles.tools}>
          <Segmented
            small
            label="Which activity"
            value={filter}
            choices={filters}
            onChange={(choice) => {
              setExpanded(false);
              setFilter(choice);
            }}
          />
        </span>
      </header>
      {expanded && (
        <button
          type="button"
          className={styles.collapse}
          onClick={() => setExpanded(false)}
        >
          Group completed turns
        </button>
      )}
      {told.length === 0 ? (
        <p className={styles.none}>
          {(all ? loading : filtered.isPending)
            ? "Loading sessions…"
            : (all ? failed : filtered.isError)
              ? "Activity unavailable."
              : filter === "all"
                ? "No session activity yet."
                : "No matching activity."}
          {!all && filtered.isError && (
            <button
              type="button"
              className={styles.moreRequests}
              onClick={() => filtered.refetch()}
            >
              Try again
            </button>
          )}
        </p>
      ) : (
        <ol key={filter} className={styles.activity}>
          {(expanded ? told : folded(told)).map((entry) =>
            "count" in entry ? (
              <li key={entry.first} className={styles.fold}>
                <span className={styles.glyph}>
                  <i data-state="idle" />
                </span>
                <button type="button" onClick={() => setExpanded(true)}>
                  {entry.count} turns ended{" "}
                  <Icon glyph={ChevronRight} size={13} />
                </button>
              </li>
            ) : (
              <Event
                key={entry.session.id}
                space={space}
                entry={entry}
                agent={names.get(entry.session.agent_id) ?? ""}
              />
            ),
          )}
          {!all && (filtered.hasNextPage || filtered.isError) && (
            <li>
              <button
                type="button"
                className={styles.moreRequests}
                disabled={filtered.isFetching}
                onClick={() =>
                  filtered.isRefetchError
                    ? filtered.refetch()
                    : filtered.fetchNextPage()
                }
              >
                {filtered.isError
                  ? "Try again"
                  : filtered.isFetchingNextPage
                    ? "Loading…"
                    : "Show more activity"}
              </button>
            </li>
          )}
        </ol>
      )}
    </section>
  );
}

// What is told of what happened: one that is plain is told with those
// around it, as how many they are.
function folded(
  told: Happened[],
): (Happened | { count: number; first: string })[] {
  const entries: (Happened | { count: number; first: string })[] = [];
  for (const entry of told) {
    const last = entries.at(-1);
    if (!entry.plain) entries.push(entry);
    else if (last && "count" in last) last.count++;
    else entries.push({ count: 1, first: entry.session.id });
  }
  // One alone is told as itself.
  return entries.map((entry) =>
    "count" in entry && entry.count === 1
      ? told.find((other) => other.session.id === entry.first)!
      : entry,
  );
}

const says: Record<State, string> = {
  needs: "waits for you",
  waits: "waits for an answer",
  running: "runs",
  queued: "waits in the queue",
  failed: "failed",
  idle: "ended its turn",
  ended: "ended",
};

// What happened last in a session, in a line: how it is, its agent, the
// session by its title with what happened, and when. It leads to the
// session.
function Event({
  space,
  entry: { session, state, at },
  agent,
}: {
  space: string;
  entry: Happened;
  agent: string;
}) {
  const failure = session.last_turn?.failure;
  return (
    <li>
      <span className={styles.glyph}>
        {state === "needs" ? (
          <Dot state="waiting" silent />
        ) : state === "running" ? (
          <Dot state="running" silent />
        ) : state === "failed" ? (
          <Dot state="failed" silent />
        ) : state === "queued" || state === "waits" ? (
          <Dot state="queued" silent />
        ) : (
          <i data-state={state} />
        )}
      </span>
      <span className={styles.agent}>{agent}</span>
      <span className={styles.what}>
        <Link
          to="/s/$space/chat/$session"
          params={{ space, session: session.id }}
        >
          <b>{sessionTitle(session)}</b>
        </Link>{" "}
        {state === "waits" && session.owner?.name
          ? `waits for ${session.owner.name}`
          : state === "ended" && session.end_reason === "expired"
            ? "expired"
            : says[state]}
        {state === "failed" && (failure?.message ?? failure?.reason) && (
          <span className={styles.sub}>
            {failure?.message ?? failure?.reason}
          </span>
        )}
        {state === "needs" && (
          <Link
            to="/s/$space/chat/$session"
            params={{ space, session: session.id }}
            className={styles.review}
          >
            Review
            <Icon glyph={ChevronRight} size={14} />
          </Link>
        )}
      </span>
      <span className={styles.time}>{ago(at)}</span>
    </li>
  );
}
