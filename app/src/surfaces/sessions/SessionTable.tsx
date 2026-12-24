import { Link } from "@tanstack/react-router";
import { CornerDownRight } from "lucide-react";
import type { ReactNode } from "react";
import { fresh, type Session } from "../../client/api.ts";
import { useMe } from "../../shell/queries.ts";
import { actsIn } from "../../shell/roles.ts";
import { Avatar } from "../../ui/Avatar.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { Mark } from "../../ui/Mark.tsx";
import { type Column, Table } from "../../ui/Table.tsx";
import table from "../../ui/Table.module.css";
import { amount, dayAndTime } from "../../ui/when.ts";
import { SessionMenu } from "../chat/SessionMenu.tsx";
import { StatusLabel } from "../chat/SessionState.tsx";
import { ago, asks, sessionTitle, stateOf } from "../overview/counts.ts";
import styles from "./SessionTable.module.css";

const columns: Column<never>[] = [
  { name: "Session" },
  { name: "Agent" },
  { name: "Owner" },
  { name: "Status" },
  { name: "Turns", number: true },
  { name: "Tokens", number: true },
  { name: "Opened", number: true },
  { name: "Last active", number: true },
  { name: "" },
];

// Sessions in a table, each of an agent that names names. Those of one
// agent, without names, do not tell it, and where callers do not sign in
// none has an owner. onAsk asks before one ends or is deleted. children
// come under them, such as what reads more.
export function SessionTable({
  space,
  sessions,
  names,
  onAsk,
  children,
}: {
  space: string;
  sessions: Session[];
  names?: Map<string, string>;
  onAsk: (session: Session, to: "end" | "delete") => void;
  children?: ReactNode;
}) {
  const anyone = useMe().kind === "anyone";
  return (
    <div className={styles.room} data-anyone={anyone || undefined}>
      <Table
        label="Sessions"
        columns={columns}
        className={`${styles.sessions} ${names ? "" : styles.ofOne}`}
      >
        {sessions.map((session) => (
          <Line
            key={session.id}
            space={space}
            session={session}
            agent={names?.get(session.agent_id) ?? "Unknown agent"}
            onAsk={(to) => onAsk(session, to)}
          />
        ))}
        {children}
      </Table>
    </div>
  );
}

function Line({
  space,
  session,
  agent,
  onAsk,
}: {
  space: string;
  session: Session;
  agent: string;
  onAsk: (to: "end" | "delete") => void;
}) {
  const me = useMe();
  const { owner, usage, last_turn: turn } = session;
  const tokens =
    fresh(usage) ??
    (usage && (usage.input_tokens ?? 0) + (usage.output_tokens ?? 0));
  const failure =
    turn?.state === "failed" && !session.ended_at
      ? (turn.failure?.message ?? turn.failure?.reason)
      : undefined;
  const state = stateOf(session, actsIn(me, session));
  const asked = asks(session);
  const who = owner && (owner.name ?? owner.subject);
  return (
    <div role="row" className={table.row}>
      <span role="cell" className={styles.what}>
        <Link
          to="/s/$space/chat/$session"
          params={{ space, session: session.id }}
          className={table.link}
          data-untitled={!session.title?.trim() || undefined}
        >
          {session.parent_session && (
            <span
              role="img"
              aria-label="Called by an agent"
              title="Called by an agent"
              className={styles.called}
            >
              <Icon glyph={CornerDownRight} size={13} />
            </span>
          )}
          {sessionTitle(session)}
        </Link>
        {(asked || failure) && (
          <small title={asked || failure} data-state={asked ? state : "failed"}>
            {asked || failure}
          </small>
        )}
      </span>
      <span role="cell" className={table.name}>
        <Mark name={agent} />
        <span className={table.cell}>{agent}</span>
      </span>
      <span role="cell" className={table.name} title={who}>
        {who ? (
          <>
            <Avatar name={who} />
            <span className={table.cell}>{who}</span>
          </>
        ) : (
          <span className={table.number} data-none>
            —
          </span>
        )}
      </span>
      <span role="cell">
        <StatusLabel state={state} />
      </span>
      <span role="cell" className={table.number}>
        {turn?.seq.toLocaleString("en-US") ?? "—"}
      </span>
      <span
        role="cell"
        className={table.number}
        data-none={tokens === undefined || undefined}
        title={tokens?.toLocaleString("en-US")}
      >
        {tokens === undefined ? "—" : amount(tokens)}
      </span>
      <time
        role="cell"
        className={table.number}
        dateTime={session.created_at}
        title={dayAndTime(session.created_at)}
      >
        {ago(session.created_at)}
      </time>
      <time
        role="cell"
        className={table.number}
        dateTime={session.active_at}
        title={dayAndTime(session.active_at)}
      >
        {ago(session.active_at)}
      </time>
      <span role="cell" className={styles.end}>
        <SessionMenu
          space={space}
          session={session}
          onAsk={onAsk}
          className={styles.menu}
        />
      </span>
    </div>
  );
}
