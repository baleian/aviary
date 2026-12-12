import type { Agent, Session } from "../../client/api.ts";
import { daysAgo } from "../../ui/when.ts";

// How a session is, for an overview: it waits for the person's answer or
// for another's, a turn of it runs or waits in the queue, its newest turn
// failed, it is open with nothing going on, or it has ended.
export type State =
  "needs" | "waits" | "running" | "queued" | "failed" | "idle" | "ended";

// acts tells whether the person acts in the session: its answers are
// theirs to give then.
export function stateOf(session: Session, acts: boolean): State {
  if (session.ended_at) return "ended";
  const turn = session.last_turn;
  if (turn?.waiting) return acts ? "needs" : "waits";
  if (turn?.state === "running") return "running";
  if (turn?.state === "queued") return "queued";
  if (turn?.state === "failed") return "failed";
  return "idle";
}

// What goes on with an agent: how many of its sessions are in each state,
// how many ended today, and when one of them was active last.
export interface Counted {
  agent: Agent;
  needs: number;
  waits: number;
  running: number;
  queued: number;
  idle: number;
  ended: number;
  active?: string;
}

// The agents with what goes on with each, those that need the person
// first, then those with more going on, with more open sessions, and by
// name. sessions are those that were active last: an agent's open sessions
// that are not among them are idle, as the server counts the open ones.
export function counted(
  agents: Agent[],
  sessions: Session[],
  acts: (session: Session) => boolean,
  now = new Date(),
): Counted[] {
  const rows = new Map<string, Counted>(
    agents.map((agent) => [
      agent.id,
      { agent, needs: 0, waits: 0, running: 0, queued: 0, idle: 0, ended: 0 },
    ]),
  );
  for (const session of sessions) {
    const row = rows.get(session.agent_id);
    if (!row) continue;
    if (!row.active || session.active_at > row.active) {
      row.active = session.active_at;
    }
    const state = stateOf(session, acts(session));
    if (state === "ended") {
      if (daysAgo(session.ended_at!, now) === 0) row.ended++;
    } else if (state !== "idle" && state !== "failed") {
      row[state]++;
    }
  }
  for (const row of rows.values()) {
    row.idle = Math.max(
      0,
      (row.agent.open_sessions ?? 0) -
        row.needs -
        row.waits -
        row.running -
        row.queued,
    );
  }
  const going = (row: Counted) => row.waits + row.running + row.queued;
  return [...rows.values()].toSorted(
    (a, b) =>
      b.needs - a.needs ||
      going(b) - going(a) ||
      (b.agent.open_sessions ?? 0) - (a.agent.open_sessions ?? 0) ||
      a.agent.name.localeCompare(b.agent.name),
  );
}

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
            : ((state === "idle" || state === "failed"
                ? turn?.ended_at
                : undefined) ?? session.active_at),
      };
    })
    .toSorted((a, b) => b.at.localeCompare(a.at));
}
