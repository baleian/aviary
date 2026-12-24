import type { LucideIcon } from "lucide-react";
import type { ComponentProps } from "react";
import { Icon } from "./Icon.tsx";
import styles from "./IconButton.module.css";
import { Tooltip } from "./Tooltip.tsx";

// A button that shows an icon alone, with the name of what it does, which
// is under it unless side says otherwise, and the keys that do the same.
// pressed tells whether what it turns on and off is on.
export function IconButton({
  label,
  glyph,
  keys,
  pressed,
  side,
  ...props
}: {
  label: string;
  glyph: LucideIcon;
  keys?: string;
  pressed?: boolean;
  side?: "bottom" | "right" | "top";
} & Omit<ComponentProps<"button">, "children" | "className">) {
  return (
    <Tooltip label={label} side={side} keys={keys}>
      <button
        type="button"
        {...props}
        className={styles.button}
        aria-pressed={pressed}
      >
        <Icon glyph={glyph} />
      </button>
    </Tooltip>
  );
}
