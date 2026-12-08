import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import type { Session } from "../../client/api.ts";
import { useApi, useMe, useSpace } from "../../shell/queries.ts";
import { useSettings } from "../../shell/settings.ts";
import { Dot } from "../../ui/Dot.tsx";
import { Mark } from "../../ui/Mark.tsx";
import { Segmented } from "../../ui/Segmented.tsx";
import { agentsQuery } from "../agents/queries.ts";
import { sessionsQuery } from "./queries.ts";
import styles from "./SessionList.module.css";
import { daysAgo, when } from "./when.ts";

const whose = [
  { value: "mine", name: "Mine" },
  { value: "all", name: "All" },
] as const;

// The sessions of the space in the sidebar: those that wait for a person
// first, and then by the day of their newest message. Where callers sign
// in it has the person's own, or everyone's.
export function SessionList() {
  const space = useSpace();
  if (!space) return null;
  return <Sessions space={space.name} />;
}

function Sessions({ space }: { space: string }) {
  const api = useApi();
  const signedIn = useMe().kind === "person";
  const [settings, change] = useSettings();
  const mine = signedIn && settings.sessions === "mine";
  const sessions = useInfiniteQuery(sessionsQuery(api, space, mine));
  const agents = useQuery(agentsQuery(api, space));
  const names = new Map(agents.data?.map((agent) => [agent.id, agent.name]));
  const listed = sessions.data?.pages.flat() ?? [];
  return (
    <div className={styles.list}>
      {signedIn && (
        <div className={styles.head}>
          Sessions
          <Segmented
            small
            label="Whose sessions"
            value={settings.sessions}
            choices={whose}
            onChange={(sessions) => change({ sessions })}
          />
        </div>
      )}
      {sessions.isError && (
        <p className={styles.note}>
          Could not load the sessions.{" "}
          <button type="button" onClick={() => sessions.refetch()}>
            Try again
          </button>
        </p>
      )}
      {sessions.isSuccess && listed.length === 0 && (
        <p className={styles.note}>No sessions</p>
      )}
      {groups(listed).map(([name, group]) => (
        <section key={name} aria-label={name}>
          <h2>{name}</h2>
          {group.map((session) => (
            <Link
              key={session.id}
              to="/s/$space/chat/$session"
              params={{ space, session: session.id }}
              className={styles.row}
              data-ended={session.ended_at ? "" : undefined}
            >
              <Mark small name={names.get(session.agent_id) ?? "?"} />
              <span className={styles.title}>
                {session.title || "Untitled"}
              </span>
              <State session={session} />
            </Link>
          ))}
        </section>
      ))}
      {sessions.hasNextPage && (
        <button
          type="button"
          className={styles.more}
          disabled={sessions.isFetchingNextPage}
          onClick={() => sessions.fetchNextPage()}
        >
          Show older
        </button>
      )}
    </div>
  );
}

// At the end of a line: how the session's newest turn is, if it has not
// ended well, or else when its newest message came.
function State({ session }: { session: Session }) {
  const turn = session.last_turn;
  if (turn?.waiting) return <Dot state="waiting" />;
  if (turn?.state === "running") return <Dot state="running" />;
  if (turn?.state === "queued") return <Dot state="queued" />;
  if (turn?.state === "failed") return <Dot state="failed" />;
  return <span className={styles.when}>{when(session.active_at)}</span>;
}

// The sessions in groups, in their order: those that wait for the person,
// today's, yesterday's, and the rest.
function groups(sessions: Session[]): [string, Session[]][] {
  const named = new Map<string, Session[]>();
  for (const session of sessions) {
    const days = daysAgo(session.active_at);
    const name = session.last_turn?.waiting
      ? "Needs you"
      : days <= 0
        ? "Today"
        : days === 1
          ? "Yesterday"
          : "Earlier";
    named.set(name, [...(named.get(name) ?? []), session]);
  }
  return ["Needs you", "Today", "Yesterday", "Earlier"].flatMap((name) =>
    named.has(name) ? [[name, named.get(name)!] as [string, Session[]]] : [],
  );
}
