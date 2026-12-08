import { type ReactNode, useId, useState } from "react";
import sheet from "../ui/sheet.module.css";
import styles from "./Panel.module.css";

// A panel: a sheet with a head that names what it shows, and how many if
// they are counted, above a body that scrolls.
export function Panel({
  title,
  count,
  children,
}: {
  title: string;
  count?: number;
  children: ReactNode;
}) {
  const id = useId();
  const [scrolled, setScrolled] = useState(false);
  return (
    <section className={`${sheet.sheet} ${styles.panel}`} aria-labelledby={id}>
      <header className={styles.head} data-scrolled={scrolled || undefined}>
        <h1 id={id}>{title}</h1>
        {count !== undefined && <span className={styles.count}>{count}</span>}
      </header>
      <div
        className={styles.body}
        onScroll={(event) => setScrolled(event.currentTarget.scrollTop > 0)}
      >
        {children}
      </div>
    </section>
  );
}
