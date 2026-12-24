import { Link } from "@tanstack/react-router";
import { useState } from "react";
import type { Session } from "../../client/api.ts";
import { Mark } from "../../ui/Mark.tsx";
import { dayAndTime } from "../../ui/when.ts";
import { ago, sessionTitle, since } from "./counts.ts";
import styles from "./Overview.module.css";
import { Request } from "./Request.tsx";

// The rest of the overview stays in view under so many.
const room = 2;

// What waits for the person: a few to answer here, the longest waiting
// first, and the way to the list of all.
export function Needing({
  space,
  sessions,
  names,
  count,
}: {
  space: string;
  sessions: Session[];
  names: Map<string, string>;
  count?: number;
}) {
  const shown = useKept(sessions);
  return (
    <section aria-label="Needs you">
      <header className={styles.head}>
        <h2>Needs you</h2>
        {count !== undefined && <span>{count}</span>}
        {(count ?? sessions.length) > shown.length && (
          <Link
            to="/s/$space/sessions"
            params={{ space }}
            search={{ view: "needs" }}
          >
            View all
          </Link>
        )}
      </header>
      <ul className={styles.needs}>
        {shown.map((session, at) => {
          const agent = names.get(session.agent_id) ?? "Unknown agent";
          return (
            // One that moves takes no press for a moment, like a new one.
            <li key={`${at} ${session.id}`}>
              <div className={styles.of}>
                <Mark name={agent} size={18} />
                <span>
                  <Link
                    to="/s/$space/chat/$session"
                    params={{ space, session: session.id }}
                  >
                    {sessionTitle(session)}
                  </Link>
                  <small>{agent}</small>
                </span>
                <time
                  className={styles.time}
                  dateTime={since(session)}
                  title={`Waiting since ${dayAndTime(since(session))}`}
                >
                  {ago(since(session))}
                </time>
              </div>
              <Request space={space} session={session} />
            </li>
          );
        })}
      </ul>
    </section>
  );
}

// The first of the sessions, each in its place until it waits no longer:
// one that begins to wait does not move what the person is about to
// answer. Another takes the place of one that is gone.
function useKept(sessions: Session[]): Session[] {
  const [kept, keep] = useState<string[]>([]);
  const waiting = new Map(sessions.map((session) => [session.id, session]));
  const others = [...waiting.keys()].filter((id) => !kept.includes(id));
  const ids = Array.from({ length: room }, (_, at) => {
    const id = kept[at];
    return id !== undefined && waiting.has(id) ? id : others.shift();
  }).filter((id) => id !== undefined);
  if (ids.join() !== kept.join()) keep(ids);
  return ids.map((id) => waiting.get(id)!);
}
