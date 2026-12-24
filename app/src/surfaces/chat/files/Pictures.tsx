import { useQuery } from "@tanstack/react-query";
import { memo, useCallback, useState } from "react";
import { FileCard } from "./FileCard.tsx";
import styles from "./Pictures.module.css";
import type { Shown } from "./shown.ts";

// Pictures one under another, each as large as it is, up to as wide as
// where they are and to a height that leaves room beside it. A picture is pressed to open it, and onOpen is told
// which by its key. One that cannot be drawn is a card.
export const Pictures = memo(function Pictures({
  files,
  className,
  onOpen,
}: {
  files: Shown[];
  className?: string;
  onOpen: (key: string) => void;
}) {
  if (files.length === 0) return null;
  return (
    <ul
      className={
        className ? `${styles.pictures} ${className}` : styles.pictures
      }
      aria-label="Pictures"
    >
      {files.map((file) => (
        <li key={file.key}>
          <Drawing file={file} onOpen={onOpen} />
        </li>
      ))}
    </ul>
  );
});

// How tall a picture is drawn at most, as the styles have it.
const tallest = 480;

// Keep a picture's place when folding a step, for the life of the file.
const sizes = new WeakMap<Shown, { width: number; height: number }>();

const Drawing = memo(function Drawing({
  file,
  onOpen,
}: {
  file: Shown;
  onOpen: (key: string) => void;
}) {
  const read = useQuery({
    queryKey: ["picture", file.key],
    queryFn: async () => (await file.read()).bytes,
    // A file does not change.
    staleTime: Infinity,
    initialData: file.liveImage,
    gcTime: file.liveImage ? 0 : 60_000,
    retry: false,
  });
  const [broken, setBroken] = useState(false);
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
  if (!bytes) return null;
  const size = sizes.get(file);
  return (
    <button
      type="button"
      className={styles.picture}
      aria-label={`Open ${file.name}`}
      onClick={() => onOpen(file.key)}
    >
      <img
        ref={show}
        alt=""
        width={size?.width}
        height={size?.height}
        onLoad={({ currentTarget: image }) => {
          if (image.naturalWidth > 0 && image.naturalHeight > 0) {
            const scale = Math.min(1, tallest / image.naturalHeight);
            sizes.set(file, {
              width: Math.round(image.naturalWidth * scale),
              height: Math.round(image.naturalHeight * scale),
            });
          }
        }}
        onError={() => setBroken(true)}
      />
    </button>
  );
});
