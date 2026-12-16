import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { Link, useNavigate, useParams } from "@tanstack/react-router";
import { Archive, ArrowRight, CircleStop, Trash2 } from "lucide-react";
import { useState } from "react";
import type { Me, Session } from "../../client/api.ts";
import { useApi, useMe, useSpace } from "../../shell/queries.ts";
import { actsIn } from "../../shell/roles.ts";
import { useSettings } from "../../shell/settings.ts";
import { Dot } from "../../ui/Dot.tsx";
import { Fork } from "../../ui/glyphs.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { Mark } from "../../ui/Mark.tsx";
import { MoreMenu } from "../../ui/MoreMenu.tsx";
import { useSeen } from "../../ui/seen.ts";
import { Segmented } from "../../ui/Segmented.tsx";
import { Tooltip } from "../../ui/Tooltip.tsx";
import { dayAndTime, daysAgo, when } from "../../ui/when.ts";
import { agentsQuery } from "../agents/queries.ts";
import { sessionTitle, stateLabels, stateOf } from "../overview/counts.ts";
import { AgentFilter } from "./AgentFilter.tsx";
import { Ending } from "./Ending.tsx";
import { forkable, forkTitle, useFork, useForking } from "./fork.ts";
import { sessionsQuery } from "./queries.ts";
import styles from "./SessionList.module.css";
import { SessionState } from "./SessionState.tsx";

const whose = [
  { value: "mine", name: "Mine" },
  { value: "all", name: "All" },
] as const;

// The sessions of the space in the sidebar that have not ended: those that
// wait for a person first, and then by the day of their newest message. It
// has the sessions of the agents that the person chose, or of all, and
// where callers sign in the person's own, or everyone's. The list turns to
// those that have ended. A menu on a session's line forks the session, and
// ends it, or deletes what is kept of one that has ended. A fork is on the
// list while the server makes it.
export function SessionList() {
  const space = useSpace();
  if (!space) return null;
  return <Sessions key={space.name} space={space.name} />;
}

function Sessions({ space }: { space: string }) {
  const api = useApi();
  const navigate = useNavigate();
  const current = useParams({
    strict: false,
    select: (params) => params.session,
  });
  const me = useMe();
  const signedIn = me.kind === "person";
  const [settings, change] = useSettings();
  const mine = signedIn && settings.sessions === "mine";
  const agents = useQuery(agentsQuery(api, space));
  const names = new Map(agents.data?.map((agent) => [agent.id, agent.name]));
  // The agents whose sessions the list has, of those that the space still
  // has: of all its agents if none are chosen.
  const chosen = (settings.agents[space] ?? []).filter(
    (id) => !agents.data || names.has(id),
  );
  // Whether the list has the sessions that have ended, in place of those
  // that have not.
  const [archived, setArchived] = useState(false);
  const sessions = useInfiniteQuery(
    sessionsQuery(api, space, mine, chosen, archived ? "ended" : "open"),
  );
  const listed = sessions.data?.pages.flatMap((page) => page.sessions) ?? [];
  // The session that the person is asked about before it is ended or
  // deleted. What was asked stays as the question closes.
  const [asked, setAsked] = useState<{
    session: Session;
    to: "end" | "delete";
  }>();
  const [asking, setAsking] = useState(false);
  const fork = useFork(space);
  const forking = useForking();
  // The forks that the server makes now, of the sessions of the space's
  // agents, are on the list from the first, where they will be.
  const coming = archived
    ? []
    : forking.filter(
        (session) =>
          names.has(session.agent_id) &&
          (!chosen.length || chosen.includes(session.agent_id)),
      );
  const grouped = groups(listed, me);
  const waiting = grouped.find(([name]) => name === "Needs you")?.[1] ?? [];
  const next =
    waiting[waiting.findIndex((s) => s.id === current) + 1] ?? waiting[0];
  if (coming.length > 0 && !grouped.some(([name]) => name === "Today")) {
    grouped.splice(grouped[0]?.[0] === "Needs you" ? 1 : 0, 0, ["Today", []]);
  }
  const ask = (session: Session, to: "end" | "delete") => {
    setAsked({ session, to });
    setAsking(true);
  };
  // The list reads on when its end comes into view.
  const older = useSeen(() => {
    if (!sessions.isFetchingNextPage) void sessions.fetchNextPage();
  });
  return (
    <div className={styles.list}>
      <div className={styles.head}>
        {archived ? "Archived" : "Sessions"}
        <span className={styles.filters}>
          <Tooltip label="Archived">
            <button
              type="button"
              className={styles.archived}
              aria-pressed={archived}
              onClick={() => setArchived(!archived)}
            >
              <Icon glyph={Archive} size={14} />
            </button>
          </Tooltip>
          <AgentFilter
            agents={agents.data ?? []}
            chosen={chosen}
            onChange={(chosen) =>
              change({ agents: { ...settings.agents, [space]: chosen } })
            }
          />
          {signedIn && (
            <Segmented
              small
              label="Whose sessions"
              value={settings.sessions}
              choices={whose}
              onChange={(sessions) => change({ sessions })}
            />
          )}
        </span>
      </div>
      {sessions.isPending && (
        <p className={`${styles.note} ${styles.waiting}`} role="status">
          Loading the sessions
        </p>
      )}
      {sessions.isError && (
        <p className={styles.note}>
          Could not load the sessions.{" "}
          <button type="button" onClick={() => sessions.refetch()}>
            Try again
          </button>
        </p>
      )}
      {sessions.isSuccess && listed.length === 0 && coming.length === 0 && (
        <p className={styles.note}>
          {archived ? "No archived sessions" : "No sessions"}
        </p>
      )}
      {grouped.map(([name, group]) => (
        <section
          key={name}
          aria-label={name}
          data-needs={name === "Needs you" || undefined}
        >
          <h2>
            {name}
            {name === "Needs you" && (
              <>
                <span
                  className={styles.total}
                  title="Requests in the sessions loaded so far"
                >
                  {group.length}
                </span>
                {next && next.id !== current && (
                  <Tooltip label="Open next request">
                    <button
                      type="button"
                      className={styles.next}
                      onClick={() =>
                        navigate({
                          to: "/s/$space/chat/$session",
                          params: { space, session: next.id },
                        })
                      }
                    >
                      Next <Icon glyph={ArrowRight} size={13} />
                    </button>
                  </Tooltip>
                )}
              </>
            )}
          </h2>
          {name === "Today" &&
            coming.map((session) => (
              <div key={`fork ${session.id}`} className={styles.line}>
                <Link
                  to="/s/$space/chat/$session/fork"
                  params={{ space, session: session.id }}
                  className={styles.row}
                >
                  <Mark small name={names.get(session.agent_id) ?? "?"} />
                  <span className={styles.title}>{forkTitle(session)}</span>
                  <Dot state="running" silent />
                </Link>
              </div>
            ))}
          {group.map((session) => {
            const state = stateOf(session, actsIn(me, session));
            const agent = names.get(session.agent_id) ?? "Unknown agent";
            const title = sessionTitle(session);
            const detail =
              !session.title?.trim() || (state !== "idle" && state !== "ended");
            return (
              <div key={session.id} className={styles.line}>
                <Link
                  to="/s/$space/chat/$session"
                  params={{ space, session: session.id }}
                  // Not the session's when its fork is shown at its address.
                  activeOptions={{ exact: true }}
                  ref={session.id === current ? reveal : undefined}
                  className={styles.row}
                  data-ended={session.ended_at ? "" : undefined}
                  data-state={state}
                  title={`${title}\n${agent} · ${stateLabels[state]} · ${dayAndTime(session.active_at)}`}
                >
                  <Mark small name={agent} />
                  <span className={styles.words}>
                    <span className={styles.title}>{title}</span>
                    {detail && (
                      <span className={styles.detail}>
                        <span>{agent}</span>
                        {state === "needs" ? (
                          <time dateTime={session.active_at}>
                            {when(session.active_at)}
                          </time>
                        ) : (
                          state !== "idle" &&
                          state !== "ended" && <span>{stateLabels[state]}</span>
                        )}
                      </span>
                    )}
                  </span>
                  <SessionState state={state} at={session.active_at} />
                </Link>
                <More
                  session={session}
                  forking={forking.some((other) => other.id === session.id)}
                  onFork={() => fork.mutate(session)}
                  onAsk={(to) => ask(session, to)}
                />
              </div>
            );
          })}
        </section>
      ))}
      {sessions.hasNextPage && (
        <button
          // Seen anew after each page, in case it is still in view.
          key={sessions.data?.pages.length}
          ref={older}
          type="button"
          className={styles.more}
          disabled={sessions.isFetchingNextPage}
          onClick={() => sessions.fetchNextPage()}
        >
          Show older
        </button>
      )}
      <Ending
        space={space}
        session={asked?.session}
        to={asked?.to ?? "end"}
        named
        open={asking}
        onClose={() => setAsking(false)}
      />
    </div>
  );
}

// After a jump from the finder, keep the selected row within the scrolling
// list, clear of the sticky filters. Live updates should not steal scroll.
function reveal(link: HTMLAnchorElement | null) {
  link?.scrollIntoView?.({ block: "nearest", inline: "nearest" });
}

// The menu over the end of a session's line, as the pointer or the
// keyboard comes to it. It forks the session for whoever reads it, and for
// those who may act in the session ends it, or deletes what is kept of one
// that has ended. A session does not end or fork while a turn of it goes on.
function More({
  session,
  forking,
  onFork,
  onAsk,
}: {
  session: Session;
  forking: boolean;
  onFork: () => void;
  onAsk: (to: "end" | "delete") => void;
}) {
  const me = useMe();
  const acts = actsIn(me, session);
  return (
    <MoreMenu
      label="Session menu"
      className={styles.act}
      align="end"
      groups={[
        forkable(session)
          ? [
              {
                name: "Fork",
                glyph: Fork,
                key: "F",
                disabled: forking,
                run: onFork,
              },
            ]
          : [],
        !acts
          ? []
          : session.ended_at
            ? [
                {
                  name: "Delete",
                  glyph: Trash2,
                  key: "⌫",
                  danger: true,
                  run: () => onAsk("delete"),
                },
              ]
            : !session.last_turn || session.last_turn.ended_at
              ? [
                  {
                    name: "End session",
                    glyph: CircleStop,
                    key: "E",
                    run: () => onAsk("end"),
                  },
                ]
              : [],
      ]}
    />
  );
}

// The sessions in groups, in their order: those that wait for the person
// to answer, today's, yesterday's, and the rest.
function groups(sessions: Session[], me: Me): [string, Session[]][] {
  const named = new Map<string, Session[]>();
  for (const session of sessions) {
    const days = daysAgo(session.active_at);
    // A session of someone else waits for them.
    const name =
      stateOf(session, actsIn(me, session)) === "needs"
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
