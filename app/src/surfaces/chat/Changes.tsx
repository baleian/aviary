import { useParams } from "@tanstack/react-router";
import { ChevronRight, FileCode, List } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { useSettings } from "../../shell/settings.ts";
import { PanelTools } from "../../shell/Workspace.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import sheet from "../../ui/sheet.module.css";
import { type Changed, changedLast } from "./change.ts";
import styles from "./Changes.module.css";
import { Counts, Diff } from "./Diff.tsx";
import { useTurns } from "./turns.ts";

// The name under which the device keeps that the list of files is put
// away.
const away = "changes.files";

// What the agent changed last: the files that the newest turn that changed
// any changed, as its tool calls told. The changes are one under another,
// each under the name of its file, where it folds. The list of the files is
// apart from them: a file that is pressed there shows its change, and the
// list marks the file whose change is at the top.
export function Changes() {
  const { session } = useParams({ from: "/window/s/$space/chat/$session" });
  const files = changedLast(useTurns(session).shown);
  const [settings, change] = useSettings();
  const listed = !settings.folded.includes(away);
  const [folded, setFolded] = useState<ReadonlySet<string>>(new Set());
  const fold = (path: string, away: boolean) =>
    setFolded((now) => {
      if (now.has(path) === away) return now;
      const next = new Set(now);
      if (away) next.add(path);
      else next.delete(path);
      return next;
    });

  const changes = useRef<HTMLDivElement>(null);
  const [reached, setReached] = useState<string>();
  const top = files.some((file) => file.path === reached)
    ? reached
    : files[0]?.path;
  // The list shows the file that it marks.
  const list = useRef<HTMLElement>(null);
  useEffect(() => {
    list.current
      ?.querySelector("[aria-current]")
      ?.scrollIntoView?.({ block: "nearest" });
  }, [top]);
  // The file that was gone to from the list, until the changes have
  // scrolled to it: it may be too near the end to reach the top.
  const went = useRef(false);
  const go = (path: string, index: number) => {
    fold(path, false);
    setReached(path);
    const area = changes.current!;
    const from = area.scrollTop;
    area.scrollTop = (area.children[index] as HTMLElement).offsetTop;
    went.current = area.scrollTop !== from;
  };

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
          {files.length > 0 && (
            <IconButton
              label="Files"
              glyph={List}
              pressed={listed}
              onClick={() =>
                change({
                  folded: listed
                    ? [...settings.folded, away]
                    : settings.folded.filter((name) => name !== away),
                })
              }
            />
          )}
          <PanelTools name="changes" />
        </span>
      </header>
      {files.length === 0 ? (
        <p className={styles.none}>No changes</p>
      ) : (
        <div className={styles.body}>
          {listed && (
            <nav ref={list} className={styles.files} aria-label="Files">
              {files.map((file, index) => (
                <button
                  key={file.path}
                  type="button"
                  title={file.path}
                  aria-current={file.path === top || undefined}
                  onClick={() => go(file.path, index)}
                >
                  <Named file={file} />
                </button>
              ))}
            </nav>
          )}
          <div
            ref={changes}
            className={styles.changed}
            onScroll={({ currentTarget: area }) => {
              if (went.current) {
                went.current = false;
                return;
              }
              const at = [...area.children].findLastIndex(
                (file) => (file as HTMLElement).offsetTop <= area.scrollTop + 1,
              );
              setReached(files[Math.max(at, 0)]?.path);
            }}
          >
            {files.map((file) => (
              <details
                key={file.path}
                open={!folded.has(file.path)}
                onToggle={({ currentTarget: { open } }) =>
                  fold(file.path, !open)
                }
              >
                <summary title={file.path}>
                  <Icon glyph={ChevronRight} size={14} />
                  <Named file={file} />
                </summary>
                {!folded.has(file.path) && (
                  <div className={styles.lines}>
                    <Diff parts={file.parts} flat />
                  </div>
                )}
              </details>
            ))}
          </div>
        </div>
      )}
    </section>
  );
}

// A file by its name, with the folder that it is in, and how many lines
// its change puts in and takes out.
function Named({ file: { path, added, removed } }: { file: Changed }) {
  const name = path.lastIndexOf("/") + 1;
  return (
    <>
      <Icon glyph={FileCode} />
      <span className={styles.name}>{path.slice(name)}</span>
      {/* A folder that does not fit is cut at its beginning. */}
      <span className={styles.folder} dir="rtl">
        <bdi>{path.slice(0, Math.max(name - 1, 0))}</bdi>
      </span>
      <Counts added={added} removed={removed} />
    </>
  );
}
