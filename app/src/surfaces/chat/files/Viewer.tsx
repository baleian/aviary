import { Dialog } from "@base-ui/react/dialog";
import { useQuery } from "@tanstack/react-query";
import { ChevronLeft, ChevronRight, Download, X } from "lucide-react";
import {
  type CSSProperties,
  useCallback,
  useEffect,
  useEffectEvent,
  useRef,
  useState,
} from "react";
import { Dot } from "../../../ui/Dot.tsx";
import { Icon } from "../../../ui/Icon.tsx";
import { IconButton } from "../../../ui/IconButton.tsx";
import { bytes } from "../../../ui/when.ts";
import type { Pages } from "./pdf.ts";
import { save, type Shown } from "./shown.ts";
import styles from "./Viewer.module.css";

// How much of a file that is text is read and shown, in bytes.
const first = 1024 * 1024;

// A file over the window: a picture, the pages of a PDF, or a text. among
// tells which it is of how many. Its arrows, and those of the keyboard, go
// to the one before and the one after, if there are any, and going tells the
// way of one that is still read. saves tells that the file can be saved on
// the device.
export function Viewer({
  file,
  among: [nth, many],
  saves,
  before,
  after,
  going,
  onGo,
  onClose,
}: {
  file: Shown;
  among: [number, number];
  saves: boolean;
  before: boolean;
  after: boolean;
  going?: -1 | 1;
  onGo: (by: -1 | 1) => void;
  onClose: () => void;
}) {
  const text = file.kind.view === "text";
  const read = useQuery({
    queryKey: ["file", file.key, text],
    queryFn: async () => {
      const read = await file.read(text ? first : undefined);
      return { ...read, text: text ? await read.bytes.text() : undefined };
    },
    // A file does not change.
    staleTime: Infinity,
    initialData: file.liveImage && {
      bytes: file.liveImage,
      size: file.liveImage.size,
      text: undefined,
    },
    gcTime: file.liveImage ? 0 : 60_000,
    retry: false,
  });
  // What was learned of a file when it was shown, as how large a picture
  // is, and the file that was read but cannot be shown.
  const [fact, setFact] = useState<{ of: string; says: string }>();
  const [broken, setBroken] = useState<string>();
  const [unsaved, setUnsaved] = useState<string>();
  const size = read.data?.size ?? file.size;
  const go = (by: -1 | 1) => {
    if (!(by < 0 ? before : after)) return;
    setUnsaved(undefined);
    onGo(by);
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
            if (event.key === "ArrowLeft") go(-1);
            if (event.key === "ArrowRight") go(1);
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
            {many > 1 && (
              <span className={styles.count}>
                {nth} / {many}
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
            ) : file.kind.view === "pdf" ? (
              <Document
                bytes={read.data.bytes}
                onFact={(says) => setFact({ of: file.key, says })}
                onBroken={() => setBroken(file.key)}
              />
            ) : read.data.text === undefined ? (
              <Picture
                file={file}
                bytes={read.data.bytes}
                fills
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
          {(before || after) &&
            ([-1, 1] as const).map((by) => {
              const leads = by < 0 ? before : after;
              return (
                <button
                  key={by}
                  type="button"
                  className={styles.go}
                  data-next={by > 0 || undefined}
                  aria-label={by < 0 ? "Previous" : "Next"}
                  // One that has come to an end keeps the focus, which the
                  // keys need.
                  aria-disabled={!leads || undefined}
                  tabIndex={leads ? undefined : -1}
                  aria-busy={going === by || undefined}
                  onClick={() => go(by)}
                >
                  <Icon glyph={by < 0 ? ChevronLeft : ChevronRight} />
                  {going === by && <Dot state="running" silent />}
                </button>
              );
            })}
        </Dialog.Popup>
      </Dialog.Portal>
    </Dialog.Root>
  );
}

// A picture, as large as fits. One that is shown smaller than it is shows
// as large as it is when it is pressed, and fits again when pressed again.
// With fills, one that is smaller than what it is in is drawn larger too:
// as high as there is room for, unless it is too wide for that.
export function Picture({
  file,
  bytes,
  fills = false,
  onFact,
  onBroken,
}: {
  file: Pick<Shown, "name" | "kind">;
  bytes: Blob;
  fills?: boolean;
  onFact?: (says: string) => void;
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
  // How wide the picture is for its height, once it is read.
  const [ratio, setRatio] = useState<number>();
  return (
    <img
      ref={show}
      className={styles.picture}
      data-size={whole ? "whole" : shrunk ? "shrunk" : undefined}
      data-fit={fills ? (ratio ? "fill" : "unknown") : undefined}
      style={
        fills && ratio
          ? ({ "--ratio": String(ratio) } as CSSProperties)
          : undefined
      }
      alt={file.name}
      onLoad={({ currentTarget: image }) => {
        onFact?.(`${image.naturalWidth} × ${image.naturalHeight}`);
        setShrunk(image.naturalWidth > image.clientWidth + 1);
        // One that does not tell is drawn in a square.
        const shape = image.naturalWidth / image.naturalHeight;
        setRatio(Number.isFinite(shape) && shape > 0 ? shape : 1);
      }}
      onError={onBroken}
      onClick={() => (shrunk || whole) && setWhole(!whole)}
    />
  );
}

// The pages of a PDF, one under another, each drawn when it comes near
// what shows.
export function Document({
  bytes,
  onFact,
  onBroken,
}: {
  bytes: Blob;
  onFact?: (says: string) => void;
  onBroken: () => void;
}) {
  const [pages, setPages] = useState<Pages>();
  const tell = useEffectEvent((says: string) => onFact?.(says));
  const broke = useEffectEvent(onBroken);
  useEffect(() => {
    let opened: Pages | undefined;
    let gone = false;
    import("./pdf.ts")
      .then(({ open }) => open(bytes))
      .then((read) => {
        if (gone) return read.close();
        opened = read;
        setPages(read);
        tell(read.count === 1 ? "1 page" : `${read.count} pages`);
      })
      .catch(() => gone || broke());
    return () => {
      gone = true;
      opened?.close();
    };
  }, [bytes]);
  if (!pages) {
    return (
      <p className={styles.state}>
        <Dot state="running" silent />
        Loading
      </p>
    );
  }
  return (
    <div className={styles.pages}>
      {Array.from({ length: pages.count }, (_, index) => (
        <Sheet key={index} pages={pages} number={index + 1} />
      ))}
    </div>
  );
}

// A page of a PDF, drawn only while it is near what shows: a page that is
// drawn takes much memory.
function Sheet({ pages, number }: { pages: Pages; number: number }) {
  const canvas = useRef<HTMLCanvasElement>(null);
  const [near, setNear] = useState(typeof IntersectionObserver === "undefined");
  useEffect(() => {
    const node = canvas.current;
    if (!node || typeof IntersectionObserver === "undefined") return;
    const observer = new IntersectionObserver(
      (entries) => setNear(entries.at(-1)!.isIntersecting),
      { rootMargin: "400px" },
    );
    observer.observe(node);
    return () => observer.disconnect();
  }, []);
  // How wide the page is for its height: as the first page, until this one
  // is drawn.
  const [ratio, setRatio] = useState(pages.ratio);
  useEffect(() => {
    const node = canvas.current;
    if (!near || !node) return;
    // As dense as the screen, up to twice.
    const dense = Math.min(window.devicePixelRatio || 1, 2);
    const drawing = pages.draw(number, node, node.clientWidth * dense);
    drawing.done.then(
      () => setRatio(node.width / node.height),
      () => {},
    );
    return () => {
      drawing.cancel();
      node.width = node.height = 0;
    };
  }, [pages, number, near]);
  return <canvas ref={canvas} style={{ aspectRatio: ratio }} />;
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
