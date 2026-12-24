import type { ReactNode } from "react";
import { Wire } from "../ui/Birds.tsx";
import sheet from "../ui/sheet.module.css";
import styles from "./Notice.module.css";

// What a sheet says when it has nothing else to show. empty is for one that
// nothing went wrong with.
export function Notice({
  title,
  empty,
  children,
}: {
  title?: string;
  empty?: boolean;
  children?: ReactNode;
}) {
  return (
    <div className={`${sheet.sheet} ${styles.notice}`}>
      {empty && <Wire />}
      {title && <h1>{title}</h1>}
      {children}
    </div>
  );
}
