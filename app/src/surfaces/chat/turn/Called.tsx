import { useQuery } from "@tanstack/react-query";
import { Link, useParams } from "@tanstack/react-router";
import { ArrowUpRight, Bot, ChevronRight } from "lucide-react";
import { type ReactNode, useState } from "react";
import type { Call, Work } from "../../../client/api.ts";
import { useApi, useMe } from "../../../shell/queries.ts";
import { actsIn } from "../../../shell/roles.ts";
import { Dot } from "../../../ui/Dot.tsx";
import { Icon } from "../../../ui/Icon.tsx";
import { Mark } from "../../../ui/Mark.tsx";
import { useNow } from "../../../ui/now.ts";
import { lasted } from "../../../ui/when.ts";
import { agentQuery, agentsQuery } from "../../agents/queries.ts";
import { nameOf, unsure } from "../background.ts";
import { askedQuery, stateOfCall } from "../called.ts";
import styles from "./Called.module.css";

// How many show before the list folds into a line.
const few = 5;

const none: never[] = [];

// Agents that a turn gave work to, and how each is. A subagent of the harness
// opens what it did beside the conversation, once its work is read. Another
// agent works in a session of its own, which its line goes to.
export function Called({
  subagents,
  calls = none,
  onWork,
}: {
  subagents: readonly (Work | undefined)[];
  calls?: readonly Call[];
  onWork: (work: string) => void;
}) {
  const me = useMe();
  const [open, setOpen] = useState(false);
  const count = subagents.length + calls.length;
  const lines = (
    <ul className={styles.called} aria-label="Agents called">
      {calls.map((call) => (
        <li key={call.session.id}>
          <Asked call={call} />
        </li>
      ))}
      {subagents.map((work, index) => (
        <li key={work?.id ?? index}>
          <Subagent work={work} onOpen={onWork} />
        </li>
      ))}
    </ul>
  );
  if (count <= few) return lines;
  const states = calls.map((call) =>
    stateOfCall(call, actsIn(me, call.session)),
  );
  const going = subagents.filter((work) => work && !work.ended_at);
  const asking = going.filter((work) => work?.state === "waiting").length;
  const waiting = states.filter((state) => state === "needs").length + asking;
  const running =
    states.filter((state) => state === "running").length +
    going.length -
    asking;
  return (
    <details
      className={styles.many}
      onToggle={(event) => setOpen(event.currentTarget.open)}
    >
      <summary>
        <Icon glyph={Bot} size={15} />
        <span>{count} agents</span>
        {running > 0 && (
          <span className={styles.state}>
            <Dot state="running" silent />
            {running} running
          </span>
        )}
        {waiting > 0 && <Waits>{waiting} need input</Waits>}
        <Icon glyph={ChevronRight} size={14} />
      </summary>
      {open && lines}
    </details>
  );
}

function Subagent({
  work,
  onOpen,
}: {
  work?: Work;
  onOpen: (work: string) => void;
}) {
  const glyph = (
    <span className={styles.glyph}>
      <Icon glyph={Bot} size={15} />
    </span>
  );
  if (!work) {
    return (
      <div className={styles.line}>
        {glyph}
        <span className={styles.what}>Subagent</span>
      </div>
    );
  }
  return (
    <button
      type="button"
      className={styles.line}
      onClick={() => onOpen(work.id)}
    >
      {glyph}
      <b>{nameOf(work)}</b>
      <span className={styles.what}>
        {work.title?.trim() ? work.description : undefined}
      </span>
      {!work.ended_at ? (
        work.state === "waiting" ? (
          <Waits>Needs input</Waits>
        ) : (
          <Going from={work.started_at} />
        )
      ) : (
        <span className={styles.state}>
          {work.state === "unknown"
            ? unsure(work)
            : work.stop_reason === "cancelled"
              ? "Stopped"
              : lasted(work.started_at, work.ended_at)}
        </span>
      )}
      <Icon glyph={ChevronRight} size={14} />
    </button>
  );
}

function Asked({ call }: { call: Call }) {
  const { space } = useParams({ from: "/window/s/$space/chat/$session" });
  const api = useApi();
  const me = useMe();
  const { turn, session } = call;
  const agents = useQuery(agentsQuery(api, space)).data;
  const here = agents?.find((agent) => agent.id === session.agent_id);
  const elsewhere = useQuery({
    ...agentQuery(api, session.agent_id),
    enabled: !!agents && !here,
  }).data?.value;
  const agent = here ?? elsewhere;
  const name = agent?.name ?? "Unknown agent";
  const asked = useQuery(askedQuery(api, session.id, turn.id)).data;
  const state = stateOfCall(call, actsIn(me, session));
  return (
    <Link
      className={styles.line}
      to="/s/$space/chat/$session"
      params={{ space: agent?.space ?? space, session: session.id }}
      title={`Go to the session with ${name}`}
    >
      <Mark name={name} />
      <b>{name}</b>
      <span className={styles.what}>{asked || session.title}</span>
      {state === "needs" ? (
        <Waits>Needs you</Waits>
      ) : state === "waits" ? (
        <span className={styles.state}>Waiting on others</span>
      ) : state === "queued" ? (
        <span className={styles.state}>Queued</span>
      ) : state === "running" ? (
        <Going from={turn.started_at ?? turn.created_at} />
      ) : state === "failed" ? (
        <span className={styles.failed}>Failed</span>
      ) : (
        <span className={styles.state}>
          {turn.state === "cancelled"
            ? "Stopped"
            : turn.state === "expired"
              ? "Not started"
              : turn.started_at &&
                turn.ended_at &&
                lasted(turn.started_at, turn.ended_at)}
        </span>
      )}
      <Icon glyph={ArrowUpRight} size={14} />
    </Link>
  );
}

function Waits({ children }: { children: ReactNode }) {
  return (
    <span className={styles.waits}>
      <Dot state="waiting" silent />
      {children}
    </span>
  );
}

function Going({ from }: { from: string }) {
  return (
    <span className={styles.state}>
      <Dot state="running" label="Running" />
      {lasted(from, useNow())}
    </span>
  );
}
