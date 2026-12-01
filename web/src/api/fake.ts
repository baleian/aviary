import { prefs } from "../lib/prefs.ts";
import type { Reply, ServerEvent, Transport } from "./transport.ts";

// An account of the mock's identity provider. Its token is its name.
export interface Account {
  token: string;
  username: string;
  display_name: string;
  // What the account is an example of, such as "Administrator".
  note: string;
}

// The parts of mock/backend.js that the web UI uses.
interface Backend {
  // The mock's settings. speed scales its delays: 1 is the usual pace, and
  // 0 answers at once. scenario is what the next turn plays, such as
  // "queue" for a turn that waits in the queue first. room is whether a
  // worker has room for a sandbox that is woken for its files.
  mock: { speed: number; scenario: string; room: boolean };
  request(
    method: string,
    path: string,
    options: { token: string; body: unknown },
  ): Reply;
  // open serves GET /v1/turns/{id}/events, and watch serves
  // GET /v1/projects/{id}/events. Each returns the response, and close if
  // the stream was accepted.
  open(
    turn: string,
    options: { token: string; after: string },
    onEvent: (event: ServerEvent) => void,
    onEnd: () => void,
  ): { response: Reply; close?: () => void };
  watch(
    project: string,
    options: { token: string },
    onEvent: (event: ServerEvent) => void,
    onEnd: () => void,
  ): { response: Reply; close?: () => void };
  // subscribe serves GET /a2a/agents/{id}/tasks/{task}:subscribe: the
  // response, and close if the stream was accepted. Each event's data is an
  // event of the task's stream, as JSON.
  subscribe(
    agent: string,
    task: string,
    options: { token: string },
    onEvent: (event: { data: string }) => void,
    onEnd: () => void,
  ): { response: Reply; close?: () => void };
  // stop serves POST /a2a/agents/{id}/tasks/{task}:cancel, which answers
  // once the task's turn has ended.
  stop(agent: string, task: string, options: { token: string }): Promise<Reply>;
  // download serves the GETs of attachments and workspace files, with the
  // file if the request succeeds.
  download(
    path: string,
    options: { token: string },
  ): Promise<{ response: Reply; file?: Blob }>;
  accounts(): Account[];
  setIdentityProvider(on: boolean): void;
  // setLimits sets the largest attachment in bytes and the most attachments
  // per message, and, if fileBytes is given, the largest file that can be
  // uploaded to a workspace.
  setLimits(bytes: number, files: number, fileBytes?: number): void;
  // reset restores the initial example data.
  reset(): void;
}

// The range of response delays at the usual pace, in ms.
const DELAY = [60, 170];

let loaded: Promise<Backend> | undefined;

// backend returns the mock backend, which answers API requests in the
// browser from example data. Two browser settings change it:
// "aviary.mock.speed" sets its pace, and "aviary.mock.idp" set to "0" leaves
// the installation without an identity provider.
export function backend(): Promise<Backend> {
  loaded ??= load();
  return loaded;
}

async function load(): Promise<Backend> {
  // @ts-expect-error The mock is JavaScript, and has no types.
  const backend: Backend = await import("./mock/backend.js");
  backend.mock.speed = Number(prefs.get("mock.speed") ?? 1);
  if (prefs.get("mock.idp") === "0") backend.setIdentityProvider(false);
  // For scripts that drive the web UI in a browser: the backend itself, to
  // call the API as another caller would.
  if (typeof window !== "undefined")
    Object.assign(window, { aviaryMock: backend });
  return backend;
}

// The API's event streams.
const STREAMS = /^\/v1\/(projects|turns)\/([^/]+)\/events$/;

// A task of an agent over A2A: its stream, and the request to cancel it.
const TASK = /^\/a2a\/agents\/([^/]+)\/tasks\/([^/]+):(subscribe|cancel)$/;

// fake returns a transport that hands requests to the mock backend.
export async function fake(): Promise<Transport> {
  const { mock, request, open, watch, download, subscribe, stop } =
    await backend();
  const answering = async () => {
    if (mock.speed <= 0) return;
    const [least, most] = DELAY;
    const ms = least + Math.random() * (most - least);
    await new Promise((resolve) => setTimeout(resolve, ms));
  };
  return {
    // The requests of A2A are JSON, and the stream of a task is of
    // server-sent events.
    async fetch(url, init) {
      const { pathname, search } = new URL(url);
      const token = (
        new Headers(init.headers).get("Authorization") ?? ""
      ).replace(/^Bearer /, "");
      const json = (reply: Reply) =>
        new Response(reply.body == null ? null : JSON.stringify(reply.body), {
          status: reply.status,
          headers: { ...reply.headers, "Content-Type": "application/json" },
        });
      const [, agent, task, does] = TASK.exec(pathname) ?? [];
      if (does === "cancel") {
        await answering();
        return json(await stop(agent, task, { token }));
      }
      if (!does) {
        await answering();
        const body =
          typeof init.body === "string" ? JSON.parse(init.body) : null;
        return json(
          request(init.method ?? "GET", pathname + search, { token, body }),
        );
      }
      const encoder = new TextEncoder();
      let close: (() => void) | undefined;
      let refused: Reply | undefined;
      const events = new ReadableStream<Uint8Array>({
        start(controller) {
          const stream = subscribe(
            agent,
            task,
            { token },
            (event) =>
              controller.enqueue(encoder.encode(`data: ${event.data}\n\n`)),
            () => controller.close(),
          );
          if (stream.response.status !== 200) refused = stream.response;
          close = stream.close;
          init.signal?.addEventListener("abort", () => {
            close?.();
            controller.error(
              new DOMException("the stream was closed", "AbortError"),
            );
          });
        },
        cancel: () => close?.(),
      });
      const streamed = { "Content-Type": "text/event-stream" };
      if (refused) {
        // The agent refuses a stream within the stream, unless the client
        // takes JSON. The API itself, as for an agent that the caller may
        // not see, refuses as it does any request.
        const accepts = new Headers(init.headers).get("Accept") ?? "";
        const within =
          !accepts.includes("application/json") &&
          !!(refused.body as { error?: unknown } | null)?.error;
        return within
          ? new Response(`data: ${JSON.stringify(refused.body)}\n\n`, {
              headers: streamed,
            })
          : json(refused);
      }
      return new Response(events, { status: 200, headers: streamed });
    },

    stream(path, { token, after = "" }, handlers) {
      let closed = false;
      // The backend may call back before it returns, which a real stream
      // never does.
      const later = (call: () => void) =>
        queueMicrotask(() => {
          if (!closed) call();
        });
      const [, kind, id] = STREAMS.exec(path) ?? [];
      const onEvent = (event: ServerEvent) =>
        later(() => handlers.onEvent({ ...event, id: event.id ?? "" }));
      const onEnd = () => later(handlers.onEnd);
      const stream =
        kind === "turns"
          ? open(id, { token, after }, onEvent, onEnd)
          : watch(id, { token }, onEvent, onEnd);
      if (stream.response.status !== 200) {
        const reply = lowercased(stream.response);
        later(() => handlers.onError(reply));
      } else {
        later(handlers.onOpen);
      }
      return () => {
        closed = true;
        stream.close?.();
      };
    },

    // The file is passed as the body, and the backend keeps it.
    async upload(path, { token, file, method = "POST", onProgress, signal }) {
      const given = () => {
        if (signal?.aborted)
          throw new DOMException("the upload was given up", "AbortError");
      };
      await answering();
      // Unless the mock answers at once, report progress in steps so that
      // it shows.
      if (mock.speed > 0) {
        for (const part of [0.3, 0.7]) {
          given();
          onProgress?.(Math.round(file.size * part));
          await new Promise((resolve) => setTimeout(resolve, 280 * mock.speed));
        }
      }
      given();
      const reply = lowercased(request(method, path, { token, body: file }));
      await woken(reply);
      if (reply.status < 300) onProgress?.(file.size);
      return reply;
    },

    async download(path, { token, first }) {
      await answering();
      const { response, file } = await download(path, { token });
      const reply = lowercased(response);
      await woken(reply);
      return { ...reply, file: file?.slice(0, first, file.type) };
    },

    async send(method, path, { token, body }) {
      await answering();
      // The body crosses as JSON, as it would over HTTP.
      const sent = body === undefined ? null : JSON.parse(JSON.stringify(body));
      const reply = lowercased(request(method, path, { token, body: sent }));
      await woken(reply);
      return reply;
    },
  };

  // A response that had to wake a sandbox arrives once the sandbox is awake.
  async function woken(reply: Reply) {
    const ms = Number(reply.headers["x-mock-wait"] ?? 0) * mock.speed;
    if (ms > 0) await new Promise((resolve) => setTimeout(resolve, ms));
  }
}

// lowercased returns a backend reply with lower-case header names, as a
// Transport returns them.
function lowercased(reply: Reply): Reply {
  const headers = Object.entries(reply.headers).map(([name, value]) => [
    name.toLowerCase(),
    value,
  ]);
  return { ...reply, headers: Object.fromEntries(headers) };
}
