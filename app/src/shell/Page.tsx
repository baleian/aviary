import type { ReactNode } from "react";
import { Heading } from "./Heading.tsx";
import styles from "./Page.module.css";

// A page of settings: groups of them in a column, under the page's name.
export function Page({
  title,
  tools,
  children,
}: {
  title: string;
  tools?: ReactNode;
  children: ReactNode;
}) {
  return (
    <section className={styles.page} aria-label={title}>
      <Heading title={title} tools={tools} />
      <div className={styles.scroll}>
        <div className={styles.column}>{children}</div>
      </div>
    </section>
  );
}

// Settings that belong together, under what they are.
export function Group({
  title,
  label,
  children,
}: {
  title?: ReactNode;
  label?: string;
  children: ReactNode;
}) {
  return (
    <section className={styles.group} aria-label={label}>
      {title && <h2>{title}</h2>}
      {children}
    </section>
  );
}

// A setting: its name, and what sets it.
export function Row({ name, children }: { name: string; children: ReactNode }) {
  return (
    <div className={styles.row}>
      <span>{name}</span>
      {children}
    </div>
  );
}
