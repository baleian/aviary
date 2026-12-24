import {
  type QueryClient,
  queryOptions,
  useQueries,
  useQueryClient,
} from "@tanstack/react-query";
import { useMemo } from "react";
import { isRead, type Place, type Shown } from "./shown.ts";

// The bytes of a picture, which all that show it share.
export const pictureQuery = (file: Shown) =>
  queryOptions({
    queryKey: ["picture", file.key],
    queryFn: async () => (await file.read()).bytes,
    // A file does not change.
    staleTime: Infinity,
    initialData: file.liveImage,
    gcTime: file.liveImage ? 0 : 60_000,
    retry: false,
  });

// The pictures without those that are the same as one before: an agent can
// get a picture, and then read it from where it was saved. One that is as
// large as one before is left out until it is known to be another, and unsure
// tells that there is such a one.
export function useDistinct(files: Place[]): {
  distinct: Place[];
  unsure: boolean;
} {
  const client = useQueryClient();
  const alike = useMemo(() => {
    const read = files.filter(isRead);
    return read.flatMap((file, at) => {
      const before = read
        .slice(0, at)
        .filter(({ size }) => size !== undefined && size === file.size);
      return before.length > 0 ? { file, before } : [];
    });
  }, [files]);
  const repeated = useQueries({
    queries: alike.map(({ file, before }) => ({
      queryKey: ["repeated", file.key, ...before.map(({ key }) => key)],
      queryFn: () => isOneOf(client, file, before),
      staleTime: Infinity,
      gcTime: file.liveImage ? 0 : 60_000,
      retry: false,
    })),
    combine: (all) =>
      all.map(({ data, isError }) => data ?? (isError ? false : undefined)),
  });
  const distinct = useMemo(() => {
    const again = new Set<Place>(
      alike.flatMap(({ file }, at) => (repeated[at] === false ? [] : file)),
    );
    return again.size > 0 ? files.filter((file) => !again.has(file)) : files;
  }, [files, alike, repeated]);
  return { distinct, unsure: repeated.includes(undefined) };
}

// Whether the picture is the same as one of the others.
async function isOneOf(client: QueryClient, file: Shown, others: Shown[]) {
  const bytesOf = async (of: Shown) => {
    const read = await client.fetchQuery(pictureQuery(of));
    return new Uint8Array(await read.arrayBuffer());
  };
  const bytes = await bytesOf(file);
  for (const other of others) {
    if (same(bytes, await bytesOf(other))) return true;
  }
  return false;
}

function same(some: Uint8Array, others: Uint8Array): boolean {
  if (some.length !== others.length) return false;
  for (let at = 0; at < some.length; at++) {
    if (some[at] !== others[at]) return false;
  }
  return true;
}
