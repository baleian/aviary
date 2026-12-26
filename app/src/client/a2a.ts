import {
  Role,
  type Part as SentPart,
  A2A_PROTOCOL_VERSION,
  A2A_VERSION_HEADER,
  SendMessageRequest,
  StreamResponse,
  type Task,
} from "@a2a-js/sdk";
import {
  Client,
  DefaultAgentCardResolver,
  RestTransportFactory,
  ServiceParameters,
  withA2AExtensions,
} from "@a2a-js/sdk/client";
import { SHOWN } from "../a2ui/shown.ts";
import type { Fetch } from "../platform/platform.ts";
import type { Message, Part, SurfaceRequest, Turn, Uploaded } from "./api.ts";
import { events, turnPath } from "./api.ts";
import { cutsInput, fieldOf, addressed } from "./bodies.ts";
import { ended, type TurnEvent } from "./turn.ts";

// Talks to the server's agents over the A2A protocol, with the protocol's
// own client. A session is a context of the protocol, and a turn a task.

// The extension with which an agent tells a turn as the server records it:
// what it thinks and does, beside what it says.
const ACTIVITY =
  "https://github.com/baleian/aviary/blob/main/docs/src/content/docs/reference/extensions/activity/v1.md";

// The extension with which a client answers what an agent asks a person:
// here, which of a request's options the person chose.
const STRUCTURED_INPUT =
  "https://github.com/a2aproject/experimental-ext-structured-input/tree/main/v1";

// The media type of a part that carries A2UI messages.
const A2UI = "application/a2ui+json";

// What a person sends an agent: a text, files that were uploaded for the
// agent or that a message of the session named, or both. act is a button
// that they pressed on a surface of an earlier turn.
export interface Sent {
  text: string;
  files?: Pick<Uploaded, "url" | "name" | "media_type">[];
  act?: Acted;
}

// A person's action on a surface: the button's action as A2UI gives it, on
// the surface of the task, and the surface's data if they changed it.
export interface Acted {
  task: string;
  surface: string;
  action: { name: string; sourceComponentId?: string; context?: unknown };
  data?: Record<string, unknown>;
}

export interface SurfaceReply {
  surface: SurfaceRequest;
  text: string;
  action?: Acted["action"];
  data?: Record<string, unknown>;
}

// The message, as a turn has the one that began it. Every message says that
// the app shows the surfaces that agents draw.
export function messageOf({
  text,
  files = [],
  act,
}: Sent): Omit<Message, "messageId"> {
  return {
    role: "ROLE_USER",
    parts: [
      ...(text ? [{ text }] : []),
      ...files.map((file) => ({
        url: file.url,
        filename: file.name,
        ...(file.media_type && { mediaType: file.media_type }),
      })),
      ...(act ? [{ data: [actionOf(act)], mediaType: A2UI }] : []),
    ],
    metadata: metadataOf(act),
    ...(act && { referenceTaskIds: [act.task] }),
  };
}

// The A2UI message that tells an agent of the action.
function actionOf({ surface, action }: Pick<Acted, "surface" | "action">) {
  return {
    version: "1.0",
    action: {
      name: action.name,
      surfaceId: surface,
      sourceComponentId: action.sourceComponentId ?? "",
      timestamp: new Date().toISOString(),
      context: action.context ?? {},
    },
  };
}

// What a message says in its metadata: that the app shows the surfaces that
// agents draw, and the data of a surface as the person left it.
function metadataOf(
  act?: Pick<Acted, "surface" | "data">,
): Record<string, unknown> {
  return {
    ...SHOWN,
    ...(act?.data && {
      a2uiRendererDataModel: {
        version: "1.0",
        surfaces: { [act.surface]: act.data },
      },
    }),
  };
}

// A part of a message of the protocol, as the app sends it.
function sentPart(part: Part): SentPart {
  const content =
    part.text !== undefined
      ? { $case: "text" as const, value: part.text }
      : part.url !== undefined
        ? { $case: "url" as const, value: part.url }
        : { $case: "data" as const, value: part.data };
  return {
    content,
    filename: part.filename ?? "",
    mediaType: part.mediaType ?? "",
    // A part of A2UI says so as the extension of A2UI has it, too.
    metadata: part.mediaType === A2UI ? { mimeType: A2UI } : undefined,
  };
}

// What a stream tells: first the turn as it is, with its session, and then
// its events, each with when it came, if the stream told.
export type Told =
  { turn: Turn; session: string } | { event: TurnEvent; at?: string };

class SendError extends Error {
  readonly taskId?: string;
  readonly refused: boolean;
  constructor(
    body: {
      message?: string;
      code?: number;
      details?: {
        "@type": string;
        domain: string;
        reason: string;
        metadata?: Record<string, string>;
      }[];
    },
    status: number,
  ) {
    super(body.message ?? `HTTP ${status}`);
    const info = body.details?.find(
      (d) =>
        d["@type"] === "type.googleapis.com/google.rpc.ErrorInfo" &&
        d.domain === "a2a-protocol.org",
    );
    const code = info?.metadata?.code;
    if (info?.reason === "SERVER_ERROR" && code === "task_response_busy")
      this.taskId = info.metadata?.taskId;
    const http = typeof body.code === "number" ? body.code : status;
    this.refused =
      code !== "task_response_busy" && (!!code || (http >= 400 && http < 500));
  }
}

// A missing response leaves acceptance unknown. Only a rejection is final.
export function sendFailure(error: unknown): string {
  if (error instanceof SendError && error.refused)
    return `Not sent: ${error.message}`;
  return error instanceof Error ? error.message : String(error);
}

export class A2A {
  readonly #server: string;
  readonly #fetch: Fetch;
  readonly #clients = new Map<string, Promise<Client>>();

  // The server is at the address, and fetch is how requests reach it.
  constructor(server: string, fetch: Fetch) {
    this.#server = server;
    this.#fetch = fetch;
  }

  // Sends the message to the agent: to the session, or else as the first
  // message of a new one. The message is a text, files that were uploaded
  // for the agent, or both, and may report a button that a person pressed
  // on a surface of an earlier turn. Tells the turn that it begins, until
  // the turn has ended or waits for a person.
  async *send(
    agent: string,
    { session, ...sent }: Sent & { session?: string },
    signal?: AbortSignal,
  ): AsyncGenerator<Told> {
    const messageId = crypto.randomUUID();
    const message = messageOf(sent);
    const stream = this.#post(
      agent,
      {
        tenant: "",
        message: {
          messageId,
          contextId: session ?? "",
          taskId: "",
          role: Role.ROLE_USER,
          // A file is named by where its upload said that it is.
          parts: message.parts.map(sentPart),
          metadata: message.metadata,
          extensions: [],
          referenceTaskIds: message.referenceTaskIds ?? [],
        },
        configuration: undefined,
        metadata: undefined,
      },
      signal,
    );
    const sentMessage = { messageId, ...message };
    let received = false;
    try {
      for await (const item of told(stream, sentMessage)) {
        if (!received && !("turn" in item)) break;
        received = true;
        yield item;
      }
      if (!received) throw new Error("Missing initial task.");
    } catch (error) {
      if (
        received ||
        signal?.aborted ||
        (error instanceof SendError && error.refused)
      )
        throw error;
      const id = error instanceof SendError && error.taskId;
      if (!id)
        throw new Error(
          `The message may have been accepted. Check ${session ? "this session" : "your sessions"} before sending again.`,
          { cause: error },
        );
      const result = await this.#get(agent, id, signal, sentMessage).catch(
        () => undefined,
      );
      if (!result || (session && result.session !== session))
        throw new Error(`Check task ${id} before sending again.`, {
          cause: error,
        });
      yield result;
      if (!ended(result.turn) && !result.turn.waiting)
        yield* this.follow(agent, id, signal);
    }
  }

  // Answers on the surface on which the agent of a turn waits: with what
  // the person wrote, or with the button that they pressed, and the
  // surface's data if they changed it. Tells the turn as send does, from
  // where it is.
  async *reply(
    agent: string,
    {
      session,
      turn,
      surface,
      text,
      action,
      data,
    }: SurfaceReply & { session: string; turn: string },
    signal?: AbortSignal,
  ): AsyncGenerator<Told> {
    const parts: Part[] = [
      ...(text ? [{ text }] : []),
      { data: { surface } },
      ...(action
        ? [
            {
              data: [actionOf({ surface: surface.id, action })],
              mediaType: A2UI,
            },
          ]
        : []),
    ];
    yield* told(
      this.#post(
        agent,
        {
          tenant: "",
          message: {
            messageId: crypto.randomUUID(),
            contextId: session,
            taskId: turn,
            role: Role.ROLE_USER,
            parts: parts.map(sentPart),
            metadata: metadataOf({ surface: surface.id, data }),
            extensions: [],
            referenceTaskIds: [],
          },
          configuration: undefined,
          metadata: undefined,
        },
        signal,
      ),
    );
  }

  // Answers the request of a turn that waits for a person with one of the
  // request's options, and tells the turn as send does, from where it is.
  async *answer(
    agent: string,
    {
      session,
      turn,
      request,
      option,
    }: { session: string; turn: string; request: string; option: string },
    signal?: AbortSignal,
  ): AsyncGenerator<Told> {
    yield* told(
      this.#post(
        agent,
        {
          tenant: "",
          message: {
            messageId: crypto.randomUUID(),
            contextId: session,
            taskId: turn,
            role: Role.ROLE_USER,
            parts: [
              {
                content: { $case: "data", value: { option } },
                // The answer to the request with the ID, as the extension
                // has it.
                metadata: {
                  [STRUCTURED_INPUT]: { type: "structured_input", id: request },
                },
                filename: "",
                mediaType: "",
              },
            ],
            metadata: undefined,
            extensions: [STRUCTURED_INPUT],
            referenceTaskIds: [],
          },
          configuration: undefined,
          metadata: undefined,
        },
        signal,
      ),
    );
  }

  // The SDK drops SERVER_ERROR metadata and treats a data-only SSE
  // error as an empty update. Inspect the envelope before decoding it.
  async *#post(
    agent: string,
    request: SendMessageRequest,
    signal?: AbortSignal,
  ) {
    const response = await this.#fetch(
      `${this.#server}/a2a/agents/${encodeURIComponent(agent)}/message:stream`,
      {
        method: "POST",
        signal,
        headers: {
          ...asked(),
          [A2A_VERSION_HEADER]: A2A_PROTOCOL_VERSION,
          "Content-Type": "application/json",
          Accept: "text/event-stream",
        },
        body: JSON.stringify(SendMessageRequest.toJSON(request)),
      },
    );
    if (!response.ok) {
      const body = await response.json().catch(() => ({}));
      throw new SendError(body.error ?? body, response.status);
    }
    if (
      !response.headers.get("Content-Type")?.startsWith("text/event-stream")
    ) {
      throw new Error("Expected an A2A event stream.");
    }
    for await (const { data } of events(response)) {
      const value = JSON.parse(data);
      if (value.error) throw new SendError(value.error, response.status);
      yield StreamResponse.fromJSON(value);
    }
  }

  // Tells a turn that goes on, which another stream began: as it is, and
  // then as send does. The server refuses a turn that has ended.
  async *follow(
    agent: string,
    turn: string,
    signal?: AbortSignal,
  ): AsyncGenerator<Told> {
    const client = await this.#client(agent);
    yield* told(
      client.resubscribeTask(
        { tenant: "", id: turn },
        { signal, serviceParameters: asked() },
      ),
    );
  }

  // The turn as it is now.
  async turn(
    agent: string,
    id: string,
    signal?: AbortSignal,
  ): Promise<Turn | undefined> {
    return (await this.#get(agent, id, signal))?.turn;
  }

  async #get(agent: string, id: string, signal?: AbortSignal, sent?: Message) {
    const client = await this.#client(agent);
    const task = await client.getTask(
      { tenant: "", id },
      { signal, serviceParameters: asked() },
    );
    const result = turnOf(task, sent);
    return task.id === id && result?.turn.id === id ? result : undefined;
  }

  // Cancels the turn. It resolves once the turn has ended.
  async cancel(agent: string, turn: string): Promise<void> {
    const client = await this.#client(agent);
    await client.cancelTask(
      { tenant: "", id: turn, metadata: undefined },
      { serviceParameters: asked() },
    );
  }

  // The protocol's client of an agent. It talks to the agent at the
  // server's address, whichever address the agent's card names.
  #client(agent: string): Promise<Client> {
    let client = this.#clients.get(agent);
    if (!client) {
      const address = `${this.#server}/a2a/agents/${encodeURIComponent(agent)}`;
      client = (async () => {
        const fetchImpl = this.#fetch;
        const card = await new DefaultAgentCardResolver({ fetchImpl }).resolve(
          `${address}/`,
        );
        const transport = await new RestTransportFactory({ fetchImpl }).create(
          address,
          card,
        );
        return new Client(transport, card);
      })();
      // A failure is tried again with the next message.
      client.catch(() => this.#clients.delete(agent));
      this.#clients.set(agent, client);
    }
    return client;
  }
}

// What a stream of the protocol tells, as the app has it. sent is the
// message that began the turn, if this window sent it.
async function* told(
  stream: AsyncGenerator<StreamResponse>,
  sent?: Message,
): AsyncGenerator<Told> {
  for await (const { payload } of stream) {
    if (payload?.$case === "task") {
      const turn = turnOf(payload.value, sent);
      if (turn) yield turn;
    } else if (
      payload?.$case === "statusUpdate" ||
      payload?.$case === "artifactUpdate"
    ) {
      const event: unknown = payload.value.metadata?.[ACTIVITY];
      if (typeof event === "object" && event !== null && "type" in event) {
        const at =
          payload.$case === "statusUpdate"
            ? payload.value.status?.timestamp
            : undefined;
        yield { event: event as TurnEvent, at };
      }
    }
  }
}

// The turn of a task, which the task has in its metadata, with its
// session. The record has no message: it is the one that was sent, or else
// the initial message if it is still in the task's history.
function turnOf(
  task: Task,
  sent?: Message,
): { turn: Turn; session: string } | undefined {
  const record: unknown = task.metadata?.[ACTIVITY];
  if (typeof record !== "object" || record === null) return undefined;
  const { approvals, initial_message_id, ...told } = record as Omit<
    Turn,
    "message"
  > & {
    approvals?: unknown[];
    initial_message_id?: string;
  };
  const turn = addressed(told, turnPath(task.contextId, told.id));
  const began = task.history.find(
    ({ role, messageId }) =>
      role === Role.ROLE_USER && messageId === initial_message_id,
  );
  const preview = cutsInput(turn);
  return {
    turn: {
      ...turn,
      ...(sent &&
        preview && {
          excerpts: turn.excerpts?.filter(
            (ref) => ref.item !== 0 || fieldOf(ref) !== "message",
          ),
        }),
      // The record lists the requests that wait for a person.
      ...(!turn.execution &&
        (approvals?.length || turn.surface_requests?.length) && {
          waiting: true,
        }),
      message: sent ?? {
        messageId: began?.messageId ?? "",
        role: "ROLE_USER",
        // A linked original is not a user attachment.
        parts:
          (preview ? began?.parts.slice(0, 1) : began?.parts)?.map(partOf) ??
          [],
        ...(began?.metadata && { metadata: began.metadata }),
        ...(began?.referenceTaskIds.length && {
          referenceTaskIds: began.referenceTaskIds,
        }),
      },
    },
    session: task.contextId,
  };
}

// A part of a message of the protocol, without the bytes of a file.
function partOf({ content, filename, mediaType }: SentPart): Part {
  return {
    ...(content?.$case === "text" && { text: content.value }),
    ...(content?.$case === "url" && { url: content.value }),
    ...(content?.$case === "data" && { data: content.value as unknown }),
    ...(filename && { filename }),
    ...(mediaType && { mediaType }),
  };
}

// What every request asks for: the activity extension.
function asked() {
  return ServiceParameters.create(withA2AExtensions(ACTIVITY));
}
