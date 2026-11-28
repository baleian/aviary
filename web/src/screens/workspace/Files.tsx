import { type ReactNode, useMemo, useRef, useState } from "react";
import { saveAttachment } from "../../api/conversation.ts";
import type { Attachment } from "../../api/types.ts";
import { cls } from "../../lib/cls.ts";
import { split } from "../../lib/files.ts";
import { size } from "../../lib/format.ts";
import { Icon } from "../../ui/Icon.tsx";
import { oops } from "../../ui/toast.ts";
import { carriedFile, type Shown, useNear, useThumbnail } from "./shown.ts";
import { Viewer } from "./Viewer.tsx";

// FileCard is a file's card: its type or thumbnail, name, size and actions.
// With onOpen, pressing the card opens the file.
export function FileCard({
  file,
  note,
  gone,
  reads = true,
  onOpen,
  children,
}: {
  file: Shown;
  // Shown below the name instead of the size.
  note?: ReactNode;
  // Upload progress, in percent.
  gone?: number;
  // Whether the file may be read for its thumbnail.
  reads?: boolean;
  onOpen?: () => void;
  children?: ReactNode;
}) {
  const box = useRef<HTMLDivElement>(null);
  const seen = useNear(box, true);
  const picture = useThumbnail(file, reads && seen);
  const { ext, family } = file.kind;
  // A long name is cut before its end, which tells similar names apart.
  const [head, tail] = split(file.name);
  const face = (
    <>
      <span className={cls("tile", family)}>
        {picture ? (
          <img src={picture} alt="" />
        ) : ext && ext.length <= 4 ? (
          ext
        ) : (
          <Icon name="doc" />
        )}
      </span>
      <span className="what">
        <b title={file.name}>
          <span>{head}</span>
          {tail && <span>{tail}</span>}
        </b>
        <small>{note ?? size(file.size)}</small>
      </span>
    </>
  );
  return (
    <div className="file" ref={box}>
      {onOpen ? (
        <button
          className="face"
          type="button"
          aria-label={"Open " + file.name}
          onClick={onOpen}
        >
          {face}
        </button>
      ) : (
        <span className="face">{face}</span>
      )}
      {children}
      {gone !== undefined && (
        <i className="gone" style={{ width: gone + "%" }} />
      )}
    </div>
  );
}

// Carried shows a message's attachments in order. While the API keeps them,
// which is until their session ends, each card has a download button.
export function Carried({
  files,
  kept,
}: {
  files: Attachment[];
  kept: boolean;
}) {
  const shown = useMemo(() => files.map(carriedFile), [files]);
  // The files the web UI can show, and the index of the open one.
  const viewed = useMemo(() => shown.filter((file) => file.kind.view), [shown]);
  const [open, setOpen] = useState<number>();
  return (
    <>
      <ul className="files" aria-label="Files">
        {shown.map((file, at) => (
          <li key={file.key}>
            <FileCard
              file={file}
              reads={kept}
              onOpen={
                kept && file.kind.view
                  ? () => setOpen(viewed.indexOf(file))
                  : undefined
              }
            >
              {kept && <Save file={files[at]} />}
            </FileCard>
          </li>
        ))}
      </ul>
      {open !== undefined && viewed[open] && (
        <Viewer
          files={viewed}
          at={open}
          saves
          onMove={setOpen}
          onClose={() => setOpen(undefined)}
        />
      )}
    </>
  );
}

function Save({ file }: { file: Attachment }) {
  const [saving, setSaving] = useState(false);
  async function save() {
    setSaving(true);
    try {
      await saveAttachment(file);
    } catch (error) {
      oops(error);
    }
    setSaving(false);
  }
  return (
    <button
      className="ib sm"
      type="button"
      title="Download"
      aria-label={"Download " + file.name}
      disabled={saving}
      onClick={() => void save()}
    >
      {saving ? <span className="ring" /> : <Icon name="download" />}
    </button>
  );
}
