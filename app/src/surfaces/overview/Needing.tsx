import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import type { Approval, Session } from "../../client/api.ts";
import { useApi, useTalk } from "../../shell/queries.ts";
import { Icon } from "../../ui/Icon.tsx";
import { Inbox } from "lucide-react";
import { Ask } from "../chat/turn/Ask.tsx";
import { ago, sessionTitle } from "./counts.ts";
import styles from "./Overview.module.css";

// The sessions that wait for the person's answer, the one that waited
// longest first, each with what it asks. names has the names of the
// agents, by their IDs.
export function Needing({
  space,
  sessions,
  names,
}: {
  space: string;
  sessions: Session[];
  names: Map<string, string>;
}) {
  return (
    <section aria-label="Needs you" className={styles.needing}>
      <header className={styles.head}>
        <Icon glyph={Inbox} size={18} />
        <h2>Needs you</h2>
        <span>{sessions.length}</span>
      </header>
      <ul className={styles.needs}>
        {sessions.map((session) => (
          <Waits
            key={session.id}
            space={space}
            session={session}
            agent={names.get(session.agent_id) ?? ""}
          />
        ))}
      </ul>
    </section>
  );
}

// A session that waits for the person's answer: what its turn asks, with
// the answers to give here. It reads the session's newest turns for the
// one that waits.
function Waits({
  space,
  session,
  agent,
}: {
  space: string;
  session: Session;
  agent: string;
}) {
  const api = useApi();
  const talk = useTalk();
  const turns = useQuery({
    queryKey: ["waiting", session.id, session.last_turn?.id],
    queryFn: ({ signal }) => api.turns(session.id, undefined, signal),
  });
  const turn = turns.data?.find((other) => other.waiting);
  const request = turn?.items?.find(
    (item): item is Approval =>
      item.type === "approval" && item.outcome === undefined,
  );
  return (
    <li>
      <p>
        <b>{agent}</b>
        <Link
          to="/s/$space/chat/$session"
          params={{ space, session: session.id }}
        >
          {sessionTitle(session)}
        </Link>
        <span className={styles.time}>{ago(session.active_at)}</span>
      </p>
      {turns.isPending && <p>Loading request…</p>}
      {!turns.isPending && !request && (
        <p>
          {turns.isError && "Could not load the request."}
          <Link
            className={styles.respond}
            to="/s/$space/chat/$session"
            params={{ space, session: session.id }}
          >
            Open session to respond
          </Link>
        </p>
      )}
      {turn && request && (
        <Ask
          request={request}
          onAnswer={(option) =>
            talk.answer(
              session.agent_id,
              session.id,
              turn.id,
              request.id,
              option,
            )
          }
        />
      )}
    </li>
  );
}
