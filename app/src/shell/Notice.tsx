import type { ReactNode } from "react";
import sheet from "../ui/sheet.module.css";
import styles from "./Notice.module.css";

// What a sheet says when it has nothing else to show.
export function Notice({
  title,
  children,
}: {
  title?: string;
  children?: ReactNode;
}) {
  return (
    <div className={`${sheet.sheet} ${styles.notice}`}>
      {title && <h1>{title}</h1>}
      {children}
    </div>
  );
}
