import type { Api } from "../../client/api.ts";

// A file to upload, with its path below the directory that it goes to: its
// name, or for a file of a folder its path from the folder's name on.
export interface Picked {
  path: string;
  file: File;
}

// The files that the person chose on the device. One of a folder has its
// path in the folder.
export function chosen(files: Iterable<File>): Picked[] {
  return [...files].map((file) => ({
    path: file.webkitRelativePath || file.name,
    file,
  }));
}

// What was dropped, to be read once the drop is over: a browser lets go
// of what a drop carries when the handler of the drop returns.
export function dropped(transfer: DataTransfer): () => Promise<Picked[]> {
  const entries: FileSystemEntry[] = [];
  const files: File[] = [];
  for (const item of transfer.items) {
    if (item.kind !== "file") continue;
    const entry = item.webkitGetAsEntry?.();
    if (entry) entries.push(entry);
    else {
      const file = item.getAsFile();
      if (file) files.push(file);
    }
  }
  return async () => [
    ...chosen(files),
    ...(await Promise.all(entries.map((entry) => within(entry, "")))).flat(),
  ];
}

// The files at or below what was dropped, each at its path from there on.
async function within(
  entry: FileSystemEntry,
  above: string,
): Promise<Picked[]> {
  const path = above + entry.name;
  if (entry.isFile) {
    const file = await new Promise<File>((resolve, reject) =>
      (entry as FileSystemFileEntry).file(resolve, reject),
    );
    return [{ path, file }];
  }
  const reader = (entry as FileSystemDirectoryEntry).createReader();
  const held: FileSystemEntry[] = [];
  // A directory is read a batch at a time, until a batch is empty.
  for (;;) {
    const batch = await new Promise<FileSystemEntry[]>((resolve, reject) =>
      reader.readEntries(resolve, reject),
    );
    if (batch.length === 0) break;
    held.push(...batch);
  }
  return (
    await Promise.all(held.map((each) => within(each, `${path}/`)))
  ).flat();
}

// The path of what a directory of a workspace holds under the path.
export const under = (directory: string, path: string) =>
  directory === "" ? path : `${directory}/${path}`;

// Those of the names that the directory of the session's workspace has
// already: every page of it is read.
export async function taken(
  api: Api,
  session: string,
  directory: string,
  names: readonly string[],
): Promise<string[]> {
  const has = new Set<string>();
  let after: string | undefined;
  do {
    const page = await api.entries(session, directory, after);
    for (const entry of page.entries) has.add(entry.name);
    after = page.next;
  } while (after);
  return names.filter((name) => has.has(name));
}

// How an upload is: how many of its files are there, and those that were
// not uploaded, each with why.
export interface Progress {
  total: number;
  done: number;
  failed: { picked: Picked; why: string }[];
}

// How many files are uploaded at once.
const atOnce = 3;

// Uploads the files to the directory of the session's workspace, a few at
// a time, and tells how far it is after each. It resolves once all are
// uploaded or were refused, and leaves the rest once signal is aborted.
export async function upload(
  api: Api,
  session: string,
  directory: string,
  files: readonly Picked[],
  tell: (progress: Progress) => void,
  signal: AbortSignal,
): Promise<Progress> {
  const progress: Progress = { total: files.length, done: 0, failed: [] };
  const waiting = [...files];
  const one = async () => {
    for (;;) {
      const picked = waiting.shift();
      if (!picked || signal.aborted) return;
      try {
        await api.write(
          session,
          under(directory, picked.path),
          picked.file,
          {},
          signal,
        );
        progress.done++;
      } catch (error) {
        if (signal.aborted) return;
        progress.failed.push({
          picked,
          why: error instanceof Error ? error.message : String(error),
        });
      }
      tell({ ...progress, failed: [...progress.failed] });
    }
  };
  await Promise.all(Array.from({ length: atOnce }, one));
  return progress;
}
