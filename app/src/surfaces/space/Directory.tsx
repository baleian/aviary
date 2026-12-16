import { Link, type LinkOptions, Outlet } from "@tanstack/react-router";
import { Plus, SearchX, type LucideIcon } from "lucide-react";
import type { ReactNode } from "react";
import { Heading } from "../../shell/Heading.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { Button } from "../../ui/Button.tsx";
import styles from "./Registry.module.css";

// The list stays mounted when a detail opens, retaining its filters and
// scroll position even on screens that only have room for the detail.
export function Directory({
  title,
  kind,
  subtitle,
  glyph,
  none,
  count,
  shown,
  adds,
  filters,
  reset,
  children,
}: {
  title: string;
  kind: string;
  subtitle: string;
  glyph: LucideIcon;
  none: string;
  count: number;
  shown: number;
  adds?: LinkOptions;
  filters: ReactNode;
  reset: () => void;
  children: ReactNode;
}) {
  return (
    <div className={styles.both}>
      <section className={styles.list} aria-label={title}>
        <div className={styles.column}>
          <Heading
            title={title}
            count={shown}
            subtitle={subtitle}
            tools={
              adds && (
                <Link
                  {...adds}
                  aria-label={`New ${kind}`}
                  title={`New ${kind}`}
                  className={styles.new}
                >
                  <Icon glyph={Plus} />
                  New <span>{kind}</span>
                </Link>
              )
            }
          />
          {count > 0 && <div className={styles.toolbar}>{filters}</div>}
          {!count ? (
            <div className={styles.none}>
              <Icon glyph={glyph} size={32} />
              <h2>{none}</h2>
              <p>
                {adds
                  ? `Register ${kind === "agent" ? "an" : "a"} ${kind} to get started.`
                  : `A space editor can add ${kind === "agent" ? "an" : "a"} ${kind} here.`}
              </p>
            </div>
          ) : !shown ? (
            <div className={styles.none}>
              <Icon glyph={SearchX} size={28} />
              <h2>None found</h2>
              <Button onClick={reset}>Clear filters</Button>
            </div>
          ) : (
            children
          )}
        </div>
      </section>
      <Outlet />
    </div>
  );
}
