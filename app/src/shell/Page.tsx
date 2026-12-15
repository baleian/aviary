import { type ReactNode } from "react";
import { Heading } from "./Heading.tsx";
import sheet from "../ui/sheet.module.css";
import styles from "./Page.module.css";

// A page of settings: a column of them on a sheet, under its name.
export function Page({
  title,
  subtitle,
  children,
}: {
  title: string;
  subtitle?: string;
  children: ReactNode;
}) {
  return (
    <section className={`${sheet.sheet} ${styles.page}`} aria-label={title}>
      <div className={styles.scroll}>
        <div className={styles.column}>
          <Heading title={title} subtitle={subtitle} />
          {children}
        </div>
      </div>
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
