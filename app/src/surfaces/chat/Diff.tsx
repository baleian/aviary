import type { Change } from "./change.ts";
import styles from "./Diff.module.css";

// How many lines a change puts in and takes out.
export function Counts({ added, removed }: { added: number; removed: number }) {
  return (
    <span className={styles.counts}>
      <span className={styles.added}>+{added}</span>{" "}
      <span className={styles.removed}>−{removed}</span>
    </span>
  );
}

// The change of a file: the lines that it takes out and puts in, with the
// lines around them.
export function Diff({ parts }: Pick<Change, "parts">) {
  return (
    <div className={styles.diff}>
      {parts.map((part, index) => (
        <div key={part.at} className={styles.part}>
          {index > 0 && <div className={styles.gap} />}
          {part.lines.map(({ sign, number, text }, at) => (
            <div key={at} className={styles.line} data-sign={sign}>
              <span className={styles.number}>{number}</span>
              <span className={styles.sign}>{sign === "-" ? "−" : sign}</span>
              <span>{text}</span>
            </div>
          ))}
        </div>
      ))}
    </div>
  );
}
