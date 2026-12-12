import { Paperclip, X } from "lucide-react";
import { useMemo, useRef, useState } from "react";
import { IconButton } from "../../../ui/IconButton.tsx";
import styles from "./Attachments.module.css";
import type { Attached } from "./attachments.ts";
import { FileCard } from "./FileCard.tsx";
import { chosen } from "./shown.ts";
import { Viewer } from "./Viewer.tsx";

// The files that are attached to a message, over what is written: a card
// each, which says while it is uploaded and why the server did not take
// it, and opens a file that the app can show over the window.
export function Attachments({
  attached,
  onRemove,
}: {
  attached: Attached[];
  onRemove: (one: Attached) => void;
}) {
  // The files as they show, and the one that is open over the window, by
  // its key: the files can change while it is open.
  const shown = useMemo(
    () => attached.map(({ key, file }) => chosen(key, file)),
    [attached],
  );
  const viewed = shown.filter((file) => file.kind.view);
  const [opened, setOpened] = useState<string>();
  const open = viewed.findIndex((file) => file.key === opened);
  return (
    <>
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
                  onClick={() => onRemove(one)}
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
    </>
  );
}

// What chooses files on the device to attach.
export function Attach({
  onChoose,
  disabled = false,
}: {
  onChoose: (files: Iterable<File>) => void;
  disabled?: boolean;
}) {
  const picker = useRef<HTMLInputElement>(null);
  return (
    <>
      <input
        ref={picker}
        type="file"
        multiple
        hidden
        aria-label="Files to attach"
        onChange={(event) => {
          onChoose(event.target.files ?? []);
          // The same file can be chosen again.
          event.target.value = "";
        }}
      />
      <IconButton
        label="Attach files"
        glyph={Paperclip}
        disabled={disabled}
        onClick={() => picker.current?.click()}
      />
    </>
  );
}
