import type { ReactNode } from "react";
import styles from "./Notice.module.css";

// What a sheet says when it has nothing else to show.
export function Notice({
  title,
  children,
}: {
  title: string;
  children?: ReactNode;
}) {
  return (
    <div className={styles.notice}>
      <h1>{title}</h1>
      {children}
    </div>
  );
}
