import {
  type Reply,
  type ServerEvent,
  type Transport,
  transport,
} from "./transport.ts";
import type { Session } from "./types.ts";

// ApiError is the error of a request that the API rejected.
export class ApiError extends Error {
  readonly status: number;
  // The error code, such as "not_found", or "" if the response had none.
  readonly code: string;
  // The Retry-After delay in seconds, or 0.
  readonly retryAfter: number;

  constructor(status: number, body: unknown, headers: Record<string, string>) {
    const refusal = (body ?? {}) as { code?: unknown; message?: unknown };
    const message =
      typeof refusal.message === "string" && refusal.message
        ? refusal.message
        : `the request failed with status ${status}`;
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = typeof refusal.code === "string" ? refusal.code : "";
    this.retryAfter = Number(headers["retry-after"]) || 0;
  }
}

let token = "";

// authorize sets the token that requests carry: the signed-in caller's, or ""
// for none.
export function authorize(value: string) {
  token = value;
}

let renew: (() => Promise<void>) | undefined;
let renewing: Promise<void> | undefined;

// renewWith sets the function that renews the token after the API rejects
// it. The function authorizes the new token, if there is one, and the
// rejected request is then sent again, once.
export function renewWith(how: (() => Promise<void>) | undefined) {
  renew = how;
}

// renewed renews the token if requests still carry the rejected one, and
// reports whether they now carry another. Requests rejected at the same time
// wait for the same renewal.
async function renewed(refused: string): Promise<boolean> {
  if (refused && token === refused && renew) {
    renewing ??= renew()
      .catch(() => {})
      .finally(() => {
        renewing = undefined;
      });
    await renewing;
  }
  return token !== "" && token !== refused;
}

const refused = new Set<() => void>();

// onUnauthenticated calls listener whenever a request fails for lack of a
// valid token that could not be renewed. It returns a function that removes
// the listener.
export function onUnauthenticated(listener: () => void): () => void {
  refused.add(listener);
  return () => {
    refused.delete(listener);
  };
}

// answered sends a request and returns the reply. A request rejected for its
// token is sent again, once, with the renewed token. It throws an ApiError
// if the API rejects the request.
async function answered<R extends Reply>(
  ask: (carrier: Transport, token: string) => Promise<R>,
): Promise<R> {
  const carrier = await transport();
  const sent = token;
  let reply = await ask(carrier, sent);
  if (reply.status === 401 && (await renewed(sent))) {
    reply = await ask(carrier, token);
  }
  if (reply.status >= 400) throw refusal(reply);
  return reply;
}

// carried sends a request as fetch does, for a client that speaks a protocol
// of its own to the API, and returns the response: as the signed-in caller,
// and again, once, with the renewed token if the API rejects the token. It
// throws an ApiError if the API rejects the request.
export async function carried(
  input: RequestInfo | URL,
  init: RequestInit = {},
): Promise<Response> {
  const carrier = await transport();
  const ask = (bearer: string) => {
    const headers = new Headers(init.headers);
    if (bearer) headers.set("Authorization", "Bearer " + bearer);
    return carrier.fetch(String(input), { ...init, headers });
  };
  const sent = token;
  let response = await ask(sent);
  if (response.status === 401 && (await renewed(sent))) {
    response = await ask(token);
  }
  if (response.ok) return response;
  let body: unknown = null;
  try {
    body = await response.json();
  } catch {
    // A proxy in front of the API may answer with something other than
    // JSON.
  }
  throw refusal({
    status: response.status,
    headers: Object.fromEntries(response.headers),
    body: plain(body),
  });
}

// plain returns the body of a rejected request as the API's own errors have
// it. An error of the A2A protocol names the API's error for the refusal by
// its code, if the API has one. Otherwise its code is the protocol's reason,
// in lower case.
function plain(body: unknown): unknown {
  const error = (
    body as {
      error?: {
        message?: unknown;
        details?: { reason?: unknown; metadata?: { code?: unknown } }[];
      };
    } | null
  )?.error;
  if (!error) return body;
  const named = error.details?.find(
    (detail) => typeof detail.reason === "string",
  );
  const code = named?.metadata?.code ?? String(named?.reason ?? "");
  return { code: String(code).toLowerCase(), message: error.message };
}

async function send<T>(
  method: string,
  path: string,
  body?: unknown,
): Promise<T> {
  const reply = await answered((carrier, token) =>
    carrier.send(method, path, { token, body }),
  );
  return reply.body as T;
}

// Delays before a broken stream is reopened, in ms: longer each time, up to
// the last.
const RETRY = [1000, 2000, 5000, 15000];

// api sends requests to the API and returns the response bodies. It throws
// an ApiError if the API rejects a request.
export const api = {
  get: <T>(path: string) => send<T>("GET", path),
  post: <T>(path: string, body?: unknown) => send<T>("POST", path, body),
  put: <T>(path: string, body: unknown) => send<T>("PUT", path, body),
  patch: <T>(path: string, body: unknown) => send<T>("PATCH", path, body),
  delete: <T>(path: string) => send<T>("DELETE", path),

  // upload POSTs a file as the request body and returns the response body.
  // onProgress is called with the number of bytes sent.
  async upload<T>(
    path: string,
    file: Blob,
    onProgress?: (sent: number) => void,
  ): Promise<T> {
    const reply = await answered((carrier, token) =>
      carrier.upload(path, { token, file, onProgress }),
    );
    return reply.body as T;
  },

  // store PUTs a file at path and returns the response body. signal aborts
  // the upload.
  async store<T>(
    path: string,
    file: Blob,
    options: { onProgress?: (sent: number) => void; signal?: AbortSignal } = {},
  ): Promise<T> {
    const reply = await answered((carrier, token) =>
      carrier.upload(path, { token, file, method: "PUT", ...options }),
    );
    return reply.body as T;
  },

  // download GETs a file, or only its first bytes if first is set.
  async download(path: string, first?: number): Promise<Blob> {
    const reply = await answered((carrier, token) =>
      carrier.download(path, { token, first }),
    );
    return reply.file!;
  },

  // changes follows a project's changes: GET /v1/projects/{id}/events. It
  // calls onSession with the new state of each changed session that the
  // caller may read. The stream does not replay earlier changes, so
  // onOpen is called each time it opens: data loaded before then may be
  // stale. The stream reopens when the API ends it or the connection breaks,
  // and gives up with onError if the API rejects it. changes returns a
  // function that stops following.
  changes(
    project: string,
    handlers: {
      onSession: (session: Session) => void;
      onOpen?: () => void;
      onError?: (error: ApiError) => void;
    },
  ): () => void {
    return follow(`/v1/projects/${project}/events`, {
      onOpen: handlers.onOpen,
      onEvent: (event) => {
        if (event.type === "session") {
          handlers.onSession(JSON.parse(event.data) as Session);
        }
      },
      onEnd: () => "now",
      onError: handlers.onError,
    });
  },

  // events follows a turn's events: GET /v1/turns/{id}/events. It calls
  // onEvent with each event, from the turn's first to the one that ends it.
  // A stream that breaks or ends early reopens after the last event
  // received. After turn.rewound, the turn's events start again from the
  // first. It gives up with onError if the API rejects it. events returns a
  // function that stops following.
  events(
    turn: string,
    handlers: {
      onEvent: (event: TurnEvent) => void;
      onError?: (error: ApiError) => void;
    },
  ): () => void {
    let last = "";
    let over = false;
    return follow(`/v1/turns/${turn}/events`, {
      after: () => last,
      onEvent: (event) => {
        if (event.id) last = event.id;
        over = isLast(event.type);
        handlers.onEvent({ type: event.type, data: JSON.parse(event.data) });
      },
      onEnd: () => (over ? "never" : "later"),
      onError: handlers.onError,
    });
  },
};

// A turn's event, with its data.
export interface TurnEvent {
  type: string;
  data: Record<string, unknown>;
}

// isLast reports whether an event of the type ends its turn.
export function isLast(type: string): boolean {
  return [
    "turn.completed",
    "turn.failed",
    "turn.cancelled",
    "turn.expired",
  ].includes(type);
}

// follow keeps an API stream open until it is stopped. A stream that breaks,
// or that fails with a status of 500 or more, reopens after a delay that
// grows each time. When the API ends the stream, onEnd says when to reopen
// it: now, later as after a break, or never. If the API rejects the stream,
// follow gives up with onError, except that a stream rejected for its token
// reopens once if the token can be renewed.
function follow(
  path: string,
  handlers: {
    // The ID of the event to resume after, for a stream that can resume.
    after?: () => string;
    onOpen?: () => void;
    onEvent: (event: ServerEvent) => void;
    onEnd: () => "now" | "later" | "never";
    onError?: (error: ApiError) => void;
  },
): () => void {
  let stopped = false;
  let close = () => {};
  let waiting: ReturnType<typeof setTimeout> | undefined;
  let broken = 0;
  // Whether the token was renewed for the stream since it last opened.
  let retried = false;
  const again = () => {
    const ms = RETRY[Math.min(broken++, RETRY.length - 1)];
    waiting = setTimeout(() => void open(), ms);
  };
  const open = async () => {
    const carrier = await transport();
    if (stopped) return;
    const sent = token;
    close = carrier.stream(
      path,
      { token: sent, after: handlers.after?.() },
      {
        onOpen: () => {
          broken = 0;
          retried = false;
          handlers.onOpen?.();
        },
        onEvent: handlers.onEvent,
        onEnd: () => {
          const next = handlers.onEnd();
          if (next === "now") void open();
          if (next === "later") again();
        },
        onError: (error) => {
          // A proxy in front of the API may answer for it while it
          // restarts.
          if (error instanceof Error || error.status >= 500) return again();
          if (error.status !== 401 || retried) {
            return handlers.onError?.(refusal(error));
          }
          retried = true;
          void renewed(sent).then((newer) => {
            if (stopped) return;
            if (newer) void open();
            else handlers.onError?.(refusal(error));
          });
        },
      },
    );
  };
  void open();
  return () => {
    stopped = true;
    clearTimeout(waiting);
    close();
  };
}

// refusal returns the ApiError of a reply, and notifies the
// onUnauthenticated listeners if the reply rejects the token.
function refusal(reply: Reply): ApiError {
  if (reply.status === 401) for (const listener of [...refused]) listener();
  return new ApiError(reply.status, reply.body, reply.headers);
}
