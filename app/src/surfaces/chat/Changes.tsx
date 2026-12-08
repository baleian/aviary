import { useParams } from "@tanstack/react-router";
import { FileCode } from "lucide-react";
import { useState } from "react";
import { PanelTools } from "../../shell/Workspace.tsx";
import { Icon } from "../../ui/Icon.tsx";
import sheet from "../../ui/sheet.module.css";
import { changedIn } from "./change.ts";
import styles from "./Changes.module.css";
import { Counts, Diff } from "./Diff.tsx";
import { useTurns } from "./turns.ts";

// The files that the session's turns changed, as their tool calls told:
// one at a time, with how its lines changed. It tells of the turns that
// were read, which are not all of a long session.
export function Changes() {
  const { session } = useParams({ from: "/window/s/$space/chat/$session" });
  const { turns, shown } = useTurns(session);
  const files = changedIn(shown);
  const [chosen, setChosen] = useState<string>();
  const file = files.find((other) => other.path === chosen) ?? files[0];
  return (
    <section
      className={`${sheet.sheet} ${styles.changes}`}
      aria-label="Changes"
    >
      <header className={styles.head}>
        <h2>Changes</h2>
        {files.length > 0 && (
          <span className={styles.count}>{files.length}</span>
        )}
        <span className={styles.tools}>
          <PanelTools name="changes" />
        </span>
      </header>
      {file ? (
        <>
          <div className={styles.files} role="tablist" aria-label="Files">
            {files.map(({ path, added, removed }) => (
              <button
                key={path}
                type="button"
                role="tab"
                aria-selected={path === file.path}
                onClick={() => setChosen(path)}
              >
                <Icon glyph={FileCode} />
                <span className={styles.path}>{path}</span>
                <Counts added={added} removed={removed} />
              </button>
            ))}
          </div>
          <div className={styles.lines} role="tabpanel" aria-label={file.path}>
            {file.changes.map((change, index) => (
              <Diff key={index} parts={change.parts} flat />
            ))}
          </div>
        </>
      ) : (
        <p className={styles.none}>No changes</p>
      )}
      {turns.hasNextPage && (
        <p className={styles.note}>Of the turns that were read</p>
      )}
    </section>
  );
}
