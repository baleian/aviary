import { Download } from "lucide-react";
import { useState } from "react";
import { IconButton } from "../../../ui/IconButton.tsx";
import { useAlbum } from "./album.ts";
import styles from "./Carried.module.css";
import { FileCard } from "./FileCard.tsx";
import { InAlbum } from "./Pictured.tsx";
import { save, type Shown } from "./shown.ts";
import { useViewer } from "./useViewer.tsx";

// The files of a message, in order, a card each. A file that the app can
// show opens over the window when its card is pressed: a picture among those
// of the conversation, and another among the others of the message that the
// app can show. Any file is saved on the device.
// They are at the side of who sent them: the end for a person, and the
// start for the agent.
export function Carried({
  files,
  side = "end",
}: {
  files: Shown[];
  side?: "start" | "end";
}) {
  const album = useAlbum();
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
        {files.map((file) => {
          const picture = file.kind.view === "image" ? file : undefined;
          return (
            <InAlbum key={file.key} picture={picture}>
              <FileCard
                file={file}
                note={unsaved[file.key]}
                wrong={file.key in unsaved}
                onOpen={
                  file.kind.view &&
                  (() => (picture ? album.open(picture) : open(file.key)))
                }
              >
                <IconButton
                  label="Save"
                  glyph={Download}
                  onClick={() => keep(file)}
                />
              </FileCard>
            </InAlbum>
          );
        })}
      </ul>
      {viewer}
    </>
  );
}
