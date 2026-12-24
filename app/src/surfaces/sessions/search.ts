import type { SessionFilters } from "../../client/api.ts";
import type { Which } from "../chat/queries.ts";

// Which sessions a list has, by how they are.
export const views = [
  { value: "open", name: "Open" },
  { value: "needs", name: "Needs you" },
  { value: "running", name: "Running" },
  { value: "queued", name: "Queued" },
  { value: "waiting", name: "Waiting" },
  { value: "failed", name: "Failed" },
  { value: "idle", name: "Idle" },
  { value: "ended", name: "Ended" },
] as const;
export type View = (typeof views)[number]["value"];

// What the address of the sessions says of the list: what is sought, how
// the sessions are, whose agents they are of, and whether only the
// person's own.
export interface SessionsSearch {
  q?: string;
  view?: View;
  agent?: string[];
  mine?: true;
}

// Takes from an address what is known of it.
export function sessionsSearch(
  search: Record<string, unknown>,
): SessionsSearch {
  const { q, view, agent, mine } = search;
  const agents = Array.isArray(agent)
    ? agent.filter((id) => typeof id === "string")
    : [];
  return {
    ...(typeof q === "string" && q && { q }),
    ...(views.some((known) => known.value === view) &&
      view !== "open" && { view: view as View }),
    ...(agents.length > 0 && { agent: agents }),
    ...(mine === true && { mine }),
  };
}

export function criteria(view: View): {
  which: Which;
  filters: SessionFilters;
} {
  if (view === "ended") return { which: "ended", filters: {} };
  if (view === "open") return { which: "open", filters: {} };
  return {
    which: "open",
    filters:
      view === "needs" ? { needsResponse: "longest" } : { status: [view] },
  };
}
