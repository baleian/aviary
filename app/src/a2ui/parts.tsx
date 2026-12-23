import {
  CatchBoundary,
  type ErrorComponentProps,
} from "@tanstack/react-router";
import { Image as Picture, TriangleExclamationPoint } from "lucide-react";
import type { ReactNode } from "react";
import { Icon as Glyph } from "../ui/Icon.tsx";
import { useStanding } from "./standing.tsx";
import styles from "./surface.module.css";

// Broken tells that part of a surface could not be drawn as its agent drew
// it.
export function Broken({ reason }: { reason: string }) {
  return (
    <details className={styles.broken}>
      <summary>
        <Glyph glyph={TriangleExclamationPoint} size={14} />
        Part of this could not be shown
      </summary>
      <pre>{reason}</pre>
    </details>
  );
}

// Contained puts Broken in the place of a component that cannot be drawn, so
// that the rest of the surface and the page stay. The agent's next update
// draws the component again.
export function Contained({ children }: { children: ReactNode }) {
  const { version } = useStanding();
  return (
    <CatchBoundary getResetKey={() => version} errorComponent={NotDrawn}>
      {children}
    </CatchBoundary>
  );
}

function NotDrawn({ error }: ErrorComponentProps) {
  return (
    <Broken reason={error instanceof Error ? error.message : String(error)} />
  );
}

// What stands in for a picture, a video or a sound that is not loaded.
export function Missing({
  what,
  variant,
}: {
  what?: string;
  variant?: string;
}) {
  return (
    <div className={styles.missing} data-variant={variant}>
      <Glyph glyph={Picture} />
      {what && <span>{what}</span>}
    </div>
  );
}

// The first of what is wrong with an input, once a person has left it.
export function Wrong({
  shown,
  errors,
}: {
  shown: boolean;
  errors?: string[];
}) {
  if (!shown || !errors?.length) return null;
  return (
    <span className={styles.wrong} role="alert">
      {errors[0]}
    </span>
  );
}

// A word with a dot of its tone: how something is.
export function Word({ text, tone }: { text: string; tone?: string }) {
  return (
    <span className={styles.badge} data-tone={tone || "neutral"}>
      <i />
      {text}
    </span>
  );
}
