import { Tooltip as Base } from "@base-ui/react/tooltip";
import type { ReactElement } from "react";
import styles from "./Tooltip.module.css";

// Names a control that shows only an icon: beside it while the pointer
// rests on it or the keyboard is on it, and to those who do not see it.
// keys are the keys that do what the control does.
export function Tooltip({
  label,
  side = "bottom",
  keys,
  children,
}: {
  label: string;
  side?: "bottom" | "right" | "top";
  keys?: string;
  children: ReactElement;
}) {
  return (
    <Base.Root>
      <Base.Trigger render={children} aria-label={label} />
      <Base.Portal>
        <Base.Positioner side={side} sideOffset={6}>
          <Base.Popup className={styles.tooltip}>
            {label}
            {keys && <kbd>{keys}</kbd>}
          </Base.Popup>
        </Base.Positioner>
      </Base.Portal>
    </Base.Root>
  );
}
