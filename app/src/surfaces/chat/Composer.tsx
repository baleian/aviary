import { ArrowUp, Paperclip, Square, X } from "lucide-react";
import {
  type ReactNode,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import type { Sent } from "../../client/a2a.ts";
import type { Uploaded } from "../../client/api.ts";
import type { Draft } from "../../shell/queries.ts";
import { Icon } from "../../ui/Icon.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import { Tooltip } from "../../ui/Tooltip.tsx";
import styles from "./Composer.module.css";
import { FileCard } from "./FileCard.tsx";
import { chosen } from "./shown.ts";
import { Viewer } from "./Viewer.tsx";

// How many files were attached in the window so far, which is the key of
// the next: what the app keeps of a file by its key, such as its
// thumbnail, is of no other file, in whichever field it was attached.
let attachedSoFar = 0;

// A file that the person attached: once it is uploaded, the file as the
// server keeps it, or else why the server did not take it.
interface Attached {
  key: number;
  file: File;
  kept?: Uploaded;
  refused?: string;
}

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
// field.
export function Composer({
  agent,
  onSend,
  onStop,
  onAttach,
  lead,
  rows = 1,
  draft,
}: {
  agent: string;
  onSend: (message: Sent) => Promise<void>;
  onStop?: () => void;
  onAttach: (file: File) => Promise<Uploaded>;
  lead?: ReactNode;
  rows?: number;
  draft: Draft;
}) {
  const [text, setText] = useState(draft.read);
  useEffect(() => draft.write(text), [draft, text]);
  const [refused, setRefused] = useState<string>();
  const field = useRef<HTMLTextAreaElement>(null);
  // Whoever opens a chat writes to it next: the field has the focus from
  // the first, as after the first message of a new chat, which opens the
  // session.
  useEffect(() => field.current!.focus({ preventScroll: true }), []);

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

  const [attached, setAttached] = useState<Attached[]>([]);
  const picker = useRef<HTMLInputElement>(null);
  const attach = (files: Iterable<File>) => {
    for (const file of files) {
      const key = attachedSoFar++;
      const became = (what: Partial<Attached>) =>
        setAttached((all) =>
          all.map((one) => (one.key === key ? { ...one, ...what } : one)),
        );
      setAttached((all) => [...all, { key, file }]);
      onAttach(file).then(
        (kept) => became({ kept }),
        (error: unknown) =>
          became({
            refused: error instanceof Error ? error.message : String(error),
          }),
      );
    }
  };
  const files = attached.flatMap((one) => one.kept ?? []);
  const uploading = attached.some((one) => !one.kept && !one.refused);
  // The files as they show, and the one that is open over the window, by
  // its key: the files can change while it is open.
  const shown = useMemo(
    () => attached.map(({ key, file }) => chosen(key, file)),
    [attached],
  );
  const viewed = shown.filter((file) => file.kind.view);
  const [opened, setOpened] = useState<string>();
  const open = viewed.findIndex((file) => file.key === opened);
  const ready = (text.trim() !== "" || files.length > 0) && !uploading;

  const send = async () => {
    if (!ready) return;
    const message = text.trim();
    const sent = attached;
    setText("");
    setAttached([]);
    setRefused(undefined);
    try {
      await onSend({ text: message, files });
    } catch (error) {
      setText((written) => written || message);
      setAttached((now) => (now.length > 0 ? now : sent));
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
        attach(event.dataTransfer.files);
      }}
    >
      {refused && <p className={styles.refused}>Not sent: {refused}</p>}
      {attached.length > 0 && (
        <ul className={styles.attached} aria-label="Attached">
          {attached.map((one, index) => (
            <li key={one.key}>
              <FileCard
                file={shown[index]!}
                busy={!one.kept && !one.refused}
                note={one.refused ?? (one.kept ? undefined : "Uploading")}
                wrong={one.refused !== undefined}
                onOpen={
                  shown[index]!.kind.view &&
                  (() => setOpened(shown[index]!.key))
                }
              >
                <IconButton
                  label={`Remove ${one.file.name}`}
                  glyph={X}
                  onClick={() =>
                    setAttached((all) => all.filter((other) => other !== one))
                  }
                />
              </FileCard>
            </li>
          ))}
        </ul>
      )}
      {open >= 0 && (
        <Viewer
          files={viewed}
          at={open}
          onMove={(to) => setOpened(viewed[to]!.key)}
          onClose={() => setOpened(undefined)}
        />
      )}
      <textarea
        ref={field}
        rows={rows}
        value={text}
        placeholder={`Message ${agent}`}
        aria-label={`Message ${agent}`}
        onChange={(event) => setText(event.target.value)}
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
        <input
          ref={picker}
          type="file"
          multiple
          hidden
          aria-label="Files to attach"
          onChange={(event) => {
            attach(event.target.files ?? []);
            // The same file can be chosen again.
            event.target.value = "";
          }}
        />
        <IconButton
          label="Attach files"
          glyph={Paperclip}
          onClick={() => picker.current?.click()}
        />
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
          <button type="submit" className={styles.send} disabled={!ready}>
            <Icon glyph={ArrowUp} />
          </button>
        </Tooltip>
      </div>
    </form>
  );
}
