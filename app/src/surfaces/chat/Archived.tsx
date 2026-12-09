import {
  useInfiniteQuery,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { Link, useParams } from "@tanstack/react-router";
import { Trash2 } from "lucide-react";
import { useState } from "react";
import type { Session } from "../../client/api.ts";
import { Panel } from "../../shell/Panel.tsx";
import { useApi, useMe } from "../../shell/queries.ts";
import { actsIn } from "../../shell/roles.ts";
import { useSettings } from "../../shell/settings.ts";
import { Confirm } from "../../ui/Confirm.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import { Mark } from "../../ui/Mark.tsx";
import { useSeen } from "../../ui/seen.ts";
import { Segmented } from "../../ui/Segmented.tsx";
import { agentsQuery } from "../agents/queries.ts";
import styles from "./Archived.module.css";
import { dropSession, sessionsQuery } from "./queries.ts";
import { dayAndTime } from "./when.ts";

const whose = [
  { value: "mine", name: "Mine" },
  { value: "all", name: "All" },
] as const;

// The sessions of the space that have ended, those that got a message last
// first: where callers sign in the person's own, or everyone's. Each opens
// to be read, and those who may act in one delete what is kept of it.
export function Archived() {
  const { space } = useParams({ from: "/window/s/$space/chat/archived" });
  const api = useApi();
  const me = useMe();
  const queryClient = useQueryClient();
  const signedIn = me.kind === "person";
  const [settings, change] = useSettings();
  const mine = signedIn && settings.sessions === "mine";
  const agents = useQuery(agentsQuery(api, space));
  const names = new Map(agents.data?.map((agent) => [agent.id, agent.name]));
  const sessions = useInfiniteQuery(
    sessionsQuery(api, space, mine, [], "ended"),
  );
  const listed = sessions.data?.pages.flatMap((page) => page.sessions) ?? [];
  const older = useSeen(() => {
    if (!sessions.isFetchingNextPage) void sessions.fetchNextPage();
  });
  // The session that the person is asked about before it is deleted.
  const [deleting, setDeleting] = useState<Session>();
  return (
    <Panel
      title="Archived"
      tools={
        signedIn && (
          <Segmented
            small
            label="Whose sessions"
            value={settings.sessions}
            choices={whose}
            onChange={(sessions) => change({ sessions })}
          />
        )
      }
    >
      {sessions.isPending ? (
        <p className={styles.none} role="status">
          Loading the sessions
        </p>
      ) : sessions.isError ? (
        <p className={styles.none}>
          Could not load the sessions.{" "}
          <button type="button" onClick={() => sessions.refetch()}>
            Try again
          </button>
        </p>
      ) : listed.length === 0 ? (
        <p className={styles.none}>No archived sessions</p>
      ) : (
        <ul className={styles.sessions}>
          {listed.map((session) => (
            <li key={session.id}>
              <Link
                to="/s/$space/chat/$session"
                params={{ space, session: session.id }}
              >
                <Mark name={names.get(session.agent_id) ?? "?"} />
                <span className={styles.what}>
                  <b>{session.title || "Untitled"}</b>
                  <span>
                    {about(session, names.get(session.agent_id), mine)}
                  </span>
                </span>
              </Link>
              {actsIn(me, session) && (
                <IconButton
                  label="Delete"
                  glyph={Trash2}
                  onClick={() => setDeleting(session)}
                />
              )}
            </li>
          ))}
        </ul>
      )}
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
        open={deleting !== undefined}
        onClose={() => setDeleting(undefined)}
        title={`Delete “${deleting?.title || "Untitled"}”?`}
        action="Delete"
        failed="Not deleted"
        onConfirm={async () => {
          if (!deleting) return;
          await api.deleteRecord(deleting.id);
          dropSession(queryClient, deleting.id);
        }}
      >
        Its messages and files are deleted, and cannot be read again.
      </Confirm>
    </Panel>
  );
}

// What a line says of a session under its title: its agent, when it
// ended and why if no one ended it, and whose it is among everyone's.
function about(session: Session, agent: string | undefined, mine: boolean) {
  return [
    agent,
    session.end_reason === "expired"
      ? `Expired ${dayAndTime(session.ended_at!)}`
      : `Ended ${dayAndTime(session.ended_at!)}`,
    !mine && session.owner?.name,
  ]
    .filter(Boolean)
    .join(" · ");
}
