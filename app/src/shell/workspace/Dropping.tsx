import { GripVertical, PanelsTopLeft } from "lucide-react";
import { useLayoutEffect, useState } from "react";
import { createPortal } from "react-dom";
import { Icon } from "../../ui/Icon.tsx";
import { type Target, targetAt } from "./drop.ts";
import styles from "./Dropping.module.css";
import type { Box, Layout } from "./layout.ts";

// Show the destination at the size the panel will have after the drop.
export function Dropping({
  layout,
  name,
  boxes,
  x,
  y,
  title,
  pointerId,
  forecast,
  onEnd,
}: {
  layout: Layout;
  name: string;
  boxes: Record<string, Box>;
  x: number;
  y: number;
  title: string;
  pointerId: number;
  forecast: (
    target: Target,
  ) => { box: Box; stacked: boolean; apply: () => void } | undefined;
  onEnd: () => void;
}) {
  const [at, setAt] = useState({ x, y });
  const found = targetAt(layout, boxes, name, at.x, at.y);
  const preview = found && forecast(found);
  useLayoutEffect(() => {
    const moved = (event: globalThis.PointerEvent) => {
      if (event.pointerId === pointerId)
        setAt({ x: event.clientX, y: event.clientY });
    };
    const up = (event: globalThis.PointerEvent) => {
      if (event.pointerId !== pointerId) return;
      const found = targetAt(layout, boxes, name, event.clientX, event.clientY);
      const plan = found && forecast(found);
      if (plan) plan.apply();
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
    addEventListener("resize", onEnd);
    addEventListener("keydown", pressed, true);
    return () => {
      removeEventListener("pointermove", moved);
      removeEventListener("pointerup", up);
      removeEventListener("pointercancel", onEnd);
      removeEventListener("blur", onEnd);
      removeEventListener("resize", onEnd);
      removeEventListener("keydown", pressed, true);
    };
  }, [layout, name, boxes, pointerId, forecast, onEnd]);
  return createPortal(
    <div className={styles.dropping} aria-hidden>
      {found && preview && (
        <div
          key={`${found.at.join(".")} ${found.side}`}
          className={styles.place}
          style={preview.box}
        >
          <span>
            {preview.stacked && <Icon glyph={PanelsTopLeft} />}
            {preview.stacked ? "Group as tabs" : title}
            <small>
              {Math.round(preview.box.width)} × {Math.round(preview.box.height)}
            </small>
          </span>
        </div>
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
        {found && preview && (
          <span>
            {preview.stacked
              ? "Tab"
              : { left: "Left", right: "Right", top: "Above", bottom: "Below" }[
                  found.side
                ]}
          </span>
        )}
      </div>
    </div>,
    document.body,
  );
}
