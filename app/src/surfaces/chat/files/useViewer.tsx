import { useState } from "react";
import type { Shown } from "./shown.ts";
import { Viewer } from "./Viewer.tsx";

// What opens one of the files over the window, by its key, and the window of
// the one that is open, whose arrows go through the files.
export function useViewer(files: Shown[], { saves = true } = {}) {
  const [open, setOpen] = useState<string>();
  const at = files.findIndex((file) => file.key === open);
  return [
    setOpen,
    at >= 0 && (
      <Viewer
        file={files[at]!}
        among={[at + 1, files.length]}
        saves={saves}
        before={at > 0}
        after={at < files.length - 1}
        onGo={(by) => setOpen(files[at + by]!.key)}
        onClose={() => setOpen(undefined)}
      />
    ),
  ] as const;
}
