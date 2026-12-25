import { Tooltip as Base } from "@base-ui/react/tooltip";
import type { ReactElement } from "react";
import styles from "./Caption.module.css";

// Says over a picture, as a bird or a mark, what it stands for, and in a
// note how that is. A person goes over many of them to find one, so it is
// there at once, where the name of a control waits for the pointer to rest.
export function Caption({
  name,
  note,
  children,
}: {
  name: string;
  note?: string;
  children: ReactElement;
}) {
  return (
    <Base.Root disableHoverablePopup>
      <Base.Trigger
        delay={0}
        render={children}
        aria-label={note ? `${name} · ${note}` : name}
      />
      <Base.Portal>
        <Base.Positioner side="top" sideOffset={4}>
          <Base.Popup className={styles.caption}>
            <b>{name}</b>
            {note}
          </Base.Popup>
        </Base.Positioner>
      </Base.Portal>
    </Base.Root>
  );
}
