import { Download } from "lucide-react";
import { useState } from "react";
import { IconButton } from "../../../ui/IconButton.tsx";
import styles from "./Carried.module.css";
import { FileCard } from "./FileCard.tsx";
import { save, type Shown } from "./shown.ts";
import { useViewer } from "./useViewer.tsx";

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
  const [open, viewer] = useViewer(files.filter((file) => file.kind.view));
  // Why a file was not saved, by its key.
  const [unsaved, setUnsaved] = useState<Record<string, string>>({});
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
              onOpen={file.kind.view && (() => open(file.key))}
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
      {viewer}
    </>
  );
}
