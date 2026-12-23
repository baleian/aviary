import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { type Approval, type Session, waitingTurn } from "../../client/api.ts";
import { unanswered } from "../../client/turn.ts";
import { useApi, useTalk } from "../../shell/queries.ts";
import { Icon } from "../../ui/Icon.tsx";
import { Inbox } from "lucide-react";
import { approvalsQuery, useWorkActions } from "../chat/background.ts";
import { requestQuery } from "../chat/queries.ts";
import { Ask } from "../chat/turn/Ask.tsx";
import { Asking } from "../chat/turn/Asking.tsx";
import { ago, sessionTitle } from "./counts.ts";
import styles from "./Overview.module.css";

// Fetch details for a few requests at a time, in the order of the inbox.
const batch = 5;
export function Needing({
  space,
  sessions,
  names,
  count,
  more,
  fetching,
}: {
  space: string;
  sessions: Session[];
  names: Map<string, string>;
  count?: number;
  more?: () => Promise<{ isError: boolean }>;
  fetching: boolean;
}) {
  const [visible, show] = useState(batch);
  const further = visible >= sessions.length;
  const next = async () => {
    if (further && more && (await more()).isError) return;
    show((n) => n + batch);
  };
  return (
    <section aria-label="Needs you" className={styles.needing}>
      <header className={styles.head}>
        <Icon glyph={Inbox} size={18} />
        <h2>Needs you</h2>
        {count !== undefined && <span>{count}</span>}
      </header>
      <ul className={styles.needs}>
        {sessions.slice(0, visible).map((session) => (
          <Waits
            key={session.id}
            space={space}
            session={session}
            agent={names.get(session.agent_id) ?? "Unknown agent"}
          />
        ))}
        {(!further || more) && (
          <li>
            <button
              type="button"
              className={styles.moreRequests}
              disabled={further && fetching}
              onClick={next}
            >
              {further && fetching ? "Loading…" : "Show more requests"}
            </button>
          </li>
        )}
      </ul>
    </section>
  );
}

// Read exactly the waiting task, regardless of how many messages followed it,
// or what the session's work asks beside its turns.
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
  const inTurn = waitingTurn(session) !== undefined;
  const task = useQuery({ ...requestQuery(api, session), enabled: inTurn });
  const beside = useQuery({
    ...approvalsQuery(api, session.id),
    enabled: !inTurn,
  });
  const { answer } = useWorkActions(session.id);
  const { isPending, isError } = inTurn ? task : beside;
  const turn = task.data;
  const approval = beside.data?.approvals.find((one) => !one.option_id);
  const request = turn?.items?.find(
    (item, index): item is Approval =>
      unanswered(item) && !turn.excerpts?.some((ref) => ref.item === index + 1),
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
      {isPending && <p>Loading request…</p>}
      {!isPending && !request && !approval && (
        <p>
          {isError && "Could not load the request."}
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
          work={beside.data?.work.find((one) => one.id === approval.work_id)}
          card
          onAnswer={answer}
        />
      )}
    </li>
  );
}
