import { type ReactNode, useId } from "react";
import sheet from "../../ui/sheet.module.css";
import styles from "./Page.module.css";

// One kind of settings: a column of them on a sheet, under its name.
export function Page({
  title,
  children,
}: {
  title: string;
  children: ReactNode;
}) {
  const id = useId();
  return (
    <section className={`${sheet.sheet} ${styles.page}`} aria-labelledby={id}>
      <div className={styles.scroll}>
        <div className={styles.column}>
          <h1 id={id}>{title}</h1>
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
