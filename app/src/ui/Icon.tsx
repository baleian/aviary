import type { LucideIcon } from "lucide-react";

// An icon of the one set that the app draws with: 16px, in a stroke of
// 1.5px at any size.
export function Icon({
  glyph: Glyph,
  size = 16,
}: {
  glyph: LucideIcon;
  size?: number;
}) {
  return (
    <Glyph size={size} strokeWidth={1.5} absoluteStrokeWidth aria-hidden />
  );
}
