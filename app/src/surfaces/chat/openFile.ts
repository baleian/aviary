import type { QueryClient } from "@tanstack/react-query";
import { createContext, useContext } from "react";
import type { Api } from "../../client/api.ts";
import { textOf } from "./fileText.ts";

// A file of a session's workspace that is open to be read and written, by
// its path. unsaved tells that the person wrote in it what is not saved,
// and from which version of the file. source tells of a file that can be
// drawn, as Markdown is, whether it shows as it is written: until the
// person has chosen, one with a text in it is drawn.
export interface OpenFile {
  path: string;
  unsaved?: { from?: string };
  source?: boolean;
}

// The files of the session that shows that are open, in the order in
// which they opened, and what changes them.
export interface OpenFiles {
  files: readonly OpenFile[];
  // The one of them that shows, by its path.
  at?: string;
  // Opens the file at the path, unless it is open, and shows it.
  open: (path: string) => void;
  // Closes the files at the paths: once the person has let go of what
  // they wrote in them and did not save.
  close: (paths: readonly string[]) => void;
  // What the person wrote in the file and has not saved.
  text: (path: string) => string | undefined;
  // Keeps what the person wrote in the file, from the version of it: or
  // with no text, that nothing of it is unsaved.
  write: (path: string, text?: string, from?: string) => void;
  // Shows the file as it is written, or drawn.
  show: (path: string, source: boolean) => void;
  // An open file is at another path once it was moved, itself or a
  // directory above it, and is open no longer once it was deleted.
  moved: (from: string, to: string) => void;
  removed: (path: string) => void;
}

export const OpenFileContext = createContext<OpenFiles | null>(null);

export function useOpenFile(): OpenFiles {
  const files = useContext(OpenFileContext);
  if (!files) throw new Error("no session's panels above this component");
  return files;
}

// How much of a file is read to be shown and written, in bytes: a larger
// one shows its beginning, and is not written here.
export const most = 1024 * 1024;

// What was read of a file to show it: its text, if it is text, the
// version that it was read at, how large the file is, and whether all of
// it was read.
export interface FileRead {
  text?: string;
  version?: string;
  size: number;
  whole: boolean;
}

// The file at the path of the session's workspace, as it is shown. It is
// read again when the workspace is, as after the agent's tools worked.
export function fileQuery(api: Api, session: string, path: string) {
  return {
    queryKey: ["workspace-file", session, path],
    queryFn: async ({ signal }: { signal: AbortSignal }): Promise<FileRead> => {
      let read = await api.file(session, path, most + 1, signal);
      // A file with nothing in it tells its version when it is read whole.
      if (read.version === undefined && read.size === 0) {
        read = await api.file(session, path, undefined, signal);
      }
      const size = read.size ?? read.bytes.size;
      const whole = size <= most;
      return {
        text: textOf(await read.bytes.slice(0, most).arrayBuffer(), whole),
        version: read.version,
        size,
        whole,
      };
    },
    staleTime: Infinity,
    retry: false,
  };
}

// The largest picture or PDF that is read to be shown, in bytes.
export const largest = 32 * 1024 * 1024;

// The bytes of the file at the path of the session's workspace, to be
// shown as a picture or as the pages of a PDF: none of a file that is too
// large for that.
export function bytesQuery(api: Api, session: string, path: string) {
  return {
    queryKey: ["workspace-bytes", session, path],
    queryFn: async ({ signal }: { signal: AbortSignal }) => {
      const read = await api.file(session, path, largest + 1, signal);
      const size = read.size ?? read.bytes.size;
      return size > largest ? { size } : { size, bytes: read.bytes };
    },
    staleTime: Infinity,
    retry: false,
  };
}

// Reads the session's workspace again: the directories that show, what
// was found in it, and the files that are open with the pictures in them.
export function reread(queryClient: QueryClient, session: string) {
  return Promise.all(
    [
      "workspace",
      "workspace-found",
      "workspace-file",
      "workspace-bytes",
      "workspace-picture",
    ].map((what) =>
      queryClient.invalidateQueries({ queryKey: [what, session] }),
    ),
  );
}
