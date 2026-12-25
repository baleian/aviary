import type { ReactNode } from "react";
import styles from "./Heading.module.css";
import { useNarrow } from "./narrow.ts";
import { useSpace } from "./queries.ts";
import { SpaceSwitcher } from "./SpaceSwitcher.tsx";
import { Who } from "./Who.tsx";

// The head of a page: the space that it is of, with the links back from a
// page that is under another, and under that its title, how many it lists if
// they are counted, and at its end what is done there. mark stands before
// the title, and tabs under it.
export function Heading({
  title,
  under = [],
  mark,
  count,
  tools,
  tabs,
}: {
  title: string;
  under?: ReactNode[];
  mark?: ReactNode;
  count?: number;
  tools?: ReactNode;
  tabs?: ReactNode;
}) {
  const narrow = useNarrow();
  const space = useSpace();
  return (
    <header className={styles.heading}>
      <div className={styles.over}>
        {space && <SpaceSwitcher />}
        {under.length > 0 && (
          <nav aria-label="Breadcrumb">
            {under.map((link, at) => (
              <span key={at}>{link}</span>
            ))}
          </nav>
        )}
        {narrow && (
          <span className={styles.who}>
            <Who below />
          </span>
        )}
      </div>
      <div className={styles.line}>
        <div className={styles.name}>
          {mark}
          <h1 title={title}>{title}</h1>
          {count !== undefined && (
            <span className={styles.count}>
              {count.toLocaleString("en-US")}
            </span>
          )}
        </div>
        {tools && <div className={styles.tools}>{tools}</div>}
      </div>
      {tabs}
    </header>
  );
}
