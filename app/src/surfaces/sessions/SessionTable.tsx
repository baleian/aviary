import { Link } from "@tanstack/react-router";
import type { ReactNode } from "react";
import { busy, fresh, type Session } from "../../client/api.ts";
import { useMe } from "../../shell/queries.ts";
import { actsIn, manages } from "../../shell/roles.ts";
import { Avatar } from "../../ui/Avatar.tsx";
import { Mark } from "../../ui/Mark.tsx";
import { Select } from "../../ui/Select.tsx";
import { type Column, Table } from "../../ui/Table.tsx";
import table from "../../ui/Table.module.css";
import { amount, dayAndTime } from "../../ui/when.ts";
import { CalledMark } from "../chat/Caller.tsx";
import { SessionMenu } from "../chat/SessionMenu.tsx";
import { StatusLabel } from "../chat/SessionState.tsx";
import { ago, asks, sessionTitle, stateOf } from "../overview/counts.ts";
import type { Picking } from "./picking.ts";
import type { TableOrder } from "./search.ts";
import styles from "./SessionTable.module.css";

const orders = [
  { value: "active", name: "Last active" },
  { value: "inactive", name: "Longest inactive" },
  { value: "tokens", name: "Most tokens" },
] as const;

// Sessions in a table, each of an agent that names names. Those of one
// agent, without names, do not tell it, and where callers do not sign in
// none has an owner. They are in the order of their last activity unless
// order says otherwise. onAsk asks before one ends or is deleted. While the
// person picks some with picking, a row picks its session in place of
// leading to it. children come under them, such as what reads more.
export function SessionTable({
  space,
  sessions,
  names,
  order,
  onOrder,
  onAsk,
  picking,
  children,
}: {
  space: string;
  sessions: Session[];
  names?: Map<string, string>;
  order?: TableOrder;
  onOrder: (order: TableOrder | undefined) => void;
  onAsk: (session: Session, to: "end" | "delete") => void;
  picking?: Picking;
  children?: ReactNode;
}) {
  const anyone = useMe().kind === "anyone";
  const by = order ?? "active";
  const change = (to: typeof by = "active") =>
    onOrder(to === "active" ? undefined : to);
  // In a narrow table one column of the two is left, with both orders.
  const menu = (
    <Select quiet label="Order" value={by} choices={orders} onChange={change} />
  );
  const columns: Column<typeof by>[] = [
    { name: "Session" },
    { name: "Agent" },
    { name: "Owner" },
    { name: "Status" },
    { name: "Turns", number: true },
    { name: "Tokens", number: true, order: "tokens", menu },
    { name: "Opened", number: true },
    {
      name: "Last active",
      number: true,
      order: "active",
      reversed: "inactive",
      menu,
    },
    { name: "" },
  ];
  return (
    <div
      className={styles.room}
      data-anyone={anyone || undefined}
      data-order={by}
    >
      <Table
        label="Sessions"
        columns={columns}
        order={by}
        onOrder={change}
        className={`${styles.sessions} ${names ? "" : styles.ofOne}`}
      >
        {sessions.map((session) => (
          <Line
            key={session.id}
            space={space}
            session={session}
            agent={names?.get(session.agent_id) ?? "Unknown agent"}
            onAsk={(to) => onAsk(session, to)}
            picking={picking}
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
  picking,
}: {
  space: string;
  session: Session;
  agent: string;
  onAsk: (to: "end" | "delete") => void;
  picking?: Picking;
}) {
  const me = useMe();
  const { owner, last_turn: turn } = session;
  const tokens = fresh(session.usage);
  const came = picking?.came.get(session.id);
  const failure =
    turn?.state === "failed" && !session.ended_at
      ? (turn.failure?.message ?? turn.failure?.reason)
      : undefined;
  const state = stateOf(session, actsIn(me, session));
  const asked = asks(session);
  const not = came instanceof Error && `Not ended: ${came.message}`;
  const said = not || asked || failure;
  const who = owner && (owner.name ?? owner.subject);
  const untitled = !session.title?.trim() || undefined;
  const title = (
    <>
      {session.parent_session && <CalledMark className={styles.called} />}
      {sessionTitle(session)}
    </>
  );
  return (
    <div role="row" className={table.row}>
      <span role="cell" className={styles.what}>
        {picking ? (
          <label
            className={`${table.link} ${styles.pick}`}
            data-untitled={untitled}
            title={
              !manages(me, session)
                ? "Only its owner or an administrator can end it"
                : busy(session)
                  ? "A turn is in progress"
                  : undefined
            }
          >
            <input
              type="checkbox"
              checked={picking.has(session)}
              disabled={!picking.can(session)}
              onChange={() => picking.toggle(session)}
            />
            <span>{title}</span>
          </label>
        ) : (
          <Link
            to="/s/$space/chat/$session"
            params={{ space, session: session.id }}
            className={table.link}
            data-untitled={untitled}
          >
            {title}
          </Link>
        )}
        {said && (
          <small
            title={said}
            data-state={!not && asked ? state : "failed"}
            data-whole={!!not || undefined}
          >
            {said}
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
        {came === "ending" ? (
          <StatusLabel state="running" label="Ending" />
        ) : (
          <StatusLabel state={came === "ended" ? "ended" : state} />
        )}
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
        {!picking && (
          <SessionMenu
            space={space}
            session={session}
            onAsk={onAsk}
            className={styles.menu}
          />
        )}
      </span>
    </div>
  );
}
