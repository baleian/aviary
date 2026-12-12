import { useId } from "react";

// The icon of Aviary: an A, and the wing that crosses it.
export function Logo({ size = 22 }: { size?: number }) {
  const id = useId().replaceAll(":", "");
  const wing = "M9 39Q18 25 44 22.5Q33 39.5 9 39Z";
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 48 48"
      role="img"
      aria-label="Aviary"
    >
      <defs>
        <linearGradient id={`${id}-sky`} x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stopColor="#2E90FA" />
          <stop offset="1" stopColor="#0A5FD6" />
        </linearGradient>
        <mask
          id={`${id}-cut`}
          maskUnits="userSpaceOnUse"
          x="0"
          y="0"
          width="48"
          height="48"
        >
          <rect width="48" height="48" fill="#fff" />
          <path
            d={wing}
            fill="#000"
            stroke="#000"
            strokeWidth="3.4"
            strokeLinejoin="round"
          />
        </mask>
      </defs>
      <rect width="48" height="48" rx="13" fill={`url(#${id}-sky)`} />
      <svg x="8.5" y="8" width="30" height="30" viewBox="0 0 48 48">
        <path
          d="M24 9 40 40"
          fill="none"
          stroke="#fff"
          strokeWidth="8"
          strokeLinecap="round"
          mask={`url(#${id}-cut)`}
        />
        <path d={wing} fill="#FFC53D" />
        <path
          d="M8 40 24 9"
          fill="none"
          stroke="#fff"
          strokeWidth="8"
          strokeLinecap="round"
        />
      </svg>
    </svg>
  );
}
