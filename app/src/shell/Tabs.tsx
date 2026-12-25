import { Link, type LinkOptions } from "@tanstack/react-router";
import styles from "./Tabs.module.css";

// The pages that share a head, each with how many it lists if that is
// known, and dot where one of them needs a look.
export function Tabs({
  label,
  tabs,
}: {
  label: string;
  tabs: {
    name: string;
    to: LinkOptions;
    count?: number;
  }[];
}) {
  return (
    <nav className={styles.tabs} aria-label={label}>
      {tabs.map(({ name, to, count }) => (
        <Link key={name} {...to}>
          {name}
          {count !== undefined && (
            <span aria-hidden>{count.toLocaleString("en-US")}</span>
          )}
        </Link>
      ))}
    </nav>
  );
}
