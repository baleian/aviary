import { Link } from "@tanstack/react-router";
import { type ReactNode, useEffect, useState } from "react";
import type { Session } from "../../client/api.ts";
import { useTalk } from "../../shell/queries.ts";
import { looks } from "../../ui/looks.ts";
import { useWorkActions } from "../chat/background.ts";
import { Ask } from "../chat/turn/Ask.tsx";
import { Asking } from "../chat/turn/Asking.tsx";
import styles from "./Request.module.css";
import { useRequest } from "./useRequest.ts";

// What a session waits for, with the answers that it takes.
export function Request({
  space,
  session,
}: {
  space: string;
  session: Session;
}) {
  const talk = useTalk();
  const { answer } = useWorkActions(session.id);
  const { isPending, isError, turn, request, tooLong, approval, work } =
    useRequest(session);
  if (isPending) return <p className={styles.wait}>Loading request…</p>;
  if (!request && !approval) {
    return (
      <p className={styles.wait}>
        {isError
          ? "Could not load the request."
          : tooLong
            ? "The request is too long to show here."
            : "It asks with a form in the conversation."}
        <Link
          to="/s/$space/chat/$session"
          params={{ space, session: session.id }}
          {...looks(undefined, true)}
        >
          Answer there
        </Link>
      </p>
    );
  }
  return (
    <Settling>
      {turn && request && (
        <Ask
          key={`${turn.id}:${request.id}`}
          card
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
      {approval && (
        <Asking
          key={approval.id}
          approval={approval}
          work={work}
          card
          onAnswer={answer}
        />
      )}
    </Settling>
  );
}

// Takes no press for a moment: it may have come to where the person just
// pressed to answer another.
function Settling({ children }: { children: ReactNode }) {
  const [settled, settle] = useState(false);
  useEffect(() => {
    const soon = setTimeout(() => settle(true), 500);
    return () => clearTimeout(soon);
  }, []);
  return (
    <div className={styles.asks} inert={!settled}>
      {children}
    </div>
  );
}
