import {
  type Agent,
  fresh,
  type Session,
  type SessionCounts,
  type SessionPeriod,
  type SessionStatus,
  type SessionSummary,
  type WaitingFor,
  waits,
} from "../../client/api.ts";
import { askedTo, inShort } from "../chat/turn/tool.ts";

// How a session is, for the person: as its status says, or it has ended. One
// that waits needs the person, or waits for someone else.
export type State =
  "needs" | "waits" | "ended" | Exclude<SessionStatus, "waiting">;

export const stateLabels: Record<State, string> = {
  idle: "Idle",
  running: "Running",
  background: "In background",
  queued: "Queued",
  needs: "Needs you",
  waits: "Waiting on others",
  failed: "Failed",
  ended: "Ended",
};

// Sessions from before the server named them can have no title. The end of
// the ID tells such sessions apart, after the agent's name where nothing
// beside it has that.
export function sessionTitle(
  session: Pick<Session, "id" | "title">,
  agent = "Session",
) {
  return session.title?.trim() || `${agent} · ${session.id.slice(-8)}`;
}

// acts tells whether the person acts in the session: its answers are
// theirs to give then.
export function stateOf(session: Session, acts: boolean): State {
  if (session.ended_at) return "ended";
  if (waits(session)) return acts ? "needs" : "waits";
  const turn = session.last_turn?.state;
  if (turn === "running" || turn === "queued" || turn === "failed") return turn;
  return session.background ? "background" : "idle";
}

// Recent sessions are links, independent of the period and of the exact
// counters. Missing totals must never look like an idle agent.
export interface Counted {
  agent: Agent;
  stats?: SessionCounts;
  asked?: SessionPeriod;
  sessions: SessionSummary[];
}

export function counted(
  agents: Agent[],
  stats: ReadonlyMap<string, SessionCounts>,
  asked: ReadonlyMap<string, SessionPeriod>,
  recent: SessionSummary[],
): Counted[] {
  const rows = new Map<string, Counted>(
    agents.map((agent) => [
      agent.id,
      {
        agent,
        stats: stats.get(agent.id),
        asked: asked.get(agent.id),
        sessions: [],
      },
    ]),
  );
  for (const session of recent)
    rows.get(session.agent_id)?.sessions.push(session);
  const going = (s?: SessionCounts) =>
    s ? s.running + s.background + s.queued + s.waiting - s.needs_response : -1;
  return [...rows.values()].sort(
    (a, b) =>
      (b.stats?.needs_response ?? -1) - (a.stats?.needs_response ?? -1) ||
      going(b.stats) - going(a.stats) ||
      (b.stats?.failed ?? -1) - (a.stats?.failed ?? -1) ||
      (b.asked?.requests ?? -1) - (a.asked?.requests ?? -1) ||
      (b.stats?.open ?? -1) - (a.stats?.open ?? -1) ||
      a.agent.name.localeCompare(b.agent.name),
  );
}

// Says that so many sessions of an agent need the person.
export const needing = (count: number) =>
  count === 1 ? "Needs you" : `${count.toLocaleString("en-US")} need you`;

export function activityLabel(stats: SessionCounts) {
  const {
    needs_response: needs,
    running,
    background,
    queued,
    waiting,
    failed,
    idle,
  } = stats;
  const waits = waiting - needs;
  return (
    [
      needs > 0 && needing(needs),
      running > 0 && `${running} running`,
      queued > 0 && `${queued} queued`,
      waits > 0 && `${waits} waiting`,
      failed > 0 && `${failed} failed`,
      background > 0 && `${background} in background`,
    ]
      .filter(Boolean)
      .join(" · ") || (idle ? `${idle} idle` : "No open sessions")
  );
}

// Since when a session is as it is: since it waits for an answer, or got its
// newest message.
export const since = (session: Session) =>
  session.waiting_since ?? session.active_at;

const callOf = ({ tool_kind, title, description }: WaitingFor) => ({
  id: "",
  kind: tool_kind,
  title,
  input: { description },
});
const withForm = "Asks with a form";

// What a session asks, in a few words: what the agent says that its command is
// for, or what its call does. A server may not tell.
export function asks({ waiting_for: what }: Session): string | undefined {
  if (what?.kind === "surface") return withForm;
  return what?.title && inShort(callOf(what));
}

// The same in a sentence, with the command itself.
export function asksTo({ waiting_for: what }: Session): string | undefined {
  if (what?.kind === "surface") return withForm;
  return what?.title && askedTo(callOf(what));
}

// The value of a row of agents in an order of them.
export const orderedBy = (
  { stats, asked }: Counted,
  order: "requests" | "failed" | "tokens" | "recent",
) =>
  order === "recent"
    ? Date.parse(stats?.last_active_at ?? "") || -1
    : ((order === "tokens"
        ? fresh(asked?.usage)
        : order === "failed"
          ? asked?.failed_requests
          : asked?.requests) ?? -1);

// How long ago a time was, briefly: now, 2m, 3h, 5d.
export function ago(time: string, now = new Date()): string {
  const minutes = Math.floor((now.getTime() - Date.parse(time)) / 60_000);
  if (minutes < 1) return "now";
  if (minutes < 60) return `${minutes}m`;
  if (minutes < 24 * 60) return `${Math.floor(minutes / 60)}h`;
  return `${Math.floor(minutes / (24 * 60))}d`;
}

// What happened last in a session, and when.
export interface Happened {
  session: Session;
  state: State;
  // Whether nothing is to be said of it but that a turn ended: such are
  // told together.
  plain: boolean;
  at: string;
}

// What happened last in each of the sessions, the newest first.
export function happened(
  sessions: Session[],
  acts: (session: Session) => boolean,
): Happened[] {
  return sessions
    .map((session): Happened => {
      const state = stateOf(session, acts(session));
      const turn = session.last_turn;
      return {
        session,
        state,
        plain: state === "idle",
        at:
          state === "ended"
            ? session.ended_at!
            : ((state === "idle" || state === "background" || state === "failed"
                ? turn?.ended_at
                : undefined) ?? since(session)),
      };
    })
    .toSorted((a, b) => b.at.localeCompare(a.at));
}
