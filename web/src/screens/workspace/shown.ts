import { useQuery } from "@tanstack/react-query";
import { type RefObject, useEffect, useState } from "react";
import { api } from "../../api/client.ts";
import type { Attachment } from "../../api/types.ts";
import { type Kind, kindOf } from "../../lib/files.ts";
import { thumbnail } from "../../lib/thumbnail.ts";

// Shown is a file the workspace shows: a message's attachment, or a file
// chosen for the message being written.
export interface Shown {
  // Unique among the shown files.
  key: string;
  name: string;
  // In bytes.
  size: number;
  kind: Kind;
  // read returns the file, or at most its first `first` bytes.
  read: (first?: number) => Promise<Blob>;
}

// carriedFile returns an attachment, read from the API.
export function carriedFile(attachment: Attachment): Shown {
  return {
    key: attachment.id,
    name: attachment.name,
    size: attachment.size,
    kind: kindOf(attachment.name, attachment.media_type),
    read: (first) => api.download("/v1/attachments/" + attachment.id, first),
  };
}

// chosenKey returns the key of a file chosen in the browser, from its number.
export const chosenKey = (key: number) => "chosen-" + key;

// chosenFile returns a file chosen in the browser.
export function chosenFile(key: number, file: File): Shown {
  return {
    key: chosenKey(key),
    name: file.name,
    size: file.size,
    kind: kindOf(file.name, file.type),
    read: (first) => Promise.resolve(file.slice(0, first, file.type)),
  };
}

// thumbnailKey is the query key of a file's thumbnail.
export const thumbnailKey = (key: string) => ["thumbnail", key];

// The largest file read for a thumbnail, in bytes.
const LARGEST = 16 << 20;

// useThumbnail returns the URL of the file's thumbnail once it is made. The
// file is read only while reads is true, and only once.
export function useThumbnail(file: Shown, reads: boolean): string | undefined {
  const { data } = useQuery({
    queryKey: thumbnailKey(file.key),
    queryFn: async () => thumbnail(await file.read(), file.kind),
    enabled:
      reads &&
      (file.kind.view === "image" || file.kind.view === "pdf") &&
      file.size <= LARGEST,
    staleTime: Infinity,
    gcTime: Infinity,
    retry: false,
  });
  return data ?? undefined;
}

// useNear reports whether the element is near the viewport. With once, it
// stays true after the first time.
export function useNear(
  element: RefObject<Element | null>,
  once = false,
): boolean {
  const [near, setNear] = useState(typeof IntersectionObserver === "undefined");
  useEffect(() => {
    const node = element.current;
    if (!node || typeof IntersectionObserver === "undefined") return;
    const observer = new IntersectionObserver(
      (entries) => {
        const now = entries.at(-1)!.isIntersecting;
        if (now && once) observer.disconnect();
        if (now || !once) setNear(now);
      },
      { rootMargin: "240px" },
    );
    observer.observe(node);
    return () => observer.disconnect();
  }, [element, once]);
  return near;
}
