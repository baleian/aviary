import { ArrowUp, Square } from "lucide-react";
import {
  type ReactNode,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import type { Sent } from "../../client/a2a.ts";
import type { Uploaded } from "../../client/api.ts";
import type { Draft } from "../../shell/queries.ts";
import { Icon } from "../../ui/Icon.tsx";
import { Tooltip } from "../../ui/Tooltip.tsx";
import styles from "./Composer.module.css";
import { useAttachments } from "./files/attachments.ts";
import { Attach, Attachments } from "./files/Attachments.tsx";

// Makes the field as tall as what it holds.
function fit(area: HTMLTextAreaElement) {
  area.style.height = "auto";
  area.style.height = `${area.scrollHeight}px`;
}

// Where the person writes to the agent. Enter sends, and with Shift it
// begins a line. A message that was not taken comes back to be sent again,
// with why. onStop stops the turn that runs, if one does. lead is what the
// row under the field begins with, and rows how many lines the field has
// before anything is written. The field begins with what draft has, and
// draft keeps what is written until it is sent. onAttach uploads a file
// for the message to name: files are chosen, pasted, or dropped on the
// field. A disabled composer takes nothing, as while there is nothing yet to
// send to.
export function Composer({
  agent,
  onSend,
  onStop,
  onAttach,
  onAttachedChange,
  lead,
  rows = 1,
  draft,
  disabled = false,
}: {
  agent: string;
  onSend: (message: Sent) => Promise<void>;
  onStop?: () => void;
  onAttach: (file: File) => Promise<Uploaded>;
  onAttachedChange?: (attached: boolean) => void;
  lead?: ReactNode;
  rows?: number;
  draft: Draft;
  disabled?: boolean;
}) {
  const [text, setText] = useState(draft.read);
  useEffect(() => draft.write(text), [draft, text]);
  const [refused, setRefused] = useState<string>();
  const field = useRef<HTMLTextAreaElement>(null);
  // Whoever opens a chat writes to it next: the field has the focus from
  // the first, as after the first message of a new chat, which opens the
  // session.
  useEffect(() => {
    if (!disabled) field.current!.focus({ preventScroll: true });
  }, [disabled]);

  // As tall as what is written, up to where the field scrolls. Its lines
  // wrap anew when its width changes, as when a panel opens beside the
  // conversation, so it is measured again then.
  useLayoutEffect(() => fit(field.current!), [text]);
  useEffect(() => {
    const area = field.current!;
    let width = area.clientWidth;
    const sized = new ResizeObserver(() => {
      if (area.clientWidth === width) return;
      width = area.clientWidth;
      fit(area);
    });
    sized.observe(area);
    return () => sized.disconnect();
  }, []);

  const attachments = useAttachments(onAttach);
  const { files, uploading } = attachments;
  const attached = attachments.attached.length > 0;
  useEffect(() => onAttachedChange?.(attached), [onAttachedChange, attached]);
  const ready = (text.trim() !== "" || files.length > 0) && !uploading;
  const send = async () => {
    if (!ready) return;
    const message = text.trim();
    const putBack = attachments.take();
    setText("");
    setRefused(undefined);
    try {
      await onSend({ text: message, files });
    } catch (error) {
      setText((written) => written || message);
      putBack();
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
      onDragOver={(event) => {
        if (event.dataTransfer.types.includes("Files")) event.preventDefault();
      }}
      onDrop={(event) => {
        event.preventDefault();
        if (!disabled) attachments.attach(event.dataTransfer.files);
      }}
    >
      {refused && <p className={styles.refused}>Not sent: {refused}</p>}
      <Attachments
        attached={attachments.attached}
        onRemove={attachments.remove}
      />
      <textarea
        ref={field}
        rows={rows}
        value={text}
        disabled={disabled}
        placeholder={`Message ${agent}`}
        aria-label={`Message ${agent}`}
        onChange={(event) => setText(event.target.value)}
        onPaste={(event) => {
          // A file on the clipboard is attached, and a text is written.
          if (event.clipboardData.files.length === 0) return;
          event.preventDefault();
          attachments.attach(event.clipboardData.files);
        }}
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
        <Attach onChoose={attachments.attach} disabled={disabled} />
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
          <button
            type="submit"
            className={styles.send}
            disabled={!ready || disabled}
          >
            <Icon glyph={ArrowUp} />
          </button>
        </Tooltip>
      </div>
    </form>
  );
}
