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
  // A replaceable tool image already held by the stream. Reuse it on
  // mount without keeping a second cache after the view closes.
  liveImage?: Blob;
  // How large it is, in bytes, if that is known before it is read.
  size?: number;
  // Reads the file, or with first as many bytes from its beginning.
  read: (first?: number) => Promise<Read>;
}

// A picture among others, or the place of one that is still to come.
export type Place = Shown | { key: string; coming: true };

export const isRead = (place: Shown | { coming: true }): place is Shown =>
  !("coming" in place);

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
  return { key, name, kind, ...held(decoded(part.raw ?? "", part.mediaType)) };
}

// The bytes that the text has in base64, of the media type.
function decoded(text: string, type?: string): Blob {
  return new Blob([Uint8Array.from(atob(text), (byte) => byte.charCodeAt(0))], {
    type,
  });
}

// The file that a piece of content is, if the piece has it whole or as the
// API sends it: a picture or a sound with its bytes, or a file with its text
// or its bytes. A piece that only says where something is is no file here.
// key tells the file from the others that are shown, and named is what one
// without a name of its own is called.
export function given(
  api: Api,
  block: Block,
  key: string,
  { live = false, named }: { live?: boolean; named?: string } = {},
): Shown | undefined {
  const { resource, url } = block;
  const bytes =
    block.bytes instanceof Blob
      ? block.bytes
      : block.data !== undefined
        ? decoded(block.data, block.mimeType)
        : resource?.blob !== undefined
          ? decoded(resource.blob, resource.mimeType)
          : resource?.text !== undefined
            ? new Blob([resource.text], {
                type: resource.mimeType ?? "text/plain",
              })
            : undefined;
  if (!bytes && !url) return undefined;
  const type = bytes?.type || (block.mimeType ?? resource?.mimeType ?? "");
  const name = nameOf(block, type, named);
  const kind = kindOf(name, type);
  return {
    key: url ?? key,
    name,
    kind,
    ...(bytes
      ? held(bytes)
      : { size: block.size, read: (first) => api.read(url!, first) }),
    ...(live && bytes && kind.view === "image" && { liveImage: bytes }),
  };
}

// A file that the server had no room to keep.
export type Lost = Pick<Shown, "name" | "size">;

// Those among the pieces. named is as for the ones that can be read.
export function lostIn(pieces: Block[], named?: string): Lost[] {
  return pieces
    .filter(({ dropped }) => dropped)
    .map((piece) => {
      const type = piece.mimeType ?? piece.resource?.mimeType ?? "";
      return { name: nameOf(piece, type, named), size: piece.size };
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
    ...(file.liveImage && { gcTime: 0 }),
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
    ...(file.liveImage && { gcTime: 0 }),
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
