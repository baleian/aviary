import { Check, Copy } from "lucide-react";
import { useEffect, useState } from "react";
import { IconButton } from "./IconButton.tsx";

// Copies a text, and says for a moment that it did. what names the text
// where it is not plain which, as in "Copy the address". A text that is
// read when it is copied is given as what reads it.
export function CopyButton({
  text,
  what,
}: {
  text: string | (() => string);
  what?: string;
}) {
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    if (!copied) return;
    const timer = setTimeout(() => setCopied(false), 1500);
    return () => clearTimeout(timer);
  }, [copied]);
  return (
    <IconButton
      label={copied ? "Copied" : what ? `Copy the ${what}` : "Copy"}
      glyph={copied ? Check : Copy}
      onClick={() =>
        void navigator.clipboard
          .writeText(typeof text === "string" ? text : text())
          .then(() => setCopied(true))
      }
    />
  );
}
