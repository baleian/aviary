import styles from "./Wings.module.css";

// Two strokes that beat like wings, while an agent works.
export function Wings({ size = 20 }: { size?: number }) {
  return (
    <svg
      className={styles.wings}
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2.2"
      strokeLinecap="round"
      aria-hidden
    >
      <g>
        <path d="M12 13.5Q8.6 7.4 2.2 8.2" />
        <path d="M12 13.5Q15.4 7.4 21.8 8.2" />
      </g>
    </svg>
  );
}
