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
import { Icon } from "../../ui/Icon.tsx";
import { Tooltip } from "../../ui/Tooltip.tsx";
import styles from "./Composer.module.css";
import { useComposition } from "./composition.ts";
import type { Draft } from "./drafts.ts";
import { Attach, Attachments } from "./files/Attachments.tsx";

// Makes the field as tall as what it holds.
function fit(area: HTMLTextAreaElement) {
  area.style.height = "auto";
  area.style.height = `${area.scrollHeight}px`;
}

// Enter sends, Shift+Enter starts a line. The draft is restored if the
// send cannot be confirmed. hint is what the field says while it is empty,
// if not whom the message is for, and offers are messages under it that
// fill it as they are pressed.
export function Composer({
  agent,
  hint = `Message ${agent}`,
  recipient,
  onSend,
  onStop,
  onAttach,
  onAttachedChange,
  lead,
  rows = 1,
  offers = [],
  draft,
}: {
  agent: string;
  hint?: string;
  recipient?: string;
  onSend: (message: Sent) => Promise<void>;
  onStop?: () => void;
  onAttach: (file: File, signal: AbortSignal) => Promise<Uploaded>;
  onAttachedChange?: (attached: boolean) => void;
  lead?: ReactNode;
  rows?: number;
  offers?: readonly string[];
  draft: Draft;
}) {
  const {
    text,
    attached,
    notice,
    earlier,
    ready,
    send,
    attach,
    remove,
    write,
  } = useComposition(draft, recipient, onAttach, onSend);
  const hasFiles = attached.length > 0;
  // While the agent works, there is nothing to send until something is
  // written, and what stops the agent takes the place of what sends.
  const written = text.trim() !== "" || hasFiles;
  useEffect(() => onAttachedChange?.(hasFiles), [onAttachedChange, hasFiles]);
  const field = useRef<HTMLTextAreaElement>(null);
  useEffect(() => {
    field.current!.focus({ preventScroll: true });
  }, []);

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

  // Whether files are dragged over the form, which takes them.
  const [over, setOver] = useState(false);

  // What sends and what stops go as they are pressed, with data-goes. The
  // person stays in the field if they were in it, and is back in it from a
  // key on them. No keyboard opens over the answer on a phone.
  const stay = (pressed: Element) => {
    if (pressed.contains(document.activeElement)) field.current?.focus();
  };

  const form = (
    <form
      className={styles.composer}
      data-over={over || undefined}
      onSubmit={(event) => {
        event.preventDefault();
        stay(event.currentTarget);
        void send();
      }}
      // A press beside the field, where no control is, is one on the field.
      // A press in what the form opens elsewhere, as a menu, is not.
      onMouseDown={(event) => {
        const pressed = event.target as Element;
        if (!event.currentTarget.contains(pressed)) return;
        if (pressed.closest("[data-goes]")) return event.preventDefault();
        if (pressed.closest("button, textarea")) return;
        event.preventDefault();
        field.current?.focus();
      }}
      onDragOver={(event) => {
        if (!event.dataTransfer.types.includes("Files")) return;
        event.preventDefault();
        setOver(true);
      }}
      onDragLeave={({ currentTarget, relatedTarget }) => {
        if (!currentTarget.contains(relatedTarget as Node | null))
          setOver(false);
      }}
      onDrop={(event) => {
        event.preventDefault();
        setOver(false);
        attach(event.dataTransfer.files);
      }}
    >
      {earlier && (
        <p role="alert" className={styles.refused}>
          Earlier message · {earlier}
        </p>
      )}
      {notice && <p className={styles.refused}>{notice}</p>}
      <Attachments attached={attached} onRemove={remove} />
      <textarea
        ref={field}
        rows={rows}
        value={text}
        placeholder={over ? "Drop to attach" : hint}
        aria-label={`Message ${agent}`}
        onChange={(event) => write(event.target.value)}
        onPaste={(event) => {
          // A file on the clipboard is attached, and a text is written.
          if (event.clipboardData.files.length === 0) return;
          event.preventDefault();
          attach(event.clipboardData.files);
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
        <Attach onChoose={attach} />
        {lead}
        <span className={styles.space} />
        {onStop && (
          <Tooltip label="Stop">
            <button
              type="button"
              className={styles.stop}
              data-alone={!written || undefined}
              data-goes
              onClick={(event) => {
                stay(event.currentTarget);
                onStop();
              }}
            >
              <Icon glyph={Square} size={11} />
            </button>
          </Tooltip>
        )}
        {(!onStop || written) && (
          <Tooltip label="Send">
            <button
              type="submit"
              className={styles.send}
              disabled={!ready}
              data-goes
            >
              <Icon glyph={ArrowUp} size={17} bold />
            </button>
          </Tooltip>
        )}
      </div>
    </form>
  );
  if (offers.length === 0) return form;
  return (
    <>
      {form}
      {/* They keep their room while something is written, so that what is
          under them stays where it is. */}
      <ul
        className={styles.offers}
        aria-label="Examples"
        data-away={text.trim() !== "" || undefined}
      >
        {offers.map((offer) => (
          <li key={offer}>
            <button
              type="button"
              title={offer}
              onClick={() => {
                field.current?.focus();
                write(offer);
              }}
            >
              {offer}
            </button>
          </li>
        ))}
      </ul>
    </>
  );
}
