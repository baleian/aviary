import { Link } from "@tanstack/react-router";
import { ChevronRight } from "lucide-react";
import { type ReactNode, useState } from "react";
import type { Session } from "../../client/api.ts";
import { Icon } from "../../ui/Icon.tsx";
import { Mark } from "../../ui/Mark.tsx";
import { useSeen } from "../../ui/seen.ts";
import { dayAndTime } from "../../ui/when.ts";
import { SessionMenu } from "../chat/SessionMenu.tsx";
import { inShort } from "../chat/turn/tool.ts";
import { ago, asks, sessionTitle, since } from "../overview/counts.ts";
import { Request } from "../overview/Request.tsx";
import { useRequest } from "../overview/useRequest.ts";
import styles from "./Queue.module.css";

// The sessions that wait for the person, to answer one after another, the
// longest waiting first: one is open with what it asks, and the others are a
// line each that tells it in short. The one after it opens as it is
// answered. children come under them, such as what reads more.
export function Queue({
  space,
  sessions,
  names,
  onAsk,
  children,
}: {
  space: string;
  sessions: Session[];
  names: Map<string, string>;
  onAsk: (session: Session, to: "end" | "delete") => void;
  children?: ReactNode;
}) {
  const [open, setOpen] = useState({ id: sessions[0]!.id, at: 0 });
  // Where the open one is now, or was before it was answered.
  const at = sessions.findIndex(({ id }) => id === open.id);
  if (at !== open.at) {
    const next = at < 0 ? Math.min(open.at, sessions.length - 1) : at;
    setOpen({ id: sessions[next]!.id, at: next });
  }
  return (
    <div className={styles.room}>
      <ul className={styles.queue} aria-label="Sessions">
        {sessions.map((session, at) => (
          <Waits
            key={session.id}
            space={space}
            session={session}
            agent={names.get(session.agent_id) ?? "Unknown agent"}
            open={session.id === open.id}
            next={at === open.at + 1}
            onOpen={() => setOpen({ id: session.id, at })}
            onAsk={(to) => onAsk(session, to)}
          />
        ))}
      </ul>
      {children}
    </div>
  );
}

// next tells that it opens once the open one is answered.
function Waits({
  space,
  session,
  agent,
  open,
  next,
  onOpen,
  onAsk,
}: {
  space: string;
  session: Session;
  agent: string;
  open: boolean;
  next: boolean;
  onOpen: () => void;
  onAsk: (to: "end" | "delete") => void;
}) {
  // The request is read where it is to be answered, and as its line comes into
  // view if the session does not tell what it asks.
  const [seen, see] = useState(false);
  const line = useSeen(() => see(true));
  const told = asks(session);
  const { call } = useRequest(session, open || next || (seen && !told));
  const title = sessionTitle(session);
  return (
    <li ref={line} data-open={open || undefined}>
      <div className={styles.line}>
        <Mark name={agent} />
        {open ? (
          <Link
            to="/s/$space/chat/$session"
            params={{ space, session: session.id }}
            className={styles.title}
          >
            {title}
          </Link>
        ) : (
          <button type="button" className={styles.title} onClick={onOpen}>
            {title}
          </button>
        )}
        <span className={styles.agent}>{agent}</span>
        <span className={styles.asks}>
          {!open && (told ?? (call && inShort(call)))}
        </span>
        <time
          dateTime={since(session)}
          title={`Waiting since ${dayAndTime(since(session))}`}
        >
          {ago(since(session))}
        </time>
        {!open && <Icon glyph={ChevronRight} size={14} />}
      </div>
      {open && (
        <div className={styles.request}>
          <Request space={space} session={session} />
        </div>
      )}
      <span className={styles.end}>
        <SessionMenu
          space={space}
          session={session}
          onAsk={onAsk}
          className={styles.menu}
        />
      </span>
    </li>
  );
}
