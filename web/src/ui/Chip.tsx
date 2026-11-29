import type { ReactNode } from "react";

// Chip is a small state label in the state's color.
export function Chip({
  tone,
  children,
}: {
  tone: string;
  children: ReactNode;
}) {
  return <span className={`chip st-${tone}`}>{children}</span>;
}
