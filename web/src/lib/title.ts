import { useEffect } from "react";

// useTitle sets the document title: "Projects · Aviary".
export function useTitle(...parts: (string | undefined)[]) {
  const title = [...parts, "Aviary"].filter(Boolean).join(" · ");
  useEffect(() => {
    document.title = title;
  }, [title]);
}
