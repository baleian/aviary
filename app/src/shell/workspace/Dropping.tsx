import { GripVertical } from "lucide-react";
import { useLayoutEffect, useState } from "react";
import { createPortal } from "react-dom";
import { Icon } from "../../ui/Icon.tsx";
import { type Target, targetAt } from "./drop.ts";
import styles from "./Dropping.module.css";
import type { Box, Layout } from "./layout.ts";

// What shows while a panel is dragged, by the boxes that the panels were
// in as it began: where it would go, and its title at the pointer. It goes there as the pointer lets go, and stays where it was
// if it would go nowhere, or Escape is pressed.
export function Dropping({
  layout,
  name,
  boxes,
  x,
  y,
  title,
  onDrop,
  onEnd,
}: {
  layout: Layout;
  name: string;
  boxes: Record<string, Box>;
  x: number;
  y: number;
  title: string;
  onDrop: (target: Target) => void;
  onEnd: () => void;
}) {
  const [at, setAt] = useState({ x, y });
  const found = targetAt(layout, boxes, name, at.x, at.y);
  useLayoutEffect(() => {
    const moved = (event: globalThis.PointerEvent) =>
      setAt({ x: event.clientX, y: event.clientY });
    const up = (event: globalThis.PointerEvent) => {
      const found = targetAt(layout, boxes, name, event.clientX, event.clientY);
      if (found) onDrop(found.target);
      else onEnd();
    };
    const pressed = (event: KeyboardEvent) => {
      if (event.key !== "Escape") return;
      event.preventDefault();
      event.stopPropagation();
      onEnd();
    };
    addEventListener("pointermove", moved);
    addEventListener("pointerup", up);
    addEventListener("pointercancel", onEnd);
    addEventListener("blur", onEnd);
    addEventListener("keydown", pressed, true);
    return () => {
      removeEventListener("pointermove", moved);
      removeEventListener("pointerup", up);
      removeEventListener("pointercancel", onEnd);
      removeEventListener("blur", onEnd);
      removeEventListener("keydown", pressed, true);
    };
  }, [layout, name, boxes, onDrop, onEnd]);
  return createPortal(
    <div className={styles.dropping} aria-hidden>
      {found && (
        <div
          // Each place shows anew.
          key={`${found.target.at.join(".")} ${found.target.side}`}
          className={styles.place}
          data-line={found.line || undefined}
          style={{
            left: found.box.left,
            top: found.box.top,
            width: found.box.width,
            height: found.box.height,
          }}
        />
      )}
      <div
        className={styles.dragged}
        // Beside the pointer, and in the window at its edges.
        style={{
          translate: `min(${at.x + 12}px, 100vw - 100% - 8px) min(${at.y + 12}px, 100vh - 100% - 8px)`,
        }}
      >
        <Icon glyph={GripVertical} />
        {title}
      </div>
    </div>,
    document.body,
  );
}
