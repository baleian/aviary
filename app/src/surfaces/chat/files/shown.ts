import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import type { Api, Block, Part, Read } from "../../../client/api.ts";
import { useSeen } from "../../../ui/seen.ts";
import { type Kind, kindOf } from "./kind.ts";
import { thumbnail } from "./thumbnail.ts";

// A file that a conversation shows: one of a message, or one that the
// person chose for the message that they write.
export interface Shown {
  // Which of the files that are shown it is.
  key: string;
  name: string;
  kind: Kind;
  // What the same file has wherever it is, if that is known.
  digest?: string;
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
  const bytes = decoded(part.raw ?? "", part.mediaType) ?? new Blob([]);
  return { key, name, kind, ...held(bytes) };
}

// The bytes that the text has in base64, of the media type, if it is that.
function decoded(text: string, type?: string): Blob | undefined {
  try {
    const bytes = Uint8Array.from(atob(text), (byte) => byte.charCodeAt(0));
    return new Blob([bytes], { type });
  } catch {
    return undefined;
  }
}

// The file that a piece of content is: a picture or a sound with its bytes, or
// a file with its text or its bytes, which the piece has or tells where to
// read. A piece that only says where something is is no file here. named is
// what one without a name of its own is called.
export function given(
  api: Api,
  block: Block,
  named?: string,
): Shown | undefined {
  const { resource, url } = block;
  const encoded = block.data ?? resource?.blob;
  const type =
    block.mimeType ??
    resource?.mimeType ??
    (resource?.text !== undefined ? "text/plain" : "");
  const bytes = url
    ? undefined
    : encoded !== undefined
      ? decoded(encoded, type)
      : resource?.text !== undefined
        ? new Blob([resource.text], { type })
        : undefined;
  if (!bytes && !url) return undefined;
  const name = nameOf(block, type, named);
  // Without an address it is short, and so is what tells it from others.
  const digest = url ? block.digest : `${type} ${encoded ?? resource!.text}`;
  return {
    key: url ?? digest!,
    name,
    kind: kindOf(name, type),
    digest,
    ...(bytes
      ? held(bytes)
      : { size: block.size, read: (first) => api.read(url!, first) }),
  };
}

// The files among the pieces, each with a key of its own.
export function filesIn(api: Api, pieces: Block[], named?: string): Shown[] {
  const had = new Map<string, number>();
  return pieces.flatMap((piece) => {
    const file = given(api, piece, named);
    if (!file) return [];
    const nth = had.get(file.key) ?? 0;
    had.set(file.key, nth + 1);
    return nth > 0 ? { ...file, key: `${file.key} ${nth}` } : file;
  });
}

// The files without those that are the same as one before: an agent can get a
// picture, and then read it from where it was saved.
export function distinctOf(files: Shown[]): Shown[] {
  const had = new Set<string>();
  return files.filter(({ digest }) => {
    if (digest === undefined) return true;
    if (had.has(digest)) return false;
    had.add(digest);
    return true;
  });
}

// A file that the server had no room to keep.
export type Lost = Pick<Shown, "name" | "digest">;

// Those among the pieces. named is as for the ones that can be read.
export function lostIn(pieces: Block[], named?: string): Lost[] {
  return pieces
    .filter(({ dropped }) => dropped)
    .map((piece) => {
      const type = piece.mimeType ?? piece.resource?.mimeType ?? "";
      return { name: nameOf(piece, type, named), digest: piece.digest };
    });
}

// What the file of a piece is called: as it is named, or by the end of where
// it is, or by what it is.
function nameOf(block: Block, type: string, named?: string): string {
  return (
    block.name ||
    (block.uri ?? block.resource?.uri)?.split(/[\\/]/).at(-1) ||
    (named
      ? suited(named, type)
      : `${block.type === "resource" ? "file" : block.type}${extensionOf(type)}`)
  );
}

// The name with the extension of files of the media type: a tool can send a
// picture in another format than that of the file that it is of.
function suited(name: string, type: string): string {
  const extension = extensionOf(type);
  if (!extension || kindOf(name).type === type) return name;
  const dot = name.lastIndexOf(".");
  return (dot > 0 ? name.slice(0, dot) : name) + extension;
}

// The extension that files of the media type have, with its dot, if the
// type tells one: ".png" for image/png, ".svg" for image/svg+xml.
function extensionOf(type: string): string {
  const named = /^[a-z]+\/(?:x-)?([a-z0-9]+)/.exec(type)?.[1];
  return named ? `.${named === "jpeg" ? "jpg" : named}` : "";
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
// a picture or a PDF. The file is read only once near is true.
export function useThumbnail(file: Shown, near: boolean): string | undefined {
  const { data } = useQuery({
    queryKey: ["thumbnail", file.key],
    queryFn: async () => {
      const { bytes, size } = await file.read(largest + 1);
      if ((size ?? bytes.size) > largest) return null;
      return thumbnail(bytes, file.kind);
    },
    enabled:
      near &&
      (file.kind.view === "image" || file.kind.view === "pdf") &&
      (file.size ?? 0) <= largest,
    // A file does not change.
    staleTime: Infinity,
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

// A ref for an element, and whether the element has come into view, or been
// as many pixels from it, or something else has it count as if it had.
export function useNear(before = 0) {
  const [near, setNear] = useState(typeof IntersectionObserver === "undefined");
  const come = () => setNear(true);
  return [useSeen(come, before), near, come] as const;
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
