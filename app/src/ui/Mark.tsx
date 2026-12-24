import type { CSSProperties } from "react";
import styles from "./Mark.module.css";

// The hues of the marks, apart from those that say how something is.
const hues = [250, 285, 318, 350, 48, 125, 158, 192, 222];

// The mark of an agent: the letters that its name begins with, in a hue
// that the name decides, so that both are the same before the agent loads.
export function Mark({
  name,
  small = false,
  large = false,
}: {
  name: string;
  small?: boolean;
  large?: boolean;
}) {
  let hash = 0;
  for (const letter of name)
    hash = (Math.imul(hash, 31) + letter.codePointAt(0)!) >>> 0;
  return (
    <span
      aria-hidden
      className={styles.mark}
      data-size={small ? "small" : large ? "large" : undefined}
      style={{ "--hue": hues[hash % hues.length] } as CSSProperties}
    >
      {initials(name)}
    </span>
  );
}

// The first letters of the first two words, or the first two of the only
// one.
function initials(name: string): string {
  const [first = "", second] = name.split(/[^\p{L}\p{N}]+/u).filter(Boolean);
  const letters = [...first];
  return second
    ? `${letters[0]}${[...second][0]}`
    : letters.slice(0, 2).join("");
}
