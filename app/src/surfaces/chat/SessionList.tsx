import { Dialog } from "@base-ui/react/dialog";
import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { Link, useParams } from "@tanstack/react-router";
import { Archive, CircleStop, Trash2 } from "lucide-react";
import { useState } from "react";
import type { Session } from "../../client/api.ts";
import { useApi, useMe } from "../../shell/queries.ts";
import { actsIn, manages } from "../../shell/roles.ts";
import { useSettings } from "../../shell/settings.ts";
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
// those that have ended.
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
                <More session={session} onAsk={(to) => ask(session, to)} />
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

function More({
  session,
  onAsk,
}: {
  session: Session;
  onAsk: (to: "end" | "delete") => void;
}) {
  const me = useMe();
  if (!manages(me, session)) return null;
  if (
    !session.ended_at &&
    (session.waiting_turn_id ||
      (session.last_turn && !session.last_turn.ended_at))
  )
    return null;
  const archived = !!session.ended_at;
  return (
    <MoreMenu
      label="Session menu"
      className={styles.act}
      align="end"
      groups={[
        [
          {
            name: archived ? "Delete" : "End session",
            glyph: archived ? Trash2 : CircleStop,
            key: archived ? "⌫" : "E",
            danger: archived,
            run: () => onAsk(archived ? "delete" : "end"),
          },
        ],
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
