import { Check, Copy } from "lucide-react";
import { useCopy } from "./copy.ts";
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
  const [copied, copy] = useCopy();
  return (
    <IconButton
      label={copied ? "Copied" : what ? `Copy the ${what}` : "Copy"}
      glyph={copied ? Check : Copy}
      onClick={() => copy(typeof text === "string" ? text : text())}
    />
  );
}
