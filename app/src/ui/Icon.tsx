import type { LucideIcon } from "lucide-react";

// An icon of the one set that the app draws with: 16px, in a stroke that is
// as wide at any size. A bold one stands for a word by itself, as the check
// in a mark.
export function Icon({
  glyph: Glyph,
  size = 16,
  bold = false,
}: {
  glyph: LucideIcon;
  size?: number;
  bold?: boolean;
}) {
  return (
    <Glyph
      size={size}
      strokeWidth={bold ? 2.2 : 1.6}
      absoluteStrokeWidth
      aria-hidden
    />
  );
}
