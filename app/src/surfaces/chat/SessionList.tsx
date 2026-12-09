import {
  useInfiniteQuery,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { Link, useNavigate, useParams } from "@tanstack/react-router";
import { Archive, Trash2 } from "lucide-react";
import { useState } from "react";
import type { Me, Session } from "../../client/api.ts";
import { useApi, useMe, useSpace } from "../../shell/queries.ts";
import { actsIn } from "../../shell/roles.ts";
import { useSettings } from "../../shell/settings.ts";
import { Confirm } from "../../ui/Confirm.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { Mark } from "../../ui/Mark.tsx";
import { useSeen } from "../../ui/seen.ts";
import { Segmented } from "../../ui/Segmented.tsx";
import { Tooltip } from "../../ui/Tooltip.tsx";
import { agentsQuery } from "../agents/queries.ts";
import { AgentFilter } from "./AgentFilter.tsx";
import { dropSession, keepSession, sessionsQuery } from "./queries.ts";
import styles from "./SessionList.module.css";
import { SessionState } from "./SessionState.tsx";
import { daysAgo } from "./when.ts";

const whose = [
  { value: "mine", name: "Mine" },
  { value: "all", name: "All" },
] as const;

// The sessions of the space in the sidebar that have not ended: those that
// wait for a person first, and then by the day of their newest message. It
// has the sessions of the agents that the person chose, or of all, and
// where callers sign in the person's own, or everyone's. The list turns to
// those that have ended. Those who may act in a session end it from its
// line, and delete what is kept of one that has ended.
export function SessionList() {
  const space = useSpace();
  if (!space) return null;
  return <Sessions space={space.name} />;
}

function Sessions({ space }: { space: string }) {
  const api = useApi();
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
  const ask = (session: Session, to: "end" | "delete") => {
    setAsked({ session, to });
    setAsking(true);
  };
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const shown = useParams({ strict: false }).session;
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
      {sessions.isSuccess && listed.length === 0 && (
        <p className={styles.note}>
          {archived ? "No archived sessions" : "No sessions"}
        </p>
      )}
      {groups(listed, me).map(([name, group]) => (
        <section key={name} aria-label={name}>
          <h2>{name}</h2>
          {group.map((session) => (
            <div key={session.id} className={styles.line}>
              <Link
                to="/s/$space/chat/$session"
                params={{ space, session: session.id }}
                className={styles.row}
                data-ended={session.ended_at ? "" : undefined}
              >
                <Mark small name={names.get(session.agent_id) ?? "?"} />
                <span className={styles.title}>
                  {session.title || "Untitled"}
                </span>
                <SessionState session={session} />
              </Link>
              {/* What ends a session, or deletes one that has ended, shows
                  as the pointer or the keyboard comes to its line. A
                  session does not end while a turn of it goes on. */}
              {actsIn(me, session) &&
                (session.ended_at ? (
                  <Tooltip label="Delete">
                    <button
                      type="button"
                      className={styles.act}
                      data-deletes=""
                      onClick={() => ask(session, "delete")}
                    >
                      <Icon glyph={Trash2} size={14} />
                    </button>
                  </Tooltip>
                ) : (
                  (!session.last_turn || session.last_turn.ended_at) && (
                    <Tooltip label="End session">
                      <button
                        type="button"
                        className={styles.act}
                        onClick={() => ask(session, "end")}
                      >
                        <Icon glyph={Archive} size={14} />
                      </button>
                    </Tooltip>
                  )
                ))}
            </div>
          ))}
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
      <Confirm
        open={asking}
        onClose={() => setAsking(false)}
        title={`${asked?.to === "end" ? "End" : "Delete"} “${asked?.session.title || "Untitled"}”?`}
        action={asked?.to === "end" ? "End session" : "Delete"}
        failed={asked?.to === "end" ? "Not ended" : "Not deleted"}
        onConfirm={async () => {
          if (!asked) return;
          const { session, to } = asked;
          if (to === "end") {
            keepSession(queryClient, space, me, await api.end(session.id));
            return;
          }
          await api.deleteRecord(session.id);
          // The window leaves the session before what was read of it goes.
          if (shown === session.id) {
            await navigate({ to: "/s/$space/chat/new", params: { space } });
          }
          dropSession(queryClient, session.id);
        }}
      >
        {asked?.to === "end"
          ? "Its sandbox is deleted, with everything in it."
          : "Its messages and files are deleted, and cannot be read again."}
      </Confirm>
    </div>
  );
}

// The sessions in groups, in their order: those that wait for the person
// to answer, today's, yesterday's, and the rest.
function groups(sessions: Session[], me: Me): [string, Session[]][] {
  const named = new Map<string, Session[]>();
  for (const session of sessions) {
    const days = daysAgo(session.active_at);
    // A session of someone else waits for them.
    const answers =
      me.kind === "anyone" || me.admin || session.owner?.subject === me.subject;
    const name =
      session.last_turn?.waiting && answers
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
