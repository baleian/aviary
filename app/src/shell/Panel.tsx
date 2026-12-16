import type { LucideIcon } from "lucide-react";
import { type ReactNode, useId, useState } from "react";
import { Icon } from "../ui/Icon.tsx";
import sheet from "../ui/sheet.module.css";
import styles from "./Panel.module.css";
import { PanelTools } from "./workspace/PanelTools.tsx";

// A panel: a sheet with a head that names what it shows, and how many if
// they are counted, above a body that scrolls. heading stands in the head
// in the place of the name, as tabs do, and state says how what the panel
// shows is, after the name. tools are at the end of the head. A panel of a
// workspace, by its name there, is one of the panels of a page: its head
// ends in what moves it and closes it. flat leaves the scrolling to the
// parts of what the panel shows.
export function Panel({
  title,
  glyph,
  heading,
  count,
  state,
  tools,
  name,
  flat = false,
  children,
}: {
  title: string;
  glyph?: LucideIcon;
  heading?: ReactNode;
  count?: number;
  state?: ReactNode;
  tools?: ReactNode;
  name?: string;
  flat?: boolean;
  children: ReactNode;
}) {
  const id = useId();
  const [scrolled, setScrolled] = useState(false);
  const Heading = name === undefined ? "h1" : "h2";
  return (
    <section
      className={`${sheet.sheet} ${styles.panel}`}
      {...(heading ? { "aria-label": title } : { "aria-labelledby": id })}
    >
      <header className={styles.head} data-scrolled={scrolled || undefined}>
        {heading || (
          <Heading id={id}>
            {glyph && <Icon glyph={glyph} size={17} />}
            {title}
          </Heading>
        )}
        {count !== undefined && <span className={styles.count}>{count}</span>}
        {state && <span className={styles.state}>{state}</span>}
        {(tools || name !== undefined) && (
          <span className={styles.tools}>
            {tools}
            {name !== undefined && (
              <span className={styles.moves}>
                <PanelTools name={name} />
              </span>
            )}
          </span>
        )}
      </header>
      {flat ? (
        children
      ) : (
        <div
          className={styles.body}
          onScroll={(event) => setScrolled(event.currentTarget.scrollTop > 0)}
        >
          {children}
        </div>
      )}
    </section>
  );
}
