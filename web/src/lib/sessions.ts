import type { Session, Turn } from "../api/types.ts";
import { clip } from "./format.ts";

// How a turn stands. Besides the states of the API it tells apart the
// moments of a running turn that look different: before its harness has the
// message, while it waits for a person to approve or to answer, and after it
// was told to stop.
export type Status =
  Turn["state"] | "starting" | "waiting" | "asking" | "stopping";

// How a session stands: as its newest turn, or "ended" for a session that
// has ended, or "none" for one without turns.
export type Standing = Status | "ended" | "none";

// What the console calls each way that a turn or a session stands.
export const STATUS_NAMES: Record<Standing, string> = {
  queued: "Queued",
  starting: "Starting",
  running: "Running",
  waiting: "Needs approval",
  asking: "Needs input",
  stopping: "Stopping",
  completed: "Completed",
  failed: "Failed",
  cancelled: "Cancelled",
  expired: "Expired",
  ended: "Ended",
  none: "No messages yet",
};

export function status(turn: Turn): Status {
  if (turn.state !== "running") return turn.state;
  if (turn.cancel_requested_at) return "stopping";
  if (turn.approvals?.length) return "waiting";
  if (turn.surfaces?.length) return "asking";
  return turn.started_at ? "running" : "starting";
}

// followed returns how a turn stands whose events the console follows. A
// turn that has to wait is told its place in the queue. One without a place
// was taken at once and waits only for its sandbox, though its record says
// "queued" until its harness has the message.
export function followed(turn: Turn): Status {
  const stands = status(turn);
  return stands === "queued" && !turn.position ? "starting" : stands;
}

export function standing(session: Session): Standing {
  const turn = session.last_turn;
  if (turn && !turn.ended_at) return status(turn);
  if (session.ended_at) return "ended";
  return turn ? status(turn) : "none";
}

// standingText says in a word or two how a session stands. A session that
// expired says so.
export function standingText(session: Session): string {
  const stands = standing(session);
  if (stands === "ended" && session.end_reason === "expired") return "Expired";
  return STATUS_NAMES[stands];
}

// working reports whether a session takes room among the turns that run.
export function working(stands: Standing): boolean {
  return ["starting", "running", "waiting", "asking", "stopping"].includes(
    stands,
  );
}

// suggest makes the title of a session from its first message.
export function suggest(text: string): string {
  return clip(text.split("\n").find((line) => line.trim()) ?? text, 72);
}
