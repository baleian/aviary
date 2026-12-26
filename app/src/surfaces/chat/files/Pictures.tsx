import { useQuery } from "@tanstack/react-query";
import { memo, useCallback, useState } from "react";
import { useAlbum } from "./album.ts";
import { Carried } from "./Carried.tsx";
import { FileCard } from "./FileCard.tsx";
import { InAlbum } from "./Pictured.tsx";
import styles from "./Pictures.module.css";
import { type Shown, useNear } from "./shown.ts";

// The largest picture that is read without the person asking, in bytes.
const largest = 32 * 1024 * 1024;

// How far below or above the window a picture is read, in pixels.
const ahead = 1500;

// Pictures: one as large as it is, up to a height that leaves room beside it,
// and several side by side, each as wide as its place. A picture is pressed
// to open it. One that cannot be drawn, or is very large, is a card. distinct
// has those that are not the same as one before, if some are.
export const Pictures = memo(function Pictures({
  files,
  distinct = files,
  className,
}: {
  files: Shown[];
  distinct?: Shown[];
  className?: string;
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
      {files.map((file) =>
        (file.size ?? 0) > largest ? (
          <li key={file.key}>
            <Carried files={[file]} side="start" />
          </li>
        ) : (
          <InAlbum
            key={file.key}
            picture={file}
            again={!distinct.includes(file)}
          >
            <Drawing file={file} />
          </InAlbum>
        ),
      )}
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

const Drawing = memo(function Drawing({ file }: { file: Shown }) {
  const album = useAlbum();
  const open = () => album.open(file);
  const [place, near] = useNear(ahead);
  const read = useQuery({
    queryKey: ["picture", file.key],
    queryFn: async () => (await file.read()).bytes,
    // A file does not change.
    staleTime: Infinity,
    gcTime: 60_000,
    retry: false,
    enabled: near,
  });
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
    return <FileCard file={file} onOpen={open} />;
  }
  if (!bytes) return <span ref={place} className={styles.coming} />;
  return (
    <button
      type="button"
      className={styles.picture}
      // It keeps the place that it had until there is a picture to fill it.
      data-coming={!size || undefined}
      data-long={size?.long || undefined}
      aria-label={`Open ${file.name}`}
      onClick={open}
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
