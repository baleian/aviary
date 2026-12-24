import { useState } from "react";
import type { Shown } from "./shown.ts";
import { Viewer } from "./Viewer.tsx";

// What opens one of the files over the window, by its key, and the window of
// the one that is open.
export function useViewer(files: Shown[]) {
  const [open, setOpen] = useState<string>();
  const at = files.findIndex((file) => file.key === open);
  return [
    setOpen,
    at >= 0 && (
      <Viewer
        files={files}
        at={at}
        saves
        onMove={(to) => setOpen(files[to]!.key)}
        onClose={() => setOpen(undefined)}
      />
    ),
  ] as const;
}
