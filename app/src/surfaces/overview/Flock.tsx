import { Link } from "@tanstack/react-router";
import type { CSSProperties } from "react";
import { Bird } from "../../ui/Bird.tsx";
import { Dot } from "../../ui/Dot.tsx";
import { useWidth } from "../../ui/room.ts";
import { moodOf } from "../agents/mood.ts";
import { activityLabel, type Counted } from "./counts.ts";
import styles from "./Flock.module.css";
import { perches } from "./perches.ts";

// The agents of a space on a wire, as many as it has room for: those that
// need the person stand first, over their names, and each tells how it is
// by what it does. The name of another hangs under it while the pointer is
// on it. The canary of the house keeps the wire while there are none. It is
// the page's picture: all that it says and leads to is in the text and the
// tables of the page too.
export function Flock({
  space,
  rows,
  now,
}: {
  space: string;
  rows: readonly Counted[];
  now: Date;
}) {
  const [wire, width] = useWidth();
  const needing = rows.filter(({ stats }) => stats?.needs_response).length;
  const { birds, more } = perches(needing, rows.length - needing, width);
  return (
    <div ref={wire} className={styles.flock} aria-hidden>
      <svg
        className={styles.wire}
        viewBox="0 0 100 1"
        preserveAspectRatio="none"
      >
        <path d="M-10 -0.22Q50 1.22 110 -0.22" />
      </svg>
      {rows.length === 0 && (
        <span
          className={styles.perch}
          style={{ "--at": 0.74 } as CSSProperties}
        >
          <Bird size={76} />
        </span>
      )}
      {birds.map(({ at, size, named }, nth) => {
        const { agent, stats } = rows[nth]!;
        const needs = !!stats?.needs_response;
        return (
          <Link
            key={agent.id}
            tabIndex={-1}
            className={styles.perch}
            style={{ "--at": at, "--nth": nth } as CSSProperties}
            to="/s/$space/agents/$agent"
            params={{ space, agent: agent.id }}
          >
            <Bird name={agent.name} size={size} state={moodOf(stats, now)} />
            {named ? (
              <span className={styles.tag}>
                <Dot state="waiting" silent />
                <span>{agent.name}</span>
              </span>
            ) : (
              <>
                {needs && <Dot state="waiting" silent />}
                <span className={`${styles.tag} ${styles.passing}`}>
                  <span>{agent.name}</span>
                  {stats && <small>{activityLabel(stats)}</small>}
                </span>
              </>
            )}
          </Link>
        );
      })}
      {more > 0 && birds.length > 0 && (
        <Link
          tabIndex={-1}
          className={styles.more}
          to="/s/$space/agents"
          params={{ space }}
        >
          +{more}
        </Link>
      )}
    </div>
  );
}
