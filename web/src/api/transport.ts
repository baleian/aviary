import { http } from "./http.ts";

// The response to a request. Header names are in lower case.
export interface Reply {
  status: number;
  headers: Record<string, string>;
  body: unknown;
}

// A server-sent event. The data is JSON text.
export interface ServerEvent {
  id: string;
  type: string;
  data: string;
}

// A stream calls onOpen once the API has accepted it, then onEvent for each
// event, and finally either onEnd when the API ends the stream, or onError
// when the API rejects it or the connection breaks.
export interface StreamHandlers {
  onOpen: () => void;
  onEvent: (event: ServerEvent) => void;
  onEnd: () => void;
  onError: (error: Reply | Error) => void;
}

// A Transport carries the web UI's requests to the API.
export interface Transport {
  // send returns the response to a request, whatever its status. It fails
  // only if no response comes.
  send(
    method: string,
    path: string,
    options: { token: string; body?: unknown },
  ): Promise<Reply>;

  // upload sends the file as the request body, with the file's type, by
  // POST unless method is PUT, and returns the response. onProgress is
  // called with the number of bytes sent. signal aborts the upload, which
  // then fails with an AbortError.
  upload(
    path: string,
    options: {
      token: string;
      file: Blob;
      method?: "POST" | "PUT";
      onProgress?: (sent: number) => void;
      signal?: AbortSignal;
    },
  ): Promise<Reply>;

  // download returns the response to a GET, with its file if the request
  // succeeded: the whole file, or only its first bytes if first is set.
  download(
    path: string,
    options: { token: string; first?: number },
  ): Promise<Reply & { file?: Blob }>;

  // fetch sends a request as the browser's fetch does, and returns the
  // response whatever its status. It carries the requests of a client that
  // speaks a protocol of its own to the API: A2A.
  fetch(url: string, init: RequestInit): Promise<Response>;

  // stream follows the server-sent events at path, resuming after the event
  // with the ID after if it is given. It returns a function that closes the
  // stream, after which no handler is called.
  stream(
    path: string,
    options: { token: string; after?: string },
    handlers: StreamHandlers,
  ): () => void;
}

let chosen: Promise<Transport> | undefined;

// transport returns the web UI's transport: HTTP, or the mock backend, which
// answers from example data in the browser.
export function transport(): Promise<Transport> {
  chosen ??= __FAKE_API__
    ? import("./fake.ts").then((module) => module.fake())
    : Promise.resolve(http);
  return chosen;
}
