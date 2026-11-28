import { useQuery } from "@tanstack/react-query";
import {
  useEffect,
  useEffectEvent,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { saveFile } from "../../api/conversation.ts";
import { cls } from "../../lib/cls.ts";
import { plural, sentence, size } from "../../lib/format.ts";
import type { Pages } from "../../lib/pdf.ts";
import { Icon } from "../../ui/Icon.tsx";
import { oops } from "../../ui/toast.ts";
import { type Shown, useNear } from "./shown.ts";

// How much of a text file is read and shown, in bytes.
const FIRST = 1 << 20;

// Viewer shows a file over the page: an image, a PDF's pages, or text. Its
// arrows move through files, and at is the one shown. With saves, the file
// can be downloaded from the API.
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
  const file = files[at];
  const dialog = useRef<HTMLDialogElement>(null);
  useLayoutEffect(() => {
    const node = dialog.current;
    if (!node || node.open) return;
    node.showModal();
    // Focus the dialog itself, not its first button, so that it gets the
    // arrow keys.
    node.focus();
    // Close it before it unmounts: the browser returns the focus only from a
    // dialog that is still in the document.
    return () => node.close();
  }, []);

  const text = file.kind.view === "text";
  const { data, error, isPending } = useQuery({
    queryKey: ["file", file.key, text],
    queryFn: () => file.read(text ? FIRST : undefined),
    staleTime: Infinity,
    gcTime: 60000,
    retry: false,
  });
  // What was learned of the file, such as an image's dimensions.
  const [fact, setFact] = useState<{ of: string; says: string }>();
  const tell = (says: string) => setFact({ of: file.key, says });
  // The key of a file that was read but cannot be drawn.
  const [broken, setBroken] = useState<string>();

  const many = files.length > 1;
  const move = (by: number) => onMove((at + by + files.length) % files.length);
  const [saving, setSaving] = useState(false);
  async function save() {
    setSaving(true);
    try {
      // Only the start of a text may have been read.
      saveFile(file.name, data && !text ? data : await file.read());
    } catch (failure) {
      oops(failure);
    }
    setSaving(false);
  }

  return (
    <dialog
      ref={dialog}
      className="viewer"
      data-theme="dark"
      tabIndex={-1}
      aria-label={file.name}
      onCancel={(event) => {
        event.preventDefault();
        onClose();
      }}
      onKeyDown={(event) => {
        if (!many) return;
        if (event.key === "ArrowLeft") move(-1);
        if (event.key === "ArrowRight") move(1);
      }}
    >
      <header className="vw-h">
        <div className="vw-t">
          <b>{file.name}</b>
          <small>
            {size(file.size)}
            {fact?.of === file.key && " · " + fact.says}
          </small>
        </div>
        {many && (
          <span className="vw-n">
            {at + 1} / {files.length}
          </span>
        )}
        {saves && (
          <button
            className="ib"
            type="button"
            title="Download"
            disabled={saving}
            onClick={() => void save()}
          >
            {saving ? (
              <span className="ring" />
            ) : (
              <Icon name="download" className="lg" />
            )}
          </button>
        )}
        <button className="ib" type="button" title="Close" onClick={onClose}>
          <Icon name="x" className="lg" />
        </button>
      </header>
      <div
        // Each file starts scrolled to its top.
        key={file.key}
        className="vw-b"
        onPointerDown={({ target, currentTarget: body, nativeEvent: at }) => {
          // A press beside the file closes the viewer. A press on a
          // scrollbar lies outside the client area and does not.
          const beside = at.offsetX < body.clientWidth;
          if (target === body && beside && at.offsetY < body.clientHeight) {
            onClose();
          }
        }}
      >
        {isPending ? (
          <span className="ring" />
        ) : error || broken === file.key ? (
          <p className="vw-no">
            <Icon name="warn" className="lg" />
            {error ? sentence(error.message) : "This file cannot be shown."}
          </p>
        ) : file.kind.view === "image" ? (
          <Picture
            key={file.key}
            file={file}
            data={data}
            onFact={tell}
            onBroken={() => setBroken(file.key)}
          />
        ) : file.kind.view === "pdf" ? (
          <Document
            key={file.key}
            data={data}
            onFact={tell}
            onBroken={() => setBroken(file.key)}
          />
        ) : (
          <Text key={file.key} file={file} data={data} />
        )}
      </div>
      {many && (
        <>
          <button
            className="vw-go"
            type="button"
            title="Previous"
            onClick={() => move(-1)}
          >
            <Icon name="chev" className="lg" />
          </button>
          <button
            className="vw-go next"
            type="button"
            title="Next"
            onClick={() => move(1)}
          >
            <Icon name="chev" className="lg" />
          </button>
        </>
      )}
    </dialog>
  );
}

// Picture shows an image as large as fits, and at its natural size after a
// click, if that is larger.
export function Picture({
  file,
  data,
  onFact,
  onBroken,
}: {
  file: Pick<Shown, "name" | "kind">;
  data: Blob;
  onFact: (says: string) => void;
  onBroken: () => void;
}) {
  const picture = useRef<HTMLImageElement>(null);
  // Set the object URL before the first paint, and revoke it with the image.
  useLayoutEffect(() => {
    // Use the type that the name tells, whatever type the file came with.
    const made = URL.createObjectURL(data.slice(0, data.size, file.kind.type));
    picture.current!.src = made;
    return () => URL.revokeObjectURL(made);
  }, [data, file.kind.type]);
  // Whether the image is shown smaller than its natural size, and whether it
  // is shown at its natural size.
  const [shrunk, setShrunk] = useState(false);
  const [whole, setWhole] = useState(false);
  return (
    <img
      ref={picture}
      className={cls(whole ? "whole" : shrunk && "shrunk")}
      alt={file.name}
      onLoad={({ currentTarget: loaded }) => {
        onFact(`${loaded.naturalWidth} × ${loaded.naturalHeight}`);
        setShrunk(loaded.naturalWidth > loaded.clientWidth + 1);
      }}
      onError={onBroken}
      onClick={() => (shrunk || whole) && setWhole(!whole)}
    />
  );
}

// Document shows a PDF's pages one below another, each drawn when it comes
// near the viewport.
export function Document({
  data,
  onFact,
  onBroken,
}: {
  data: Blob;
  onFact: (says: string) => void;
  onBroken: () => void;
}) {
  const [pages, setPages] = useState<Pages>();
  const tell = useEffectEvent(onFact);
  const broke = useEffectEvent(onBroken);
  useEffect(() => {
    let opened: Pages | undefined;
    let gone = false;
    import("../../lib/pdf.ts")
      .then(({ open }) => open(data))
      .then((read) => {
        if (gone) return read.close();
        opened = read;
        setPages(read);
        tell(plural(read.count, "page"));
      })
      .catch(() => gone || broke());
    return () => {
      gone = true;
      opened?.close();
    };
  }, [data]);
  if (!pages) return <span className="ring" />;
  return (
    <div className="vw-pages">
      {Array.from({ length: pages.count }, (_, index) => (
        <Sheet key={index} pages={pages} number={index + 1} />
      ))}
    </div>
  );
}

// Sheet is a PDF page, drawn only while it is near the viewport because a
// drawn page takes a lot of memory.
function Sheet({ pages, number }: { pages: Pages; number: number }) {
  const canvas = useRef<HTMLCanvasElement>(null);
  const near = useNear(canvas);
  // The page's aspect ratio: the first page's until this one is drawn.
  const [ratio, setRatio] = useState(pages.ratio);
  useEffect(() => {
    const node = canvas.current;
    if (!near || !node) return;
    // Match the screen's pixel density, up to a limit.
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

// Text shows what was read of a text file, and says so if that is not all
// of it.
function Text({ file, data }: { file: Shown; data: Blob }) {
  const cut = file.size > data.size;
  const [text, setText] = useState<string>();
  useEffect(() => {
    let gone = false;
    // A cut may end inside a multibyte character.
    void data
      .text()
      .then(
        (read) => gone || setText(cut ? read.replace(/\uFFFD$/, "") : read),
      );
    return () => {
      gone = true;
    };
  }, [data, cut]);
  if (text === undefined) return <span className="ring" />;
  return (
    <div className="vw-text">
      <pre>{text}</pre>
      {cut && (
        <p>
          The first {size(data.size)} of {size(file.size)}.
        </p>
      )}
    </div>
  );
}
