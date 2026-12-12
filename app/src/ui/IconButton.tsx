import type { LucideIcon } from "lucide-react";
import type { ComponentProps } from "react";
import { Icon } from "./Icon.tsx";
import styles from "./IconButton.module.css";
import { Tooltip } from "./Tooltip.tsx";

// A button that shows an icon alone, with the name of what it does, which
// is under it unless side says otherwise. pressed tells whether what it
// turns on and off is on.
export function IconButton({
  label,
  glyph,
  pressed,
  side,
  ...props
}: {
  label: string;
  glyph: LucideIcon;
  pressed?: boolean;
  side?: "bottom" | "right";
} & Omit<ComponentProps<"button">, "children" | "className">) {
  return (
    <Tooltip label={label} side={side}>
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
