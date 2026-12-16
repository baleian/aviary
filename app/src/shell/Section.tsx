import { ChevronRight, type LucideIcon } from "lucide-react";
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
  glyph,
  summary,
  children,
}: {
  name: string;
  title: string;
  glyph?: LucideIcon;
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
        {glyph && <Icon glyph={glyph} size={15} />}
        <span>{title}</span>
        <span className={styles.summary}>{summary}</span>
        <Icon glyph={ChevronRight} size={14} />
      </summary>
      <div className={styles.body}>{children}</div>
    </details>
  );
}
