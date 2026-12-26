import { useEffect, useLayoutEffect, useSyncExternalStore } from "react";
import type { Sent } from "../../client/a2a.ts";
import type { Uploaded } from "../../client/api.ts";
import type { Attached, Draft } from "./drafts.ts";

// How many files were attached in the window so far, which is the key of
// the next: what the app keeps of a file by its key, such as its
// thumbnail, is of no other file, in whichever field it was attached.
let attachedSoFar = 0;

export function useComposition(
  draft: Draft,
  recipient: string | undefined,
  upload: (file: File, signal: AbortSignal) => Promise<Uploaded>,
  onSend: (message: Sent) => Promise<void>,
) {
  const { text, attached, notice, earlier } = useSyncExternalStore(
    draft.subscribe,
    draft.read,
  );
  // A new chat keeps the words across recipients, but uploads belong to
  // one agent and a late send cannot restore into another agent's field.
  useLayoutEffect(() => {
    if (draft.read().recipient !== recipient)
      draft.update((now) => ({
        text: now.text,
        notice: now.notice,
        earlier: now.earlier,
        attached: [],
        recipient,
      }));
  }, [draft, recipient]);
  useEffect(() => draft.leave, [draft]);

  const attach = (files: Iterable<File>) => {
    for (const file of files) {
      const key = attachedSoFar++;
      const became = (what: Partial<Attached>) =>
        draft.update((now) => ({
          ...now,
          attached: now.attached.map((one) =>
            one.key === key ? { ...one, ...what } : one,
          ),
        }));
      const uploading = new AbortController();
      const stop = () => uploading.abort();
      draft.update((now) => ({
        text: now.text,
        recipient,
        attached: [...now.attached, { key, file, stop }],
      }));
      upload(file, uploading.signal).then(
        (kept) => became({ kept }),
        (error: unknown) =>
          became({
            refused: error instanceof Error ? error.message : String(error),
          }),
      );
    }
  };

  const uploading = attached.some((one) => !one.kept && !one.refused);
  const ready =
    (text.trim() !== "" || attached.some((one) => one.kept)) && !uploading;
  return {
    text,
    attached,
    ready,
    send: () => ready && draft.send(onSend),
    attach,
    notice: notice?.recipient === recipient ? notice?.message : undefined,
    earlier: earlier?.recipient === recipient ? earlier?.message : undefined,
    write: (value: string) =>
      draft.update((now) => ({
        text: value,
        recipient,
        attached: now.attached,
      })),
    remove: (one: Attached) =>
      draft.update((now) => ({
        text: now.text,
        recipient,
        attached: now.attached.filter((other) => other.key !== one.key),
      })),
  };
}
