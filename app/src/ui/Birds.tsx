import styles from "./Birds.module.css";

// Each stands on a line at 33.5 of its 40 by 40, over which its tail hangs.
const poses = {
  upright: {
    body: "M34.8 9.8L30.9 7.6C30 5 27.6 3.6 25 3.9C21.6 4.3 19.6 6.8 18.4 10C16.8 14.4 13.6 19.6 10.6 24.6L3.4 36.6C3 37.4 3.9 38 4.6 37.4L13.6 29.4C16.4 30 19.4 29.4 22 27.6C27 24.2 30.2 18.4 30.8 12Z",
    legs: "M19 28.4L19.6 33.5M22 27L23 33.5",
    wing: "M21.6 12.6C24 17.6 20.6 24.4 8.4 31C11.4 24.4 14.6 16.4 21.6 12.6Z",
  },
  leaning: {
    body: "M37.8 15L34.2 12.4C33.4 9.6 31 8 28.2 8.2C25 8.5 22.8 10.4 20.4 12.6C17 15.6 12.6 17.2 8.6 18.4L1.2 20.4C.3 20.7 .4 21.9 1.3 22L11.4 22.8C14 26 18 27.6 22.4 27C28.6 26.2 33.4 22 34.4 16.6Z",
    legs: "M19.6 26.6L20.4 33.5M23.4 26L24.6 33.5",
    wing: "M25.6 14.2C26.4 19.6 19.4 24 7 21.2C13 19.4 18.2 14.4 25.6 14.2Z",
  },
  looking: {
    body: "M14.6 9.6L18.6 7.4C19.6 4.8 22 3.4 24.6 3.8C28 4.3 29.8 7.2 29.9 11C30.1 18 27.4 24 22 27.6C19.4 29.4 16.4 30 13.6 29.4L4.6 37.4C3.9 38 3 37.4 3.4 36.6L10.6 24.6C13.4 20 16.6 16.4 18.8 12Z",
    legs: "M19 28.4L19.6 33.5M22 27L23 33.5",
    wing: "M23.4 14C24.6 19 20.4 25 8.4 31C11.4 24.6 16 17 23.4 14Z",
  },
};

// Birds on the upper edge of what is under them.
export function Perched({ className = "" }: { className?: string }) {
  return (
    <svg
      className={`${styles.birds} ${className}`}
      width="112"
      height="28"
      aria-hidden
    >
      <Bird pose="looking" x={12} y={23.5} />
      <Bird pose="leaning" x={40} y={23.5} turned />
      <Bird pose="upright" x={94} y={23.5} canary />
    </svg>
  );
}

// Birds on a wire, where there is nothing to show.
export function Wire() {
  return (
    <svg
      className={`${styles.birds} ${styles.wire}`}
      width="300"
      height="52"
      aria-hidden
    >
      <path d="M0 32Q150 56 300 32" />
      <Bird pose="looking" x={104} y={42.9} />
      <Bird pose="upright" x={142} y={44} canary />
      <Bird pose="leaning" x={204} y={42.5} turned />
    </svg>
  );
}

function Bird({
  pose,
  x,
  y,
  turned,
  canary,
}: {
  pose: keyof typeof poses;
  x: number;
  y: number;
  turned?: boolean;
  canary?: boolean;
}) {
  const { body, legs, wing } = poses[pose];
  return (
    <g
      className={canary ? styles.canary : styles.bird}
      transform={`translate(${x} ${y}) scale(${turned ? -0.7 : 0.7} 0.7) translate(-20 -33.5)`}
    >
      <path d={legs} fill="none" stroke="currentColor" strokeLinecap="round" />
      <path d={body} fill="currentColor" />
      {canary && <path d={wing} fill="var(--canary)" />}
    </g>
  );
}
