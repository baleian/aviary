import { Pictures } from "./Pictures.tsx";
import { isRead, type Place } from "./shown.ts";
import { useDistinct } from "./useDistinct.ts";
import { useViewer } from "./useViewer.tsx";

// The pictures that an agent got, each once.
export function Gallery({ files }: { files: Place[] }) {
  const each = useDistinct(files);
  const [open, viewer] = useViewer(each.filter(isRead));
  return (
    <>
      <Pictures files={each} onOpen={open} />
      {viewer}
    </>
  );
}
