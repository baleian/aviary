import { type ReactNode, useContext, useId } from "react";
import { Icon } from "../ui/Icon.tsx";
import sheet from "../ui/sheet.module.css";
import styles from "./Panel.module.css";
import { ArrangementContext, useHead } from "./workspace/arrangement.ts";
import { PanelTools } from "./workspace/PanelTools.tsx";

// A panel: a sheet with a head that names what it shows, and how many if
// they are counted, above a body that scrolls. heading stands in the head
// in the place of the name, as tabs do, and state says how what the panel
// shows is, after the name. tools are at the end of the head. A panel of a
// workspace, by its name there, is one of the panels of a page: its head
// begins with its icon, moves it, and ends in what does more with it and
// closes it. flat leaves the scrolling to the parts of what the panel shows.
export function Panel({
  title,
  heading,
  count,
  state,
  tools,
  name,
  flat = false,
  children,
}: {
  title: string;
  heading?: ReactNode;
  count?: number;
  state?: ReactNode;
  tools?: ReactNode;
  name?: string;
  flat?: boolean;
  children: ReactNode;
}) {
  const id = useId();
  const head = useHead(name);
  const glyph = useContext(ArrangementContext)?.icons[name ?? ""];
  const Heading = name === undefined ? "h1" : "h2";
  return (
    <section
      className={`${sheet.sheet} ${styles.panel}`}
      {...(heading ? { "aria-label": title } : { "aria-labelledby": id })}
    >
      <header className={styles.head} {...head}>
        {heading || (
          <>
            {glyph && <Icon glyph={glyph} />}
            <Heading id={id}>{title}</Heading>
          </>
        )}
        {count !== undefined && <span className={styles.count}>{count}</span>}
        {state && <span className={styles.state}>{state}</span>}
        {(tools || name !== undefined) && (
          <span className={styles.tools}>
            {tools}
            {name !== undefined && <PanelTools name={name} />}
          </span>
        )}
      </header>
      {flat ? children : <div className={styles.body}>{children}</div>}
    </section>
  );
}
