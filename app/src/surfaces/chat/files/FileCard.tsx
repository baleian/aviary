import { File } from "lucide-react";
import type { ReactNode } from "react";
import { Dot } from "../../../ui/Dot.tsx";
import { Icon } from "../../../ui/Icon.tsx";
import { bytes } from "../../../ui/when.ts";
import styles from "./FileCard.module.css";
import { split } from "./kind.ts";
import { type Shown, useNear, useSize, useThumbnail } from "./shown.ts";

// A file as a card: a thumbnail of it or its extension, its name, and
// under the name how large it is. note is said under the name instead,
// and wrong tells that it says what is wrong with the file. busy tells
// that the file is on its way. With onOpen the card is pressed to open the
// file. What the card holds is what else is done with the file.
export function FileCard({
  file,
  note,
  wrong = false,
  busy = false,
  onOpen,
  children,
}: {
  file: Shown;
  note?: string;
  wrong?: boolean;
  busy?: boolean;
  onOpen?: () => void;
  children?: ReactNode;
}) {
  const [seen, near] = useNear();
  const picture = useThumbnail(file, near);
  const size = useSize(file, near);
  const { ext } = file.kind;
  // A name that does not fit is cut before its end.
  const [head, tail] = split(file.name);
  const face = (
    <>
      <span className={styles.tile}>
        {busy ? (
          <Dot state="running" silent />
        ) : picture ? (
          <img src={picture} alt="" />
        ) : ext && ext.length <= 4 ? (
          ext
        ) : (
          <Icon glyph={File} />
        )}
      </span>
      <span className={styles.what}>
        <span className={styles.name} title={file.name}>
          <span>{head}</span>
          {tail && <span>{tail}</span>}
        </span>
        <span className={styles.note} data-wrong={wrong || undefined}>
          {note ?? (size === undefined ? "" : bytes(size))}
        </span>
      </span>
    </>
  );
  return (
    <div ref={seen} className={styles.card}>
      {onOpen ? (
        <button
          type="button"
          className={styles.face}
          aria-label={`Open ${file.name}`}
          onClick={onOpen}
        >
          {face}
        </button>
      ) : (
        <span className={styles.face}>{face}</span>
      )}
      {children}
    </div>
  );
}
