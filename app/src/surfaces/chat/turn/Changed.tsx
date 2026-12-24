import { ChevronRight, FileDiff } from "lucide-react";
import type { Turn } from "../../../client/api.ts";
import { Icon } from "../../../ui/Icon.tsx";
import { useNear } from "../files/shown.ts";
import { nameOf } from "../sandbox/paths.ts";
import styles from "./Changed.module.css";
import { Counts } from "./Diff.tsx";
import { useSum } from "./sum.ts";

// What a turn that has ended changed, which shows its changes beside the
// conversation as it is pressed.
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
  const { paths, lines } = sum;
  return (
    <button
      type="button"
      className={styles.changed}
      title={paths.join("\n")}
      aria-pressed={reviewed}
      onClick={() => onReview(turn.id)}
    >
      <Icon glyph={FileDiff} size={15} />
      <span>
        {paths.length === 1
          ? nameOf(paths[0]!)
          : `${paths.length} files changed`}
      </span>
      {lines && <Counts {...lines} />}
      <Icon glyph={ChevronRight} size={14} />
    </button>
  );
}
