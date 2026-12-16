import type { UseQueryResult } from "@tanstack/react-query";
import type { Entry } from "../../../client/api.ts";
import { Dot } from "../../../ui/Dot.tsx";
import { FileMark } from "./FileMark.tsx";
import { above } from "./paths.ts";
import styles from "./Tree.module.css";
import { notRead } from "./tree.ts";

// Where a line that is no entry begins, as the entries of the workspace
// do.
const aside = { paddingLeft: 12 };

// What the workspace has whose name has what the person looks for: a line
// each, with the directory that it is in.
export function Found({
  found,
  query,
  pending,
  onGo,
}: {
  query: string;
  pending: boolean;
  found: UseQueryResult<{ entries: Entry[]; truncated: boolean }>;
  onGo: (entry: Entry) => void;
}) {
  if (!found.data || pending) {
    return found.isError && !pending ? (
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
        const at = entry.name.toLowerCase().indexOf(query.toLowerCase());
        return (
          <div key={path} className={styles.row}>
            <button
              type="button"
              className={`${styles.entry} ${styles.found}`}
              disabled={!directory && entry.type !== "file"}
              aria-label={`${entry.name} ${above(path) || "/home/workspace"}`}
              title={path}
              onClick={() => onGo(entry)}
            >
              <FileMark name={entry.name} type={entry.type} />
              <span className={styles.hit}>
                <span className={styles.name}>
                  {at < 0 ? (
                    entry.name
                  ) : (
                    <>
                      {entry.name.slice(0, at)}
                      <mark>{entry.name.slice(at, at + query.length)}</mark>
                      {entry.name.slice(at + query.length)}
                    </>
                  )}
                </span>
                <span className={styles.where}>
                  {above(path) || "/home/workspace"}
                </span>
              </span>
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
