// The files that the example installation keeps for messages to agents to
// name, as the API keeps them.
import type { Uploaded } from "../client/api.ts";
import { type Handler, notFound, refused } from "./answer.ts";
import { id } from "./installation.ts";

// The files that were uploaded, and how large one may be.
export const uploaded = new Map<string, { file: Uploaded; bytes: Blob }>();
const maxFileBytes = 1024 * 1024;

// Answers the requests that upload a file for a message to an agent, and
// that read a file back: all of it, or its beginning.
export const upload: Handler = (url, init) => {
  const method = init?.method ?? "GET";
  const kept = /^\/v1\/agents\/([^/]+)\/files$/.exec(url.pathname);
  if (method === "POST" && kept) {
    const bytes = init?.body as Blob;
    if (bytes.size > maxFileBytes) {
      return refused(413, "file_too_large", "the file is larger than 1 MiB");
    }
    const file: Uploaded = {
      id: id(10, 0, uploaded.size),
      url: "",
      name: url.searchParams.get("name") ?? "",
      media_type: new Headers(init?.headers).get("content-type") ?? undefined,
      size: bytes.size,
      created_at: new Date().toISOString(),
    };
    file.url = `${url.origin}/v1/files/${file.id}`;
    uploaded.set(file.id, { file, bytes });
    return Response.json(file, { status: 201 });
  }
  const named = /^\/v1\/files\/([^/]+)$/.exec(url.pathname);
  if (method !== "GET" || !named) return null;
  const had = uploaded.get(named[1]!);
  if (!had) return notFound("no such file");
  const headers = {
    "content-type": had.file.media_type ?? "application/octet-stream",
    "content-disposition": "attachment",
  };
  // All of the file, or the beginning that the request asks for.
  const first = /^bytes=0-(\d+)$/.exec(
    new Headers(init?.headers).get("range") ?? "",
  );
  if (!first) return new Response(had.bytes, { headers });
  const size = had.bytes.size;
  if (size === 0) {
    return Response.json(
      { code: "invalid_range", message: "the file has nothing in the range" },
      { status: 416, headers: { "content-range": "bytes */0" } },
    );
  }
  const last = Math.min(Number(first[1]), size - 1);
  return new Response(had.bytes.slice(0, last + 1), {
    status: 206,
    headers: { ...headers, "content-range": `bytes 0-${last}/${size}` },
  });
};
