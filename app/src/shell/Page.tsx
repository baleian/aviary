import type { ReactNode } from "react";
import { Heading } from "./Heading.tsx";
import styles from "./Page.module.css";

// A page of settings: groups of them in a column, under the page's name.
// tabs lead to the others under the same title.
export function Page({
  label,
  title,
  tools,
  tabs,
  children,
}: {
  label?: string;
  title: string;
  tools?: ReactNode;
  tabs?: ReactNode;
  children: ReactNode;
}) {
  return (
    <section className={styles.page} aria-label={label ?? title}>
      <Heading title={title} tools={tools} tabs={tabs} />
      <div className={styles.scroll}>
        <div className={styles.column}>{children}</div>
      </div>
    </section>
  );
}

// Settings that belong together, under what they are, with a note on them.
export function Group({
  title,
  label,
  note,
  children,
}: {
  title?: ReactNode;
  label?: string;
  note?: ReactNode;
  children: ReactNode;
}) {
  return (
    <section className={styles.group} aria-label={label}>
      {title && <h2>{title}</h2>}
      {note && <p>{note}</p>}
      {children}
    </section>
  );
}

// A setting: its name, with a note on it, and what sets it.
export function Row({
  name,
  note,
  children,
}: {
  name: string;
  note?: string;
  children: ReactNode;
}) {
  return (
    <div className={styles.row}>
      <span>
        {name}
        {note && <small>{note}</small>}
      </span>
      {typeof children === "string" ? <span>{children}</span> : children}
    </div>
  );
}
