import { ArrowUp, Square } from "lucide-react";
import { useLayoutEffect, useRef, useState } from "react";
import { Icon } from "../../ui/Icon.tsx";
import { Tooltip } from "../../ui/Tooltip.tsx";
import styles from "./Composer.module.css";

// Where the person writes to the agent. Enter sends, and with Shift it
// begins a line. A message that was not taken comes back to be sent again,
// with why. running is whether a turn can be stopped.
export function Composer({
  agent,
  running,
  onSend,
  onStop,
}: {
  agent: string;
  running: boolean;
  onSend: (text: string) => Promise<void>;
  onStop: () => void;
}) {
  const [text, setText] = useState("");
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
    >
      {refused && <p className={styles.refused}>Not sent: {refused}</p>}
      <textarea
        ref={field}
        rows={1}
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
        {running && (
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
