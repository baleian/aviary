import { useCallback, useState } from "react";

// A ref for an element, and whether the element is as wide as width, in
// pixels, which it is not before it is laid out.
export function useRoom(width: number) {
  const [roomy, setRoomy] = useState(false);
  const ref = useCallback(
    (element: Element | null) => {
      if (!element) return;
      const observer = new ResizeObserver(([entry]) =>
        setRoomy(!!entry && entry.contentRect.width >= width),
      );
      observer.observe(element);
      return () => observer.disconnect();
    },
    [width],
  );
  return [ref, roomy] as const;
}
