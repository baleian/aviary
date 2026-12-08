import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import type { Api, Part, Read } from "../../client/api.ts";
import { useSeen } from "../../ui/seen.ts";
import { type Kind, kindOf } from "./files.ts";
import { thumbnail } from "./thumbnail.ts";

// A file that a conversation shows: one of a message, or one that the
// person chose for the message that they write.
export interface Shown {
  // Which of the files that are shown it is.
  key: string;
  name: string;
  kind: Kind;
  // How large it is, in bytes, if that is known before it is read.
  size?: number;
  // Reads the file, or with first as many bytes from its beginning.
  read: (first?: number) => Promise<Read>;
}

// A file of a message: one that the message names by its address, which is
// read from the API as whoever reads the session may, or one whose bytes
// the message has. key tells it from the other files that are shown.
export function carried(api: Api, part: Part, key: string): Shown {
  const name = part.filename || "File";
  const kind = kindOf(name, part.mediaType);
  if (part.url !== undefined) {
    const { url } = part;
    return { key: url, name, kind, read: (first) => api.read(url, first) };
  }
  const bytes = new Blob(
    [Uint8Array.from(atob(part.raw ?? ""), (byte) => byte.charCodeAt(0))],
    { type: part.mediaType },
  );
  return { key, name, kind, ...held(bytes) };
}

// A file that the person chose on the device. key tells it from the others
// of the message.
export function chosen(key: number, file: File): Shown {
  return {
    key: `chosen-${key}`,
    name: file.name,
    kind: kindOf(file.name, file.type),
    ...held(file),
  };
}

// How a file whose bytes are here is read.
function held(bytes: Blob): Pick<Shown, "size" | "read"> {
  return {
    size: bytes.size,
    read: async (first) => ({
      bytes: bytes.slice(0, first, bytes.type),
      size: bytes.size,
    }),
  };
}

// The largest file that is read for its thumbnail, in bytes.
const largest = 16 * 1024 * 1024;

// The address of a thumbnail of the file, once it is made, if the file is
// a picture. The file is read only once near is true.
export function useThumbnail(file: Shown, near: boolean): string | undefined {
  const { data } = useQuery({
    queryKey: ["thumbnail", file.key],
    queryFn: async () => {
      const { bytes, size } = await file.read(largest + 1);
      if ((size ?? bytes.size) > largest) return null;
      return thumbnail(bytes, file.kind);
    },
    enabled: near && file.kind.view === "image" && (file.size ?? 0) <= largest,
    // A file does not change.
    staleTime: Infinity,
    gcTime: Infinity,
    retry: false,
  });
  return data ?? undefined;
}

// How large the file is, in bytes, once that is known: the API tells of a
// file that a message names when the first byte of it is read, which is
// done only once near is true.
export function useSize(file: Shown, near: boolean): number | undefined {
  const { data } = useQuery({
    queryKey: ["size", file.key],
    queryFn: async () => (await file.read(1)).size ?? null,
    enabled: near && file.size === undefined,
    staleTime: Infinity,
    retry: false,
  });
  return file.size ?? data ?? undefined;
}

// A ref for an element, and whether the element has come into view.
export function useNear() {
  const [near, setNear] = useState(typeof IntersectionObserver === "undefined");
  return [useSeen(() => setNear(true)), near] as const;
}

// Saves the bytes on the device, under the name.
export function save(name: string, bytes: Blob) {
  const address = URL.createObjectURL(bytes);
  const link = document.createElement("a");
  link.href = address;
  link.download = name;
  link.click();
  URL.revokeObjectURL(address);
}
