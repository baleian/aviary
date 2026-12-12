import type { UseQueryResult } from "@tanstack/react-query";
import type { Entry } from "../../../client/api.ts";
import { Dot } from "../../../ui/Dot.tsx";
import { Icon } from "../../../ui/Icon.tsx";
import { above } from "./paths.ts";
import styles from "./Tree.module.css";
import { glyphOf, notRead } from "./tree.ts";

// Where a line that is no entry begins, as the entries of the workspace
// do.
const aside = { paddingLeft: 12 };

// What the workspace has whose name has what the person looks for: a line
// each, with the directory that it is in.
export function Found({
  found,
  onGo,
}: {
  found: UseQueryResult<{ entries: Entry[]; truncated: boolean }>;
  onGo: (entry: Entry) => void;
}) {
  if (!found.data) {
    return found.isError ? (
      <p className={styles.state} style={aside} role="alert">
        {notRead(found.error)}
        <button type="button" onClick={() => void found.refetch()}>
          Try again
        </button>
      </p>
    ) : (
      <p className={styles.state} style={aside}>
        <Dot state="running" silent />
        Finding
      </p>
    );
  }
  const { entries, truncated } = found.data;
  if (entries.length === 0) {
    return (
      <p className={styles.state} style={aside}>
        None found
      </p>
    );
  }
  return (
    <>
      {entries.map((entry) => {
        const path = entry.path!;
        const directory = entry.type === "directory";
        return (
          <div key={path} className={styles.row}>
            <button
              type="button"
              className={`${styles.entry} ${styles.found}`}
              disabled={!directory && entry.type !== "file"}
              title={path}
              onClick={() => onGo(entry)}
            >
              <Icon glyph={glyphOf(entry)} />
              <span className={styles.name}>{entry.name}</span>
              <span className={styles.where}>{above(path)}</span>
            </button>
          </div>
        );
      })}
      {truncated && (
        <p className={styles.state} style={aside}>
          The first {entries.length} are shown
        </p>
      )}
    </>
  );
}
