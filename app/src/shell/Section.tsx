import { ChevronRight } from "lucide-react";
import type { ReactNode } from "react";
import { Icon } from "../ui/Icon.tsx";
import styles from "./Section.module.css";
import { useSettings } from "./settings.ts";

// A section of a panel. It folds into a line, which says what matters
// most of it, and the device keeps which sections are folded, by their
// names.
export function Section({
  name,
  title,
  summary,
  children,
}: {
  name: string;
  title: string;
  summary?: ReactNode;
  children: ReactNode;
}) {
  const [settings, change] = useSettings();
  const folded = settings.folded.includes(name);
  return (
    <details
      className={styles.section}
      open={!folded}
      onToggle={({ currentTarget: { open } }) => {
        if (open !== folded) return;
        change({
          folded: open
            ? settings.folded.filter((other) => other !== name)
            : [...settings.folded, name],
        });
      }}
    >
      <summary>
        <span>{title}</span>
        <Icon glyph={ChevronRight} size={14} />
        <span className={styles.summary}>{summary}</span>
      </summary>
      <div className={styles.body}>{children}</div>
    </details>
  );
}
