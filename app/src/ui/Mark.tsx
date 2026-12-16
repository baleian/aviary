import type { CSSProperties } from "react";
import styles from "./Mark.module.css";

// A stable plumage for each agent, including before its details load.
// The compact version uses the same colors behind the initial.
const plumage = [
  ["#268df4", "#095ec6"],
  ["#1baba0", "#076e72"],
  ["#f68c4e", "#c44c26"],
  ["#e97695", "#ab3666"],
  ["#46afdb", "#137baf"],
  ["#90ae43", "#43712c"],
  ["#7291ce", "#355993"],
  ["#ffc53d", "#bb760b"],
] as const;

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
  const [body, wing] = plumage[hash % plumage.length]!;
  const kind = (hash >>> 5) % 4;
  const initial = [...name.trim()][0];
  return (
    <span
      aria-hidden
      className={small ? styles.small : styles.mark}
      data-large={large || undefined}
      style={{ "--body": body, "--wing": wing } as CSSProperties}
    >
      {small ? (
        initial
      ) : (
        <svg width="100%" height="100%" viewBox="0 0 48 48">
          <title>{initial}</title>
          {kind === 0 ? (
            <>
              <path
                d="M10 10 20 15Q24 14 28 15L38 10V27a14 14 0 1 1-28 0Z"
                fill={body}
              />
              <path
                d="M10 20Q23 22 24 41Q10 40 10 27ZM38 20Q25 22 24 41Q38 40 38 27Z"
                fill={wing}
              />
              {[18, 30].map((x) => (
                <g key={x}>
                  <circle cx={x} cy="23" r="6.5" fill="#fff" />
                  <circle cx={x} cy="23" r="2.6" fill="#252033" />
                </g>
              ))}
              <path d="m20 28 4 5 4-5-4-4Z" fill="#ffbe44" />
            </>
          ) : (
            <>
              <path d="M17 27 4 24l6 8-4 4h15Z" fill={wing} />
              {kind === 1 && <path d="M20 15 15 6l9 5 1-6 6 10Z" fill={wing} />}
              <path
                d="M10 28q6-1 7-8a10 10 0 0 1 20 0v5a14 14 0 0 1-27 3"
                fill={body}
              />
              {kind === 2 ? (
                <>
                  <path d="M26 14h9q8 1 8 11l-9-2v5h-8Z" fill="#ffb332" />
                  <path d="M30 14v9a6 6 0 0 1-12 0V20q1-6 7-6Z" fill="white" />
                </>
              ) : (
                <>
                  <path d="m35 17 9 4-9 4Z" fill="#ffac24" />
                  <path
                    d="M37 23a14 14 0 0 1-16 16Q24 23 37 23"
                    fill="white"
                    opacity=".82"
                  />
                </>
              )}
              <path
                d={
                  kind === 3
                    ? "M26 25Q6 27 7 13q11-1 19 12"
                    : "M25 24Q15 20 8 31q13 7 17-7"
                }
                fill={wing}
              />
              <circle
                cx={kind === 2 ? 25 : 30}
                cy="18.5"
                r="2.4"
                fill="#211d33"
              />
            </>
          )}
        </svg>
      )}
    </span>
  );
}
