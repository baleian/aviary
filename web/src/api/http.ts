import { EventSourceParserStream } from "eventsource-parser/stream";
import type { StreamHandlers, Transport } from "./transport.ts";

let address = "";

// reach sets the API's URL, if it is at another origin than the web UI.
export function reach(api: string) {
  address = api;
}

// origin returns the address of the API.
export function origin(): string {
  return address || location.origin;
}

// http sends requests to the API, at the web UI's origin unless reach set
// another.
export const http: Transport = {
  fetch: (url, init) => fetch(url, init),

  async send(method, path, { token, body }) {
    const headers: Record<string, string> = {};
    if (token) headers["Authorization"] = "Bearer " + token;
    if (body !== undefined) headers["Content-Type"] = "application/json";
    const response = await fetch(address + path, {
      method,
      headers,
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    return {
      status: response.status,
      headers: Object.fromEntries(response.headers),
      body: decode(await response.text()),
    };
  },

  // fetch does not report upload progress, so the file goes with an
  // XMLHttpRequest.
  upload(path, { token, file, method = "POST", onProgress, signal }) {
    return new Promise((resolve, reject) => {
      const request = new XMLHttpRequest();
      request.open(method, address + path);
      const given = () =>
        reject(new DOMException("the upload was given up", "AbortError"));
      if (signal?.aborted) return given();
      signal?.addEventListener("abort", () => {
        request.onabort = given;
        request.abort();
      });
      if (token) request.setRequestHeader("Authorization", "Bearer " + token);
      request.setRequestHeader(
        "Content-Type",
        file.type || "application/octet-stream",
      );
      request.upload.onprogress = (event) => onProgress?.(event.loaded);
      request.onload = () =>
        resolve({
          status: request.status,
          headers: headersOf(request.getAllResponseHeaders()),
          body: decode(request.responseText),
        });
      request.onerror = () =>
        reject(new TypeError("the file could not be sent"));
      request.onabort = request.onerror;
      request.send(file);
    });
  },

  async download(path, { token, first }) {
    const headers: Record<string, string> = {};
    if (token) headers["Authorization"] = "Bearer " + token;
    const response = await fetch(address + path, { headers });
    const reply = {
      status: response.status,
      headers: Object.fromEntries(response.headers),
    };
    if (!response.ok) return { ...reply, body: decode(await response.text()) };
    const file =
      first === undefined || !response.body
        ? await response.blob()
        : await begin(response.body, first, reply.headers["content-type"]);
    return { ...reply, body: null, file };
  },

  stream(path, { token, after }, handlers) {
    const closing = new AbortController();
    const headers: Record<string, string> = { Accept: "text/event-stream" };
    if (token) headers["Authorization"] = "Bearer " + token;
    if (after) headers["Last-Event-ID"] = after;
    follow(address + path, headers, closing.signal, handlers).catch((error) => {
      if (!closing.signal.aborted) handlers.onError(error);
    });
    return () => closing.abort();
  },
};

// follow reads a server-sent event stream to its end. It does not use
// EventSource, which cannot send the Authorization header.
async function follow(
  path: string,
  headers: Record<string, string>,
  signal: AbortSignal,
  handlers: StreamHandlers,
) {
  const response = await fetch(path, { headers, signal });
  if (!response.ok || !response.body) {
    handlers.onError({
      status: response.status,
      headers: Object.fromEntries(response.headers),
      body: decode(await response.text()),
    });
    return;
  }
  handlers.onOpen();
  const events = response.body
    .pipeThrough(new TextDecoderStream())
    .pipeThrough(new EventSourceParserStream());
  for await (const event of events) {
    if (signal.aborted) return;
    handlers.onEvent({
      id: event.id ?? "",
      type: event.event ?? "message",
      data: event.data,
    });
  }
  if (!signal.aborted) handlers.onEnd();
}

// begin reads the first bytes of a body and cancels the rest.
async function begin(
  body: ReadableStream<Uint8Array<ArrayBuffer>>,
  bytes: number,
  type = "",
): Promise<Blob> {
  const reader = body.getReader();
  const parts: Uint8Array<ArrayBuffer>[] = [];
  for (let read = 0; read < bytes;) {
    const { done, value } = await reader.read();
    if (done) break;
    parts.push(value);
    read += value.length;
  }
  await reader.cancel();
  return new Blob(parts).slice(0, bytes, type);
}

// headersOf parses the response headers that XMLHttpRequest returns, one per
// line, with the names in lower case.
function headersOf(lines: string): Record<string, string> {
  const headers: Record<string, string> = {};
  for (const line of lines.trim().split(/[\r\n]+/)) {
    const [name, ...value] = line.split(": ");
    if (name) headers[name.toLowerCase()] = value.join(": ");
  }
  return headers;
}

// decode parses a response body as JSON, or returns null. A proxy in front
// of the API may answer with something other than JSON.
function decode(text: string): unknown {
  if (!text) return null;
  try {
    return JSON.parse(text);
  } catch {
    return null;
  }
}
