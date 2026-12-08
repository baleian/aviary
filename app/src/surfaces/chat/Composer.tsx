import { ArrowUp, Square } from "lucide-react";
import {
  type ReactNode,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import type { Draft } from "../../shell/queries.ts";
import { Icon } from "../../ui/Icon.tsx";
import { Tooltip } from "../../ui/Tooltip.tsx";
import styles from "./Composer.module.css";

// Where the person writes to the agent. Enter sends, and with Shift it
// begins a line. A message that was not taken comes back to be sent again,
// with why. onStop stops the turn that runs, if one does. lead is what the
// row under the field begins with, and rows how many lines the field has
// before anything is written. The field begins with what draft has, and
// draft keeps what is written until it is sent.
export function Composer({
  agent,
  onSend,
  onStop,
  lead,
  rows = 1,
  draft,
}: {
  agent: string;
  onSend: (text: string) => Promise<void>;
  onStop?: () => void;
  lead?: ReactNode;
  rows?: number;
  draft: Draft;
}) {
  const [text, setText] = useState(draft.read);
  useEffect(() => draft.write(text), [draft, text]);
  const [refused, setRefused] = useState<string>();
  const field = useRef<HTMLTextAreaElement>(null);

  // As tall as what is written, up to where the field scrolls.
  useLayoutEffect(() => {
    const area = field.current!;
    area.style.height = "auto";
    area.style.height = `${area.scrollHeight}px`;
  }, [text]);

  const send = async () => {
    const message = text.trim();
    if (!message) return;
    setText("");
    setRefused(undefined);
    try {
      await onSend(message);
    } catch (error) {
      setText((written) => written || message);
      setRefused(error instanceof Error ? error.message : String(error));
    }
  };

  return (
    <form
      className={styles.composer}
      onSubmit={(event) => {
        event.preventDefault();
        void send();
      }}
      // A press beside the field, where no control is, is one on the field.
      // A press in what the form opens elsewhere, as a menu, is not.
      onMouseDown={(event) => {
        const pressed = event.target as Element;
        if (!event.currentTarget.contains(pressed)) return;
        if (pressed.closest("button, textarea")) return;
        event.preventDefault();
        field.current?.focus();
      }}
    >
      {refused && <p className={styles.refused}>Not sent: {refused}</p>}
      <textarea
        ref={field}
        rows={rows}
        value={text}
        placeholder={`Message ${agent}`}
        aria-label={`Message ${agent}`}
        onChange={(event) => setText(event.target.value)}
        onKeyDown={(event) => {
          // Not the Enter that ends the composition of a syllable.
          const composing =
            event.nativeEvent.isComposing || event.keyCode === 229;
          if (event.key === "Enter" && !event.shiftKey && !composing) {
            event.preventDefault();
            void send();
          }
        }}
      />
      <div className={styles.row}>
        {lead}
        <span className={styles.space} />
        {onStop && (
          <Tooltip label="Stop">
            <button type="button" className={styles.stop} onClick={onStop}>
              <Icon glyph={Square} size={10} />
            </button>
          </Tooltip>
        )}
        <Tooltip label="Send">
          <button type="submit" className={styles.send} disabled={!text.trim()}>
            <Icon glyph={ArrowUp} />
          </button>
        </Tooltip>
      </div>
    </form>
  );
}
