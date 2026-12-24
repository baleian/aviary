import { useInfiniteQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ChevronRight } from "lucide-react";
import { useState } from "react";
import type { Session } from "../../client/api.ts";
import { useApi } from "../../shell/queries.ts";
import { Icon } from "../../ui/Icon.tsx";
import { Mark } from "../../ui/Mark.tsx";
import { Select } from "../../ui/Select.tsx";
import { listedSessions, sessionsQuery } from "../chat/queries.ts";
import {
  ago,
  type Happened,
  happened,
  sessionTitle,
  stateLabels,
} from "./counts.ts";
import styles from "./Overview.module.css";

const filters = [
  { value: "all", name: "All activity" },
  { value: "running", name: "Running" },
  { value: "needs", name: "Needs you" },
  { value: "failed", name: "Failed" },
  { value: "ended", name: "Ended" },
] as const;

// Each activity filter has its own cursor, independent of the workload.
export function Activity({
  space,
  acts,
  names,
}: {
  space: string;
  acts: (session: Session) => boolean;
  names: Map<string, string>;
}) {
  const [expanded, setExpanded] = useState(false);
  const [filter, setFilter] =
    useState<(typeof filters)[number]["value"]>("all");
  const filtered = useInfiniteQuery(
    sessionsQuery(
      useApi(),
      space,
      false,
      [],
      filter === "all" ? "both" : filter === "ended" ? "ended" : "open",
      filter === "needs"
        ? { needsResponse: "latest" }
        : filter === "running" || filter === "failed"
          ? { status: [filter] }
          : {},
    ),
  );
  const told = happened(listedSessions(filtered.data), acts);
  return (
    <section aria-label="Activity">
      <header className={styles.head}>
        <h2>Activity</h2>
        <Select
          quiet
          label="Which activity"
          value={filter}
          choices={filters}
          onChange={(choice) => {
            setExpanded(false);
            setFilter(choice);
          }}
        />
      </header>
      {told.length === 0 ? (
        <p className={styles.none}>
          {filtered.isPending
            ? "Loading…"
            : filtered.isError
              ? "Activity unavailable."
              : filter === "all"
                ? "Nothing has happened yet."
                : "Nothing like that lately."}
          {filtered.isError && (
            <button
              type="button"
              className={styles.more}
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
                <button type="button" onClick={() => setExpanded(true)}>
                  {entry.count} sessions answered
                  <Icon glyph={ChevronRight} size={13} />
                </button>
              </li>
            ) : (
              <Event
                key={entry.session.id}
                space={space}
                entry={entry}
                agent={names.get(entry.session.agent_id) ?? "Deleted agent"}
              />
            ),
          )}
          {expanded && (
            <li className={styles.fold}>
              <button type="button" onClick={() => setExpanded(false)}>
                Show less
              </button>
            </li>
          )}
          {(filtered.hasNextPage || filtered.isError) && (
            <li className={styles.last}>
              <button
                type="button"
                className={styles.more}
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

// How many of the newest are told each by itself, whatever they are.
const newest = 4;

// What is told of what happened: after the newest, one that is plain is told
// with those around it, as how many they are.
function folded(
  told: Happened[],
): (Happened | { count: number; first: string })[] {
  const entries: (Happened | { count: number; first: string })[] = [];
  for (const [at, entry] of told.entries()) {
    const last = entries.at(-1);
    if (!entry.plain || at < newest) entries.push(entry);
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

// What happened last in a session: the session by its title, which leads
// to it, over its agent and how it is, and when.
function Event({
  space,
  entry: { session, state, at },
  agent,
}: {
  space: string;
  entry: Happened;
  agent: string;
}) {
  const failure =
    state === "failed"
      ? (session.last_turn?.failure?.message ??
        session.last_turn?.failure?.reason)
      : undefined;
  const says =
    state === "idle"
      ? "Answered"
      : state === "waits" && session.owner?.name
        ? `Waits for ${session.owner.name}`
        : state === "ended" && session.end_reason === "expired"
          ? "Expired"
          : stateLabels[state];
  return (
    <li>
      <Mark name={agent} busy={state === "running"} />
      <span className={styles.what}>
        <Link
          to="/s/$space/chat/$session"
          params={{ space, session: session.id }}
        >
          {sessionTitle(session)}
        </Link>
        <small title={failure}>
          <span data-state={state}>{says}</span> · {agent}
          {failure && ` · ${failure}`}
        </small>
      </span>
      <span className={styles.time}>{ago(at)}</span>
    </li>
  );
}
