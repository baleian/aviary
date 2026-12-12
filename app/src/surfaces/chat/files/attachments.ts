import { useState } from "react";
import type { Uploaded } from "../../../client/api.ts";

// How many files were attached in the window so far, which is the key of
// the next: what the app keeps of a file by its key, such as its
// thumbnail, is of no other file, in whichever field it was attached.
let attachedSoFar = 0;

// A file that the person attached: once it is uploaded, the file as the
// server keeps it, or else why the server did not take it.
export interface Attached {
  key: number;
  file: File;
  kept?: Uploaded;
  refused?: string;
}

// The files that the person attaches to a message they write, each
// uploaded with upload as it is attached.
export function useAttachments(upload: (file: File) => Promise<Uploaded>) {
  const [attached, setAttached] = useState<Attached[]>([]);
  const attach = (files: Iterable<File>) => {
    for (const file of files) {
      const key = attachedSoFar++;
      const became = (what: Partial<Attached>) =>
        setAttached((all) =>
          all.map((one) => (one.key === key ? { ...one, ...what } : one)),
        );
      setAttached((all) => [...all, { key, file }]);
      upload(file).then(
        (kept) => became({ kept }),
        (error: unknown) =>
          became({
            refused: error instanceof Error ? error.message : String(error),
          }),
      );
    }
  };
  return {
    attached,
    attach,
    remove: (one: Attached) =>
      setAttached((all) => all.filter((other) => other !== one)),
    // The files as the server keeps them, which the message names.
    files: attached.flatMap((one) => one.kept ?? []),
    uploading: attached.some((one) => !one.kept && !one.refused),
    // Takes the files for a message that is sent, and gives back what to
    // put back if it was not.
    take: () => {
      setAttached([]);
      return () => setAttached((now) => (now.length > 0 ? now : attached));
    },
  };
}
