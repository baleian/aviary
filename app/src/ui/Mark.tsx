import styles from "./Mark.module.css";
import { shown, usePlumage } from "./plumage.ts";

// The mark of an agent where there is no room for its bird: the feathers of
// a folded wing, in the two colors that its plumage has most of. They beat
// while it works. Without a name they are in the ink of what is around them.
export function Mark({
  name,
  look,
  size = 16,
  busy = false,
}: {
  name?: string;
  // What to draw in place of what the agent of the name is.
  look?: string;
  size?: number;
  busy?: boolean;
}) {
  const { species, turned } = usePlumage(name, look);
  const [upper, lower] =
    name === undefined && look === undefined ? [] : species.tones;
  return (
    <svg
      className={styles.mark}
      data-busy={busy || undefined}
      width={size}
      height={size}
      viewBox="0 0 20 20"
      aria-hidden
    >
      <path
        d="M1.2 13.2Q4.2 2.2 17.2 2Q15.8 13 1.2 13.2Z"
        fill={upper ? shown(upper, turned) : "currentColor"}
      />
      <path
        d="M3.2 18.4Q6.6 9.4 19 7.2Q16.6 18.4 3.2 18.4Z"
        fill={lower ? shown(lower, turned) : "currentColor"}
        opacity={lower ? undefined : 0.5}
      />
    </svg>
  );
}
