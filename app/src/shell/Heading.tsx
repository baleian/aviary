import { ChevronRight } from "lucide-react";
import type { ReactNode } from "react";
import { Icon } from "../ui/Icon.tsx";
import styles from "./Heading.module.css";

// The head of a page: its name, how many it lists if they are counted, and
// at its end what is done there. A page that is under another has the
// links back before its name, and one of an agent has the agent's mark.
export function Heading({
  title,
  under = [],
  mark,
  count,
  tools,
}: {
  title: string;
  under?: ReactNode[];
  mark?: ReactNode;
  count?: number;
  tools?: ReactNode;
}) {
  return (
    <header className={styles.heading}>
      {under.length > 0 && (
        <nav aria-label="Breadcrumb">
          {under.map((link, at) => (
            <span key={at}>
              {link}
              <Icon glyph={ChevronRight} size={14} />
            </span>
          ))}
        </nav>
      )}
      {mark}
      <h1 title={title}>{title}</h1>
      {count !== undefined && <span>{count.toLocaleString("en-US")}</span>}
      {tools && <div>{tools}</div>}
    </header>
  );
}
