import { useQuery } from "@tanstack/react-query";
import { memo, useCallback, useState } from "react";
import { FileCard } from "./FileCard.tsx";
import styles from "./Pictures.module.css";
import { isRead, type Place, type Shown } from "./shown.ts";
import { pictureQuery } from "./useDistinct.ts";

// Pictures: one as large as it is, up to a height that leaves room beside it,
// and several side by side, each as wide as its place. A picture is pressed
// to open it, and onOpen is told which by its key. One that cannot be drawn is
// a card.
export const Pictures = memo(function Pictures({
  files,
  className,
  onOpen,
}: {
  files: Place[];
  className?: string;
  onOpen: (key: string) => void;
}) {
  if (files.length === 0) return null;
  return (
    <ul
      className={
        className ? `${styles.pictures} ${className}` : styles.pictures
      }
      data-many={files.length > 1 ? files.length : undefined}
      aria-label="Pictures"
    >
      {files.map((file) => (
        <li key={file.key}>
          {isRead(file) ? (
            <Drawing file={file} onOpen={onOpen} />
          ) : (
            <span className={styles.coming} />
          )}
        </li>
      ))}
    </ul>
  );
});

// How tall a picture is drawn at most, as the styles have it, and from how
// many times as tall as it is wide one is long, such as that of a whole page:
// it would be too thin to make out, so its top shows as wide as another.
const tallest = 480;
const long = 2.5;

// Keep a picture's place when folding a step, for the life of the file.
const sizes = new WeakMap<
  Shown,
  { width?: number; height?: number; long: boolean }
>();

const Drawing = memo(function Drawing({
  file,
  onOpen,
}: {
  file: Shown;
  onOpen: (key: string) => void;
}) {
  const read = useQuery(pictureQuery(file));
  const [broken, setBroken] = useState(false);
  const [size, setSize] = useState(() => sizes.get(file));
  const bytes = read.data;
  const { type } = file.kind;
  // The page has an address for the bytes for as long as the picture is
  // on it.
  const show = useCallback(
    (image: HTMLImageElement | null) => {
      if (!image || !bytes) return;
      // Drawn as what its name says it is, whatever type it came with.
      const address = URL.createObjectURL(bytes.slice(0, bytes.size, type));
      image.src = address;
      return () => URL.revokeObjectURL(address);
    },
    [bytes, type],
  );
  if (broken || read.error) {
    return <FileCard file={file} onOpen={() => onOpen(file.key)} />;
  }
  if (!bytes) return <span className={styles.coming} />;
  return (
    <button
      type="button"
      className={styles.picture}
      // It keeps the place that it had until there is a picture to fill it.
      data-coming={!size || undefined}
      data-long={size?.long || undefined}
      aria-label={`Open ${file.name}`}
      onClick={() => onOpen(file.key)}
    >
      <img
        ref={show}
        alt=""
        width={size?.width}
        height={size?.height}
        onLoad={({ currentTarget: { naturalWidth, naturalHeight } }) => {
          if (naturalWidth === 0 || naturalHeight === 0) return;
          const scale = Math.min(1, tallest / naturalHeight);
          const known =
            naturalHeight > tallest && naturalHeight > long * naturalWidth
              ? { long: true }
              : {
                  width: Math.round(naturalWidth * scale),
                  height: Math.round(naturalHeight * scale),
                  long: false,
                };
          sizes.set(file, known);
          setSize(known);
        }}
        onError={() => setBroken(true)}
      />
    </button>
  );
});
