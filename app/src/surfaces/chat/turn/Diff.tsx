import { memo } from "react";
import { type Change, type Line, sides } from "./change.ts";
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
// lines around them, and their numbers if the place of the change in the
// file is known. In a box that scrolls, or flat for what holds it to
// scroll. split draws what was beside what is, whose lines always wrap,
// unless the file has only one of them, as one that is new. The lines of a
// change that stays the same are drawn once.
export const Diff = memo(function Diff({
  parts,
  summary,
  incomplete,
  flat = false,
  wrap = false,
  split = false,
}: Pick<Change, "parts" | "summary" | "incomplete"> & {
  flat?: boolean;
  wrap?: boolean;
  split?: boolean;
}) {
  const numbered = parts.some((part) => part.at !== undefined);
  const lines = parts.flatMap((part) => part.lines);
  const both = (["+", "-"] as const).every((one) =>
    lines.some(({ sign }) => sign !== one && sign !== "\\"),
  );
  const sided =
    split && both ? sides(parts.map((part) => part.lines)) : undefined;
  return (
    <div
      className={flat ? styles.flat : styles.diff}
      data-numbered={numbered || undefined}
      data-wrap={wrap || split || undefined}
    >
      {summary && (
        <p>
          {summary}
          {incomplete && " · Line changes unavailable"}
        </p>
      )}
      {parts.map((part, index) => (
        <div key={index} className={styles.part}>
          {index > 0 && (
            <div className={styles.gap} aria-hidden>
              ⋯
            </div>
          )}
          {sided
            ? sided[index]!.map((row, at) => (
                <div key={at} className={styles.row}>
                  {row.map((line, side) =>
                    line ? (
                      <Drawn key={side} line={line} numbered={numbered} />
                    ) : (
                      <div key={side} className={styles.absent} />
                    ),
                  )}
                </div>
              ))
            : part.lines.map((line, at) => (
                <Drawn key={at} line={line} numbered={numbered} />
              ))}
        </div>
      ))}
    </div>
  );
});

function Drawn({
  line: { sign, number, text },
  numbered,
}: {
  line: Line;
  numbered: boolean;
}) {
  return (
    <div className={styles.line} data-sign={sign}>
      {numbered && <span className={styles.number}>{number}</span>}
      <span className={styles.sign}>{sign === "-" ? "−" : sign}</span>
      <span>{text}</span>
    </div>
  );
}
