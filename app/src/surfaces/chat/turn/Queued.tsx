import { skipToken, useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ArrowUpRight } from "lucide-react";
import { type ReactNode, useEffect, useState } from "react";
import type { ActiveSession, Queued as Why } from "../../../client/api.ts";
import { useApi } from "../../../shell/queries.ts";
import { Dot } from "../../../ui/Dot.tsx";
import { Icon } from "../../../ui/Icon.tsx";
import { Mark } from "../../../ui/Mark.tsx";
import { useAgent } from "../../agents/queries.ts";
import lines from "./Called.module.css";
import styles from "./Queued.module.css";
import turns from "./TurnView.module.css";

// Most turns leave the queue at once, before anyone could read why they wait.
const soon = 1000;

// Under a message that is the next of its session and waits: for what, and,
// if that is the person's own sessions, which. It changes as those do, of
// which this one is told nothing, so it is asked for again while it shows.
export function Queued({
  session,
  turn,
  children,
}: {
  session: string;
  turn: string;
  children?: ReactNode;
}) {
  const api = useApi();
  const [late, setLate] = useState(false);
  useEffect(() => {
    const later = setTimeout(() => setLate(true), soon);
    return () => clearTimeout(later);
  }, []);
  const why = useQuery({
    queryKey: ["queued", session, turn],
    queryFn: late
      ? ({ signal }) => api.queued(session, turn, signal)
      : skipToken,
    refetchInterval: 5000,
  }).data;
  return (
    <>
      <span className={turns.under}>
        <Dot state="queued" silent={!!why?.waits_for} />
        {until(why)}
        {children}
      </span>
      {why?.sessions && (
        <ul
          className={`${lines.called} ${styles.sessions}`}
          aria-label="Your sessions at work"
        >
          {why.sessions.map((held) => (
            <li key={held.id}>
              <AtWork session={held} />
            </li>
          ))}
        </ul>
      )}
    </>
  );
}

function until(why?: Why): string {
  if (why?.waits_for === "worker") return "Queued until a worker has room";
  if (why?.waits_for !== "sender") return "Queued";
  if (!why.sessions) return "Queued behind other sessions of its sender";
  return why.sessions.length === 1
    ? "Queued until your other session is done"
    : `Queued until one of your ${why.sessions.length} sessions at work is done`;
}

const does = {
  turn: "Working",
  background: "In background",
  workspace: "Terminal or files",
};

// What the session has open, and the way to it, since some of that ends only
// once the person stops it. Many can be of one agent, so its title comes
// first.
function AtWork({ session }: { session: ActiveSession }) {
  const name = useAgent(session.agent_id)?.name ?? "Unknown agent";
  return (
    <Link
      className={lines.line}
      to="/s/$space/chat/$session"
      params={{ space: session.space, session: session.id }}
      title={`Go to the session with ${name}`}
    >
      <Mark name={name} />
      <b>{session.title}</b>
      <span className={lines.what}>{name}</span>
      <span className={lines.state}>
        {(["turn", "background", "workspace"] as const)
          .filter((what) => session.at.includes(what))
          .map((what) => does[what])
          .join(", ")}
      </span>
      <Icon glyph={ArrowUpRight} size={14} />
    </Link>
  );
}
