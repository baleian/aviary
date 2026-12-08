import {
  useSuspenseInfiniteQuery,
  useSuspenseQuery,
} from "@tanstack/react-query";
import { type ErrorComponentProps, useParams } from "@tanstack/react-router";
import { useLayoutEffect, useRef, useSyncExternalStore } from "react";
import { Notice } from "../../shell/Notice.tsx";
import { Failure } from "../../shell/notices.tsx";
import { useApi, useMe, useTalk } from "../../shell/queries.ts";
import { Mark } from "../../ui/Mark.tsx";
import sheet from "../../ui/sheet.module.css";
import { agentsQuery } from "../agents/queries.ts";
import { Composer } from "./Composer.tsx";
import styles from "./Conversation.module.css";
import { sessionQuery, turnsQuery } from "./queries.ts";
import { TurnView } from "./TurnView.tsx";

// A session: its agent and its title, over what was said in it, the oldest
// turn first, and under that where the person writes to the agent. It opens
// at its newest turn, and reads earlier ones a page at a time.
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
  // What the server has of the turns, and in its place what their streams
  // tell of those that this window follows.
  const talk = useTalk();
  const followed = useSyncExternalStore(talk.subscribe, () => talk.turns(id));
  const read = turns.data.pages.flat().toReversed();
  const told = [
    ...read.map(
      (turn) => followed.find((other) => other.id === turn.id) ?? turn,
    ),
    ...followed.filter((turn) => !read.some((other) => other.id === turn.id)),
  ];

  // The thread stays at its end while the person is there, as more is
  // said, and where they are once they have gone up. Reading earlier turns
  // keeps what they were reading where it was: as far from the end.
  const thread = useRef<HTMLDivElement>(null);
  const atEnd = useRef(true);
  const fromEnd = useRef<number | null>(null);
  const earlier = () => {
    const scrolled = thread.current!;
    fromEnd.current = scrolled.scrollHeight - scrolled.scrollTop;
    void turns.fetchNextPage();
  };
  useLayoutEffect(() => {
    atEnd.current = true;
  }, [id]);
  useLayoutEffect(() => {
    const scrolled = thread.current!;
    if (fromEnd.current !== null) {
      scrolled.scrollTop = scrolled.scrollHeight - fromEnd.current;
      fromEnd.current = null;
    } else if (atEnd.current) {
      scrolled.scrollTop = scrolled.scrollHeight;
    }
  });

  // Where callers sign in, the session's owner and administrators send to
  // it. No one sends to a session that has ended.
  const mine =
    me.kind === "anyone" || me.admin || session.owner?.subject === me.subject;
  const running = told.find((turn) => turn.state === "running");
  const stop = (turn: string) => void talk.stop(session.agent_id, id, turn);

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
      <div
        className={styles.thread}
        ref={thread}
        onScroll={({ currentTarget: scrolled }) => {
          atEnd.current =
            scrolled.scrollHeight - scrolled.scrollTop - scrolled.clientHeight <
            40;
        }}
      >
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
              onCancel={mine ? () => stop(turn.id) : undefined}
            />
          ))}
        </div>
      </div>
      {mine && !session.ended_at && (
        <Composer
          agent={agent?.name ?? "the agent"}
          running={running !== undefined}
          onSend={(text) => {
            atEnd.current = true;
            return talk.send(session.agent_id, id, text);
          }}
          onStop={() => running && stop(running.id)}
        />
      )}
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
