import { Dialog } from "@base-ui/react/dialog";
import { useQuery } from "@tanstack/react-query";
import { ChevronLeft, ChevronRight, Download, X } from "lucide-react";
import { useCallback, useRef, useState } from "react";
import { Dot } from "../../ui/Dot.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import { save, type Shown } from "./shown.ts";
import styles from "./Viewer.module.css";
import { bytes } from "./when.ts";

// How much of a file that is text is read and shown, in bytes.
const first = 1024 * 1024;

// A file over the window: a picture, or a text. Its arrows go through the
// files, of which the one at shows. saves tells that the file can be saved
// on the device.
export function Viewer({
  files,
  at,
  saves = false,
  onMove,
  onClose,
}: {
  files: Shown[];
  at: number;
  saves?: boolean;
  onMove: (at: number) => void;
  onClose: () => void;
}) {
  const file = files[at]!;
  const text = file.kind.view === "text";
  const read = useQuery({
    queryKey: ["file", file.key, text],
    queryFn: async () => {
      const read = await file.read(text ? first : undefined);
      return { ...read, text: text ? await read.bytes.text() : undefined };
    },
    // A file does not change.
    staleTime: Infinity,
    gcTime: 60_000,
    retry: false,
  });
  // What was learned of a file when it was shown, as how large a picture
  // is, and the file that was read but cannot be shown.
  const [fact, setFact] = useState<{ of: string; says: string }>();
  const [broken, setBroken] = useState<string>();
  const [unsaved, setUnsaved] = useState<string>();
  const size = read.data?.size ?? file.size;
  const many = files.length > 1;
  const move = (by: number) => {
    setUnsaved(undefined);
    onMove((at + by + files.length) % files.length);
  };
  // The file itself is what opens, not the first of the controls.
  const popup = useRef<HTMLDivElement>(null);

  return (
    <Dialog.Root open onOpenChange={(open) => !open && onClose()}>
      <Dialog.Portal>
        <Dialog.Popup
          ref={popup}
          initialFocus={popup}
          className={styles.viewer}
          data-theme="dark"
          aria-label={file.name}
          onKeyDown={(event) => {
            if (!many) return;
            if (event.key === "ArrowLeft") move(-1);
            if (event.key === "ArrowRight") move(1);
          }}
        >
          <header className={styles.head}>
            <div className={styles.title}>
              <b>{file.name}</b>
              {unsaved ? (
                <small className={styles.unsaved}>Not saved: {unsaved}</small>
              ) : (
                <small>
                  {[
                    size !== undefined && bytes(size),
                    fact?.of === file.key && fact.says,
                  ]
                    .filter(Boolean)
                    .join(" · ")}
                </small>
              )}
            </div>
            {many && (
              <span className={styles.count}>
                {at + 1} / {files.length}
              </span>
            )}
            {saves && (
              <IconButton
                label="Save"
                glyph={Download}
                onClick={() => {
                  setUnsaved(undefined);
                  // Of a text, only the beginning may have been read.
                  (text || !read.data
                    ? file.read()
                    : Promise.resolve(read.data)
                  )
                    .then(({ bytes }) => save(file.name, bytes))
                    .catch((error: unknown) =>
                      setUnsaved(
                        error instanceof Error ? error.message : String(error),
                      ),
                    );
                }}
              />
            )}
            <IconButton label="Close" glyph={X} onClick={onClose} />
          </header>
          <div
            // Each file begins at its top.
            key={file.key}
            className={styles.body}
            onPointerDown={({ target, currentTarget: body, nativeEvent }) => {
              // A press beside the file closes. One on a bar that scrolls
              // is outside what the body shows, and does not.
              if (
                target === body &&
                nativeEvent.offsetX < body.clientWidth &&
                nativeEvent.offsetY < body.clientHeight
              ) {
                onClose();
              }
            }}
          >
            {read.isPending ? (
              <p className={styles.state}>
                <Dot state="running" silent />
                Loading
              </p>
            ) : read.error || broken === file.key ? (
              <p className={styles.state}>
                {read.error?.message ?? "This file cannot be shown."}
              </p>
            ) : read.data.text === undefined ? (
              <Picture
                file={file}
                bytes={read.data.bytes}
                onFact={(says) => setFact({ of: file.key, says })}
                onBroken={() => setBroken(file.key)}
              />
            ) : (
              <Text
                text={read.data.text}
                read={read.data.bytes.size}
                of={size}
              />
            )}
          </div>
          {many && (
            <>
              <button
                type="button"
                className={styles.go}
                aria-label="Previous"
                onClick={() => move(-1)}
              >
                <Icon glyph={ChevronLeft} />
              </button>
              <button
                type="button"
                className={styles.go}
                data-next
                aria-label="Next"
                onClick={() => move(1)}
              >
                <Icon glyph={ChevronRight} />
              </button>
            </>
          )}
        </Dialog.Popup>
      </Dialog.Portal>
    </Dialog.Root>
  );
}

// A picture, as large as fits. One that is shown smaller than it is shows
// as large as it is when it is pressed, and fits again when pressed again.
function Picture({
  file,
  bytes,
  onFact,
  onBroken,
}: {
  file: Shown;
  bytes: Blob;
  onFact: (says: string) => void;
  onBroken: () => void;
}) {
  const { type } = file.kind;
  // The page has an address for the bytes for as long as the picture is
  // on it.
  const show = useCallback(
    (image: HTMLImageElement) => {
      // Drawn as what its name says it is, whatever type it came with.
      const address = URL.createObjectURL(bytes.slice(0, bytes.size, type));
      image.src = address;
      return () => URL.revokeObjectURL(address);
    },
    [bytes, type],
  );
  const [shrunk, setShrunk] = useState(false);
  const [whole, setWhole] = useState(false);
  return (
    <img
      ref={show}
      className={styles.picture}
      data-size={whole ? "whole" : shrunk ? "shrunk" : undefined}
      alt={file.name}
      onLoad={({ currentTarget: image }) => {
        onFact(`${image.naturalWidth} × ${image.naturalHeight}`);
        setShrunk(image.naturalWidth > image.clientWidth + 1);
      }}
      onError={onBroken}
      onClick={() => (shrunk || whole) && setWhole(!whole)}
    />
  );
}

// What was read of a file that is text, and under it how much that is of
// the file, if it is not all of it.
function Text({ text, read, of }: { text: string; read: number; of?: number }) {
  const cut = of === undefined ? read >= first : of > read;
  return (
    <div className={styles.text}>
      {/* What was read may end inside a character. */}
      <pre>{cut ? text.replace(/�$/, "") : text}</pre>
      {cut && (
        <p>
          The first {bytes(read)}
          {of !== undefined && ` of ${bytes(of)}`}
        </p>
      )}
    </div>
  );
}
