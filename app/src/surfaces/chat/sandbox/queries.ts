import {
  infiniteQueryOptions,
  type QueryClient,
  queryOptions,
} from "@tanstack/react-query";
import type { Api } from "../../../client/api.ts";
import { textOf } from "./fileText.ts";

// A page of the directory at the path of the session's workspace, or of
// the workspace itself. The files are read again when the agent's tools
// have worked, and when the person asks.
export const entriesQuery = (api: Api, session: string, path: string) =>
  infiniteQueryOptions({
    queryKey: ["workspace", session, path],
    queryFn: ({ pageParam, signal }) =>
      api.entries(session, path, pageParam, signal),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next,
    staleTime: Infinity,
    retry: false,
  });

// What the session's workspace has whose name has the words.
export const foundQuery = (api: Api, session: string, words: string) =>
  queryOptions({
    queryKey: ["workspace-found", session, words],
    queryFn: ({ signal }) => api.found(session, words, signal),
    staleTime: Infinity,
    retry: false,
  });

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
  return queryOptions({
    queryKey: ["workspace-file", session, path],
    queryFn: async ({ signal }): Promise<FileRead> => {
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
  });
}

// The largest picture or PDF that is read to be shown, in bytes.
export const largest = 32 * 1024 * 1024;

// The bytes of the file at the path of the session's workspace, to be
// shown as a picture or as the pages of a PDF: none of a file that is too
// large for that.
export function bytesQuery(api: Api, session: string, path: string) {
  return queryOptions({
    queryKey: ["workspace-bytes", session, path],
    queryFn: async ({ signal }): Promise<{ size: number; bytes?: Blob }> => {
      const read = await api.file(session, path, largest + 1, signal);
      const size = read.size ?? read.bytes.size;
      return size > largest ? { size } : { size, bytes: read.bytes };
    },
    staleTime: Infinity,
    retry: false,
  });
}

// The largest picture of a workspace that is read to be drawn in a text,
// in bytes.
const pictured = 16 * 1024 * 1024;

// The bytes of a picture of the session's workspace that a text draws.
export const pictureQuery = (api: Api, session: string, path: string) =>
  queryOptions({
    queryKey: ["workspace-picture", session, path],
    queryFn: async ({ signal }) => {
      const read = await api.file(session, path, pictured + 1, signal);
      if ((read.size ?? read.bytes.size) > pictured) {
        throw new Error("the picture is too large");
      }
      return read.bytes;
    },
    staleTime: Infinity,
    retry: false,
  });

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
