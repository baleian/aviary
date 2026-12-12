import { useCallback, useEffect, useState } from "react";

// Copies a text to the clipboard, and tells for a moment after that it did.
export function useCopy(): [copied: boolean, copy: (text: string) => void] {
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    if (!copied) return;
    const timer = setTimeout(() => setCopied(false), 1500);
    return () => clearTimeout(timer);
  }, [copied]);
  const copy = useCallback(
    (text: string) =>
      void navigator.clipboard.writeText(text).then(() => setCopied(true)),
    [],
  );
  return [copied, copy];
}
