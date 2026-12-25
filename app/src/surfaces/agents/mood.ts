import type { SessionCounts } from "../../client/api.ts";

// How long an agent stays awake after it was used: as long as a sandbox
// that idles does, unless the installation says otherwise.
const lingers = 5 * 60_000;

// How the bird of an agent is: it works while one of its sessions does, is
// awake while one waits, has work in the background or was used just now, and
// else sleeps, as the sandboxes of its sessions do. One of which nothing is
// known is awake.
export function moodOf(
  stats: SessionCounts | undefined,
  now: Date,
): "busy" | "awake" | "asleep" {
  if (!stats) return "awake";
  if (stats.running > 0) return "busy";
  if (stats.waiting > 0 || stats.queued > 0 || stats.background > 0)
    return "awake";
  return stats.last_active_at &&
    now.getTime() - Date.parse(stats.last_active_at) < lingers
    ? "awake"
    : "asleep";
}
