import { Link } from "@tanstack/react-router";
import type { ReactNode } from "react";
import type { SessionCounts } from "../../client/api.ts";
import { Dot } from "../../ui/Dot.tsx";
import type { View } from "../sessions/search.ts";
import styles from "./Figures.module.css";

// How many sessions of a space, or of an agent of it, are in each state
// now, on a line. Each number leads to the sessions. needs is how many need
// the person, where that is known better than the counts have it.
export function Now({
  space,
  agent,
  counts,
  needs = counts?.needs_response,
}: {
  space: string;
  agent?: string;
  counts?: SessionCounts;
  needs?: number;
}) {
  const now = (name: string, view: View, count?: number, dot?: ReactNode) => (
    <div>
      <dt>
        {!!count && dot}
        <Link
          to="/s/$space/sessions"
          params={{ space }}
          search={{
            ...(view !== "open" && { view }),
            ...(agent && { agent: [agent] }),
          }}
        >
          {name}
        </Link>
      </dt>
      <dd data-none={!count || undefined}>
        {count?.toLocaleString("en-US") ?? "—"}
      </dd>
    </div>
  );
  return (
    <section aria-label="Sessions now">
      <dl className={styles.now}>
        {now("Needs you", "needs", needs, <Dot state="waiting" silent />)}
        {now(
          "Running",
          "running",
          counts?.running,
          <Dot state="running" silent />,
        )}
        {now(
          "In background",
          "background",
          counts?.background,
          <Dot state="background" silent />,
        )}
        {now("Queued", "queued", counts?.queued)}
        {now("Failed", "failed", counts?.failed, <Dot state="failed" silent />)}
        {now("Open", "open", counts?.open)}
      </dl>
    </section>
  );
}
