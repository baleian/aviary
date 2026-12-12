import { Download } from "lucide-react";
import { useState } from "react";
import { IconButton } from "../../../ui/IconButton.tsx";
import styles from "./Carried.module.css";
import { FileCard } from "./FileCard.tsx";
import { save, type Shown } from "./shown.ts";
import { Viewer } from "./Viewer.tsx";

// The files of a message, in order, a card each. A file that the app can
// show opens over the window when its card is pressed, among the others
// of the message that it can show, and any file is saved on the device.
// They are at the side of who sent them: the end for a person, and the
// start for the agent.
export function Carried({
  files,
  side = "end",
}: {
  files: Shown[];
  side?: "start" | "end";
}) {
  const viewed = files.filter((file) => file.kind.view);
  // The file that is open, by its key, and why a file was not saved.
  const [open, setOpen] = useState<string>();
  const [unsaved, setUnsaved] = useState<Record<string, string>>({});
  const at = viewed.findIndex((file) => file.key === open);
  const keep = (file: Shown) => {
    setUnsaved((all) =>
      Object.fromEntries(
        Object.entries(all).filter(([key]) => key !== file.key),
      ),
    );
    file
      .read()
      .then(({ bytes }) => save(file.name, bytes))
      .catch((error: unknown) =>
        setUnsaved((others) => ({
          ...others,
          [file.key]: error instanceof Error ? error.message : String(error),
        })),
      );
  };
  return (
    <>
      <ul className={styles.files} data-side={side} aria-label="Files">
        {files.map((file) => (
          <li key={file.key}>
            <FileCard
              file={file}
              note={unsaved[file.key]}
              wrong={file.key in unsaved}
              onOpen={file.kind.view && (() => setOpen(file.key))}
            >
              <IconButton
                label="Save"
                glyph={Download}
                onClick={() => keep(file)}
              />
            </FileCard>
          </li>
        ))}
      </ul>
      {at >= 0 && (
        <Viewer
          files={viewed}
          at={at}
          saves
          onMove={(to) => setOpen(viewed[to]!.key)}
          onClose={() => setOpen(undefined)}
        />
      )}
    </>
  );
}
