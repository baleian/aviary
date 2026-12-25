import { ChevronRight, FileDiff } from "lucide-react";
import type { Turn } from "../../../client/api.ts";
import { Icon } from "../../../ui/Icon.tsx";
import { useNear } from "../files/shown.ts";
import { above, inWorkspace, nameOf } from "../sandbox/paths.ts";
import styles from "./Changed.module.css";
import { Counts } from "./Diff.tsx";
import { type Sum, useSum } from "./sum.ts";

// How many files are named before the others are counted.
const few = 3;

// What a turn that has ended changed, which shows its changes beside the
// conversation as it is pressed: one file by its name, or how many they are
// with the names of the first.
export function Changed({
  session,
  turn,
  reviewed,
  onReview,
}: {
  session: string;
  turn: Turn;
  reviewed: boolean;
  onReview: (turn: string) => void;
}) {
  const [seen, near] = useNear();
  const sum = useSum(session, turn, near);
  if (!sum) return <i ref={seen} className={styles.unread} />;
  const { paths, files, lines } = sum;
  const alone = files.length === 1;
  return (
    <button
      type="button"
      className={styles.changed}
      data-alone={alone || undefined}
      title={paths.join("\n")}
      aria-pressed={reviewed}
      onClick={() => onReview(turn.id)}
    >
      <span className={styles.head}>
        <Icon glyph={FileDiff} />
        <b>
          {alone ? nameOf(files[0]!.path) : `${files.length} files changed`}
        </b>
        {lines && <Counts {...lines} />}
        <Icon glyph={ChevronRight} size={14} />
      </span>
      {!alone &&
        files.slice(0, few).map((file) => <File key={file.path} file={file} />)}
      {files.length > few && (
        <span className={styles.more}>and {files.length - few} more</span>
      )}
    </button>
  );
}

function File({ file }: { file: Sum["files"][number] }) {
  return (
    <span className={styles.file}>
      <span>{nameOf(file.path)}</span>
      <small>{above(inWorkspace(file.path))}</small>
      {!file.incomplete && <Counts added={file.added} removed={file.removed} />}
    </span>
  );
}
