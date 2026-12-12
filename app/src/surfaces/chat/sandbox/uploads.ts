import { useRef, useState } from "react";
import type { Api } from "../../../client/api.ts";
import { useApi } from "../../../shell/queries.ts";
import { said } from "../../../ui/said.ts";
import { under } from "./paths.ts";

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
        progress.failed.push({ picked, why: said(error) });
      }
      tell({ ...progress, failed: [...progress.failed] });
    }
  };
  await Promise.all(Array.from({ length: atOnce }, one));
  return progress;
}

// An upload to a directory of the workspace, and how far it is: until it
// is over, and after it while some of its files were not uploaded.
type Sending = { directory: string; over: boolean } & Progress;

// The files that would replace what the directory has, until the person
// has said whether they may.
interface Replacing {
  directory: string;
  files: Picked[];
  names: string[];
}

export type Uploads = ReturnType<typeof useUploads>;

// What uploads files to the directories of the session's workspace, once
// the person has allowed what they would replace there. shown opens the
// directory that the files go to, refresh reads the workspace again once
// they are there, and failed tells why files were not uploaded, or that
// nothing failed.
export function useUploads(
  session: string,
  {
    shown,
    refresh,
    failed,
  }: {
    shown: (directory: string) => void;
    refresh: () => Promise<unknown>;
    failed: (why?: string) => void;
  },
) {
  const api = useApi();
  const [sending, setSending] = useState<Sending>();
  const stopping = useRef<AbortController>(null);
  const [replacing, setReplacing] = useState<Replacing>();
  const [replaces, setReplaces] = useState(false);
  const send = async (directory: string, files: readonly Picked[]) => {
    const stop = new AbortController();
    stopping.current = stop;
    failed(undefined);
    setSending({
      directory,
      over: false,
      total: files.length,
      done: 0,
      failed: [],
    });
    // The directories above show what arrives in them.
    if (directory !== "") shown(directory);
    const progress = await upload(
      api,
      session,
      directory,
      files,
      (now) => setSending({ directory, over: false, ...now }),
      stop.signal,
    );
    await refresh();
    setSending(
      progress.failed.length > 0 && !stop.signal.aborted
        ? { directory, over: true, ...progress }
        : undefined,
    );
  };
  // Uploads the files to the directory, once the person has allowed what
  // they would replace there.
  const bring = async (directory: string, files: Picked[]) => {
    if (files.length === 0) return;
    try {
      const names = [...new Set(files.map(({ path }) => path.split("/")[0]!))];
      const there = await taken(api, session, directory, names);
      if (there.length > 0) {
        setReplacing({ directory, files, names: there });
        setReplaces(true);
        return;
      }
    } catch (error) {
      failed(`Not uploaded: ${said(error)}`);
      return;
    }
    await send(directory, files);
  };
  return {
    bring,
    send,
    sending,
    replacing,
    replaces,
    stop: () => {
      stopping.current?.abort();
      setSending(undefined);
      void refresh();
    },
    dismiss: () => setSending(undefined),
    unask: () => setReplaces(false),
  };
}
