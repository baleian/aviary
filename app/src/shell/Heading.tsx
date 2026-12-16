import type { ReactNode } from "react";
import styles from "./Heading.module.css";

export function Heading({
  title,
  subtitle,
  tools,
  count,
}: {
  title: string;
  subtitle?: ReactNode;
  tools?: ReactNode;
  count?: number;
}) {
  return (
    <header className={styles.heading}>
      <div>
        <h1>{title}</h1>
        {count !== undefined && <span>{count}</span>}
      </div>
      {tools}
      {subtitle && <p>{subtitle}</p>}
    </header>
  );
}
