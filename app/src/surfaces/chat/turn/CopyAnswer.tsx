import { Check, Copy } from "lucide-react";
import { useCopy } from "../../../ui/copy.ts";
import { Icon } from "../../../ui/Icon.tsx";
import { Tooltip } from "../../../ui/Tooltip.tsx";
import styles from "./TurnView.module.css";

// Copies what the agent said last, or what names, which was said to it.
export function CopyAnswer({
  answer,
  what,
}: {
  answer: string;
  what?: string;
}) {
  const [copied, copy] = useCopy();
  const label = copied ? "Copied" : what ? `Copy the ${what}` : "Copy";
  return (
    <Tooltip label={label}>
      <button
        type="button"
        className={styles.act}
        aria-label={label}
        onClick={() => copy(answer)}
      >
        <Icon glyph={copied ? Check : Copy} size={14} />
      </button>
    </Tooltip>
  );
}
