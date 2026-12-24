import { useCallback, useLayoutEffect, useRef } from "react";

// A ref for an element that calls seen whenever the element comes into
// view, as when what scrolls it reaches it, or as many pixels before.
export function useSeen(seen: () => void, before = 0) {
  const latest = useRef(seen);
  useLayoutEffect(() => {
    latest.current = seen;
  });
  return useCallback(
    (element: Element | null) => {
      if (!element || typeof IntersectionObserver === "undefined") return;
      const observer = new IntersectionObserver(
        (entries) => {
          if (entries.some((entry) => entry.isIntersecting)) latest.current();
        },
        { scrollMargin: `${before}px` },
      );
      observer.observe(element);
      return () => observer.disconnect();
    },
    [before],
  );
}
