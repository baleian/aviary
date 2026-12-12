import { Link, type LinkOptions, Outlet } from "@tanstack/react-router";
import { Plus } from "lucide-react";
import { type ReactNode, useState } from "react";
import { Find } from "../../ui/Find.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { byName, few, finds } from "../../ui/lists.ts";
import sheet from "../../ui/sheet.module.css";
import styles from "./Registry.module.css";

// What a space has registered of a kind, on a sheet beside the one that is
// chosen, or a new one: how many there are, what begins a new one where
// the person registers them, what finds one among many by what it is
// known by, and a line of each in the order of their names, which leads to
// it. A line names it over what it is, beside how it is.
export function Registry<Item extends { id: string; name: string }>({
  title,
  none,
  finding,
  items,
  known,
  chosen,
  adds,
  line,
}: {
  title: string;
  // What the sheet says while there is none, and what names what finds.
  none: string;
  finding: string;
  items: Item[];
  known: (item: Item) => (string | undefined)[];
  // The ID of the one that is open beside the list.
  chosen?: string;
  adds?: LinkOptions;
  line: (item: Item) => { to: LinkOptions; what: ReactNode; how: ReactNode };
}) {
  const [sought, setSought] = useState("");
  const shown = items
    .filter((item) => finds(sought, known(item)))
    .toSorted(byName);
  return (
    <div className={styles.both}>
      <section className={`${sheet.sheet} ${styles.list}`} aria-label={title}>
        <header className={styles.head}>
          <h1>{title}</h1>
          {items.length > 0 && (
            <span className={styles.count}>{items.length}</span>
          )}
          {adds && (
            <span className={styles.tools}>
              <Link {...adds} className={styles.new}>
                <Icon glyph={Plus} />
                New
              </Link>
            </span>
          )}
        </header>
        {items.length > few && (
          <Find label={finding} value={sought} onChange={setSought} />
        )}
        {items.length === 0 ? (
          <p className={styles.none}>{none}</p>
        ) : shown.length === 0 ? (
          <p className={styles.none}>None found</p>
        ) : (
          <ul className={styles.rows}>
            {shown.map((item) => {
              const { to, what, how } = line(item);
              return (
                <li key={item.id}>
                  <Link
                    {...to}
                    aria-current={item.id === chosen ? "true" : undefined}
                  >
                    <span className={styles.what}>
                      <b>{item.name}</b>
                      <span>{what}</span>
                    </span>
                    <span className={styles.how}>{how}</span>
                  </Link>
                </li>
              );
            })}
          </ul>
        )}
      </section>
      <Outlet />
    </div>
  );
}
