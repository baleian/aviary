import { type ReactNode, useId } from "react";
import styles from "./Logo.module.css";

// The wing that crosses the A, in the units of the name.
const wing = "M12.6 127.4Q34.9 92.7 99.3 86.4Q72.1 128.5 12.6 127.4Z";

// The icon of the app: the A of its name, on its navy.
export function Tile({ size = 40 }: { size?: number }) {
  return (
    <span className={styles.tile} style={{ width: size, height: size }}>
      <Drawn viewBox="-2 38 107 104" height={size * 0.54} />
    </span>
  );
}

// The name, in strokes like those of its A.
export function Wordmark({ height = 23 }: { height?: number }) {
  return (
    <Drawn viewBox="-2 36 437 142" height={height}>
      <path d="M113.8 80L139.6 130L165.4 80M195.4 80L195.4 130M282.4 80L282.4 130M322.4 80L322.4 130M322.4 105A23 23 0 0 1 345.4 80h3M371.4 80L397.2 130M423 80L397.2 130L378.6 166" />
      <circle cx="257.4" cy="105" r="25" />
      <circle cx="195.4" cy="49" r="11.5" fill="currentColor" stroke="none" />
    </Drawn>
  );
}

// The A, with what is after it. Its wing comes from behind the left leg
// and breaks through the right one, which is cut around it.
function Drawn({
  viewBox,
  height,
  children,
}: {
  viewBox: string;
  height: number;
  children?: ReactNode;
}) {
  const cut = useId().replaceAll(":", "");
  return (
    <svg viewBox={viewBox} height={height} role="img" aria-label="Aviary">
      <mask
        id={cut}
        maskUnits="userSpaceOnUse"
        x="-2"
        y="2"
        width="437"
        height="176"
      >
        <rect x="-2" y="2" width="437" height="176" fill="#fff" />
        <path d={wing} stroke="#000" strokeWidth="8.8" strokeLinejoin="round" />
      </mask>
      <g
        fill="none"
        stroke="currentColor"
        strokeWidth="20"
        strokeLinecap="round"
        strokeLinejoin="round"
      >
        <path d="M51.3 50L92.6 130" mask={`url(#${cut})`} />
        <path d={wing} fill="#ffc53d" stroke="none" />
        <path d="M10 130L51.3 50" />
        {children}
      </g>
    </svg>
  );
}
