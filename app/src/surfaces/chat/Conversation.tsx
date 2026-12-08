import {
  useSuspenseInfiniteQuery,
  useSuspenseQuery,
} from "@tanstack/react-query";
import { type ErrorComponentProps, useParams } from "@tanstack/react-router";
import { useLayoutEffect, useRef } from "react";
import { Notice } from "../../shell/Notice.tsx";
import { Failure } from "../../shell/notices.tsx";
import { useApi, useMe } from "../../shell/queries.ts";
import { Mark } from "../../ui/Mark.tsx";
import sheet from "../../ui/sheet.module.css";
import { agentsQuery } from "../agents/queries.ts";
import styles from "./Conversation.module.css";
import { sessionQuery, turnsQuery } from "./queries.ts";
import { TurnView } from "./TurnView.tsx";

// A session: its agent and its title, over what was said in it, the oldest
// turn first. It opens at its newest turn, and reads earlier ones a page
// at a time.
export function Conversation() {
  const { space, session: id } = useParams({
    from: "/window/s/$space/chat/$session",
  });
  const api = useApi();
  const me = useMe();
  const session = useSuspenseQuery(sessionQuery(api, id)).data;
  const agents = useSuspenseQuery(agentsQuery(api, space)).data;
  const agent = agents.find((other) => other.id === session.agent_id);
  const turns = useSuspenseInfiniteQuery(turnsQuery(api, id));
  const told = turns.data.pages.flat().toReversed();

  // Reading earlier turns keeps what the person was reading where it was:
  // as far from the end as before.
  const thread = useRef<HTMLDivElement>(null);
  const fromEnd = useRef<number | null>(null);
  const earlier = () => {
    const scrolled = thread.current!;
    fromEnd.current = scrolled.scrollHeight - scrolled.scrollTop;
    void turns.fetchNextPage();
  };
  useLayoutEffect(() => {
    const scrolled = thread.current!;
    scrolled.scrollTop = scrolled.scrollHeight - (fromEnd.current ?? 0);
    fromEnd.current = null;
  }, [id, told.length]);

  return (
    <section
      className={`${sheet.sheet} ${styles.conversation}`}
      aria-label={session.title || "Untitled"}
    >
      <header className={styles.head}>
        <Mark small name={agent?.name ?? "?"} />
        <span className={styles.agent}>{agent?.name}</span>
        <span className={styles.slash}>/</span>
        <h1>{session.title || "Untitled"}</h1>
        {session.ended_at && <span className={styles.ended}>Ended</span>}
      </header>
      <div className={styles.thread} ref={thread}>
        <div className={styles.column}>
          {turns.hasNextPage && (
            <button
              type="button"
              className={styles.earlier}
              disabled={turns.isFetchingNextPage}
              onClick={earlier}
            >
              Earlier turns
            </button>
          )}
          {told.map((turn) => (
            <TurnView
              key={turn.id}
              turn={turn}
              mine={!turn.sender || turn.sender.subject === me.subject}
            />
          ))}
        </div>
      </div>
    </section>
  );
}

export function NoSuchSession() {
  return (
    <Notice title="No such session">
      <p>It does not exist, or it is not of this space.</p>
    </Notice>
  );
}

export function NoSessions() {
  return <Notice title="No sessions" />;
}

export function ConversationFailed({ error }: ErrorComponentProps) {
  return <Failure title="Could not load the session" error={error} />;
}
