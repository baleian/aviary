import type { SessionFilters, SessionOrder } from "../../client/api.ts";
import type { Which } from "../chat/queries.ts";

// Which sessions a list has, by how they are.
export const views = [
  { value: "open", name: "Open" },
  { value: "needs", name: "Needs you" },
  { value: "running", name: "Running" },
  { value: "background", name: "In background" },
  { value: "queued", name: "Queued" },
  { value: "waiting", name: "Waiting" },
  { value: "failed", name: "Failed" },
  { value: "idle", name: "Idle" },
  { value: "ended", name: "Ended" },
] as const;
export type View = (typeof views)[number]["value"];

// What the address of the sessions says of the list: what is sought, how
// the sessions are, whose agents they are of, whether only the person's own,
// and their order if it is not that of the last activity.
export interface SessionsSearch {
  q?: string;
  view?: View;
  agent?: string[];
  mine?: true;
  order?: TableOrder;
}

// The orders of a table of sessions, but for its own.
const orders = ["inactive", "tokens"] as const satisfies SessionOrder[];
export type TableOrder = (typeof orders)[number];

// Takes from an address what is known of it.
export function sessionsSearch(
  search: Record<string, unknown>,
): SessionsSearch {
  const { q, view, agent, mine, order } = search;
  const agents = Array.isArray(agent)
    ? agent.filter((id) => typeof id === "string")
    : [];
  return {
    ...(typeof q === "string" && q && { q }),
    ...(views.some((known) => known.value === view) &&
      view !== "open" && { view: view as View }),
    ...(agents.length > 0 && { agent: agents }),
    ...(mine === true && { mine }),
    ...(orders.some((known) => known === order) && {
      order: order as TableOrder,
    }),
  };
}

// Which sessions the address asks for. Those that need the person are not in
// a table, but a queue.
export function criteria({ q, view = "open", order }: SessionsSearch): {
  which: Which;
  filters: SessionFilters;
} {
  if (view === "needs")
    return {
      which: "open",
      filters: { q, needsResponse: true, order: "waiting" },
    };
  if (view === "open" || view === "ended")
    return { which: view, filters: { q, order } };
  return { which: "open", filters: { q, order, status: [view] } };
}
