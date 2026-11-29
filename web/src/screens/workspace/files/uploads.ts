import { useSyncExternalStore } from "react";
import { putFile, refresh } from "../../../api/workspace.ts";
import { join } from "./state.ts";

// Picked is a file to upload into a workspace, and where it goes.
export interface Picked {
  // The path below the target directory: the file's name, or its path within
  // the folder it was picked with.
  path: string;
  file: File;
}

// Batch is the progress of a session's uploads into its workspace.
export interface Batch {
  total: number;
  done: number;
  failed: number;
  bytes: number;
  sent: number;
  // Whether uploads are still running.
  going: boolean;
  // Why the first failed upload failed.
  why?: string;
}

interface Running extends Batch {
  // The files left to send, and the controller that cancels the uploads.
  waiting: { to: string; file: File }[];
  stop: AbortController;
  // The bytes sent of each file in flight, by path.
  partial: Map<string, number>;
  // The files that failed, to send again.
  again: { to: string; file: File }[];
  // When the tree was last refreshed.
  shown: number;
  onDone?: (batch: Batch) => void;
}

// How many files upload at a time.
const AT_ONCE = 3;

const batches = new Map<string, Running>();
const listeners = new Set<() => void>();
// Each session's snapshot for useBatch, replaced only when its batch changes.
const told = new Map<string, Batch | undefined>();

function tell(session: string) {
  const batch = batches.get(session);
  told.set(
    session,
    batch && {
      total: batch.total,
      done: batch.done,
      failed: batch.failed,
      bytes: batch.bytes,
      sent:
        batch.sent +
        [...batch.partial.values()].reduce((sum, part) => sum + part, 0),
      going: batch.going,
      why: batch.why,
    },
  );
  for (const listener of listeners) listener();
}

// useBatch returns the session's uploads, if there are any.
export function useBatch(session: string): Batch | undefined {
  return useSyncExternalStore(
    (listener) => {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    () => told.get(session),
  );
}

// upload puts the files into a directory of the session's workspace, a few
// at a time, joining the running batch if there is one. onDone is called
// once nothing is left, with how many went and how many failed.
export function upload(
  session: string,
  directory: string,
  picked: Picked[],
  onDone?: (batch: Batch) => void,
) {
  let batch = batches.get(session);
  if (!batch || !batch.going) {
    batch = {
      total: 0,
      done: 0,
      failed: 0,
      bytes: 0,
      sent: 0,
      going: true,
      waiting: [],
      stop: new AbortController(),
      partial: new Map(),
      again: [],
      shown: 0,
    };
    batches.set(session, batch);
  }
  batch.onDone = onDone;
  batch.total += picked.length;
  batch.bytes += picked.reduce((sum, { file }) => sum + file.size, 0);
  batch.waiting.push(
    ...picked.map(({ path, file }) => ({ to: join(directory, path), file })),
  );
  tell(session);
  send(session, batch);
}

// send starts waiting files until AT_ONCE are in flight.
function send(session: string, batch: Running) {
  if (batch.stop.signal.aborted) return;
  while (batch.partial.size < AT_ONCE && batch.waiting.length) {
    const sending = batch.waiting.shift()!;
    batch.partial.set(sending.to, 0);
    putFile(session, sending.to, sending.file, {
      signal: batch.stop.signal,
      onProgress: (sent) => {
        batch.partial.set(sending.to, sent);
        tell(session);
      },
    })
      .then(
        () => {
          batch.done++;
          batch.sent += sending.file.size;
        },
        (error: unknown) => {
          if (batch.stop.signal.aborted) return;
          batch.failed++;
          batch.again.push(sending);
          batch.why ??= error instanceof Error ? error.message : "";
        },
      )
      .finally(() => {
        batch.partial.delete(sending.to);
        // Refresh the tree as files arrive, but not on every file.
        if (Date.now() - batch.shown > 800) {
          batch.shown = Date.now();
          void refresh(session);
        }
        if (!batch.partial.size && !batch.waiting.length) {
          batch.going = false;
          void refresh(session);
          if (!batch.stop.signal.aborted) batch.onDone?.(batch);
        }
        tell(session);
        send(session, batch);
      });
  }
}

// retry sends the session's failed files again.
export function retry(session: string, onDone?: (batch: Batch) => void) {
  const batch = batches.get(session);
  if (!batch || batch.going || !batch.again.length) return;
  const again = batch.again.map(({ to, file }) => ({ path: to, file }));
  batches.delete(session);
  upload(session, "", again, onDone);
}

// dismiss cancels the session's unfinished uploads and forgets the batch.
export function dismiss(session: string) {
  batches.get(session)?.stop.abort();
  batches.delete(session);
  tell(session);
  void refresh(session);
}

// fromInput returns the files picked with a file input, each at its name, or
// at its path within the folder if a folder was picked.
export function fromInput(files: FileList): Picked[] {
  return [...files].map((file) => ({
    path: file.webkitRelativePath || file.name,
    file,
  }));
}

// fromDrop returns the dropped files, including those in dropped folders. The
// items are read at once because the browser clears them after the event.
export function fromDrop(data: DataTransfer): Promise<Picked[]> {
  const roots: FileSystemEntry[] = [];
  const plain: File[] = [];
  for (const item of data.items) {
    if (item.kind !== "file") continue;
    const entry = item.webkitGetAsEntry?.();
    if (entry) roots.push(entry);
    else {
      const file = item.getAsFile();
      if (file) plain.push(file);
    }
  }
  return collect(roots).then((found) => [
    ...found,
    ...plain.map((file) => ({ path: file.name, file })),
  ]);
}

async function collect(entries: FileSystemEntry[]): Promise<Picked[]> {
  const picked: Picked[] = [];
  const walk = async (entry: FileSystemEntry, path: string) => {
    if (entry.isFile) {
      const file = await new Promise<File>((resolve, reject) =>
        (entry as FileSystemFileEntry).file(resolve, reject),
      );
      picked.push({ path, file });
      return;
    }
    const reader = (entry as FileSystemDirectoryEntry).createReader();
    // readEntries returns a directory in parts, until an empty one.
    for (;;) {
      const part = await new Promise<FileSystemEntry[]>((resolve, reject) =>
        reader.readEntries(resolve, reject),
      );
      if (!part.length) break;
      for (const child of part) await walk(child, path + "/" + child.name);
    }
  };
  for (const entry of entries) await walk(entry, entry.name);
  return picked;
}

// tops returns the top-level names the files take in the target directory:
// the files' own names, or those of the folders that hold them.
export function tops(picked: Picked[]): string[] {
  return [...new Set(picked.map(({ path }) => path.split("/")[0]))];
}
