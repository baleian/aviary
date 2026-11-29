import type { Session, Turn } from "../api/types.ts";
import { clip } from "./format.ts";

// Status is a turn's state, with the phases of a running turn that the web
// UI shows differently: before the harness is ready for the message, while
// it waits for an approval or an answer, and after it was asked to stop.
export type Status =
  Turn["state"] | "starting" | "waiting" | "asking" | "stopping";

// Standing is the status of a session's newest turn, "ended" for an ended
// session, or "none" for a session without turns.
export type Standing = Status | "ended" | "none";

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

// followed returns the status of a turn whose events the web UI follows. A
// turn that waits in the queue has a position. A queued turn without one was
// dispatched at once and waits only for its sandbox: its cached state stays
// "queued" until the web UI learns that it left the queue.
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

// standingText returns a session's standing in words, and "Expired" for a
// session that expired.
export function standingText(session: Session): string {
  const stands = standing(session);
  if (stands === "ended" && session.end_reason === "expired") return "Expired";
  return STATUS_NAMES[stands];
}

// working reports whether stands means a dispatched turn that has not ended.
export function working(stands: Standing): boolean {
  return ["starting", "running", "waiting", "asking", "stopping"].includes(
    stands,
  );
}

// suggest returns a session title for its first message.
export function suggest(text: string): string {
  return clip(text.split("\n").find((line) => line.trim()) ?? text, 72);
}
