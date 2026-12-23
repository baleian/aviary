import { Check, Copy } from "lucide-react";
import { useCopy } from "../../../ui/copy.ts";
import { Icon } from "../../../ui/Icon.tsx";
import { Tooltip } from "../../../ui/Tooltip.tsx";
import styles from "./TurnView.module.css";

// Copies what the agent said last.
export function CopyAnswer({ answer }: { answer: string }) {
  const [copied, copy] = useCopy();
  return (
    <Tooltip label={copied ? "Copied" : "Copy"}>
      <button type="button" className={styles.act} onClick={() => copy(answer)}>
        <Icon glyph={copied ? Check : Copy} size={12} />
      </button>
    </Tooltip>
  );
}
