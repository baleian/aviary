import { useCallback, useState } from "react";

// A ref for an element, and whether the element is as wide as width, in
// pixels, which it is not before it is laid out.
export function useRoom(width: number) {
  const [roomy, setRoomy] = useState(false);
  const ref = useCallback(
    (element: Element | null) =>
      watched(element, (now) => setRoomy(now >= width)),
    [width],
  );
  return [ref, roomy] as const;
}

// A ref for an element, and how wide the element is, in pixels: 0 before it
// is laid out.
export function useWidth() {
  const [width, setWidth] = useState(0);
  const ref = useCallback(
    (element: Element | null) =>
      watched(element, (now) => setWidth(Math.round(now))),
    [],
  );
  return [ref, width] as const;
}

function watched(element: Element | null, changed: (width: number) => void) {
  if (!element) return;
  const observer = new ResizeObserver(([entry]) => {
    if (entry) changed(entry.contentRect.width);
  });
  observer.observe(element);
  return () => observer.disconnect();
}
