import { Dialog } from "@base-ui/react/dialog";
import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { Link, useParams } from "@tanstack/react-router";
import { Archive, CircleStop, Trash2 } from "lucide-react";
import { useState } from "react";
import type { Session } from "../../client/api.ts";
import { useApi, useMe } from "../../shell/queries.ts";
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
import { listedSessions, sessionsQuery, useResponseCount } from "./queries.ts";
import { SessionFinder, type SessionSearch } from "./SessionFinder.tsx";
import styles from "./SessionList.module.css";
import { SessionState } from "./SessionState.tsx";

const preview = 5;

const whose = [
  { value: "mine", name: "Mine" },
  { value: "all", name: "All" },
] as const;

// Both entry points share one search dialog for this space.
export function SessionList({
  space,
  collapsed,
}: {
  space: string;
  collapsed: boolean;
}) {
  const [finder] = useState(() => Dialog.createHandle<SessionSearch>());
  return (
    <>
      <SessionFinder handle={finder} space={space} collapsed={collapsed} />
      {!collapsed && <Sessions space={space} finder={finder} />}
    </>
  );
}

// The sessions of the space in the sidebar that have not ended: those that
// wait for a person first, and then by the day of their newest message. It
// has the sessions of the agents that the person chose, or of all, and
// where callers sign in the person's own, or everyone's. The list turns to
// those that have ended. A menu on a session's line forks the session, and
// ends it, or deletes what is kept of one that has ended. A fork is on the
// list while the server makes it.
function Sessions({
  space,
  finder,
}: {
  space: string;
  finder: Dialog.Handle<SessionSearch>;
}) {
  const api = useApi();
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
  const requests = useInfiniteQuery({
    ...sessionsQuery(api, space, mine, chosen, "open", { needsResponse: true }),
    enabled: !archived,
  });
  const waiting = archived ? [] : listedSessions(requests.data);
  const listed = listedSessions(sessions.data);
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
  const position = waiting.findIndex((s) => s.id === current);
  const grouped = groups(listed, waiting, position);
  const counted = useResponseCount(
    api,
    space,
    mine,
    chosen,
    waiting.length,
    !archived && requests.hasNextPage,
  );
  const total = requests.isError
    ? undefined
    : requests.hasNextPage
      ? counted
      : waiting.length;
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
      {!archived && requests.isError && (
        <p className={styles.note}>
          Could not load requests.{" "}
          <button
            type="button"
            onClick={() =>
              requests.isFetchNextPageError
                ? requests.fetchNextPage()
                : requests.refetch()
            }
          >
            Try again
          </button>
        </p>
      )}
      {sessions.isSuccess &&
        listed.length === 0 &&
        coming.length === 0 &&
        (archived || (requests.isSuccess && !waiting.length)) && (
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
                {total !== undefined && (
                  <span className={styles.total}>{total}</span>
                )}
                {waiting.length > group.length && (
                  <Dialog.Trigger
                    handle={finder}
                    payload={{ filter: "needs", agents: chosen }}
                    className={styles.moreRequests}
                    title="Find all sessions that need your response"
                  >
                    {total === undefined
                      ? "View all"
                      : `+${total - group.length} more`}
                  </Dialog.Trigger>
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
            : !session.waiting_turn_id &&
                (!session.last_turn || session.last_turn.ended_at)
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
function groups(
  sessions: Session[],
  waiting: Session[],
  position: number,
): [string, Session[]][] {
  const named = new Map<string, Session[]>();
  const pinned = new Set(waiting.map(({ id }) => id));
  if (waiting.length) {
    const visible = waiting.slice(0, preview);
    if (position >= preview) visible[preview - 1] = waiting[position]!;
    named.set("Needs you", visible);
  }
  for (const session of sessions) {
    if (pinned.has(session.id)) continue;
    const days = daysAgo(session.active_at);
    const name = days <= 0 ? "Today" : days === 1 ? "Yesterday" : "Earlier";
    const group = named.get(name);
    if (group) group.push(session);
    else named.set(name, [session]);
  }
  return ["Needs you", "Today", "Yesterday", "Earlier"].flatMap((name) =>
    named.has(name) ? [[name, named.get(name)!] as [string, Session[]]] : [],
  );
}
