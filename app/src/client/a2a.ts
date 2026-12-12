import {
  Role,
  type Part as SentPart,
  type StreamResponse,
  type Task,
} from "@a2a-js/sdk";
import {
  Client,
  DefaultAgentCardResolver,
  RestTransportFactory,
  ServiceParameters,
  withA2AExtensions,
} from "@a2a-js/sdk/client";
import type { Fetch } from "../platform/platform.ts";
import type { Message, Part, Turn, Uploaded } from "./api.ts";
import type { TurnEvent } from "./turn.ts";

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

// What a person sends an agent: a text, files that were uploaded for the
// agent or that a message of the session named, or both.
export interface Sent {
  text: string;
  files?: Pick<Uploaded, "url" | "name" | "media_type">[];
}

// The message, as a turn has the one that began it.
export function messageOf({
  text,
  files = [],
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
    ],
  };
}

// What a stream tells: first the turn as it is, with its session, and then
// its events, each with when it came, if the stream told.
export type Told =
  { turn: Turn; session: string } | { event: TurnEvent; at?: string };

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
  // for the agent, or both. Tells the turn that it begins, until the turn
  // has ended or waits for a person.
  async *send(
    agent: string,
    { text, files = [], session }: Sent & { session?: string },
    signal?: AbortSignal,
  ): AsyncGenerator<Told> {
    const client = await this.#client(agent);
    const messageId = crypto.randomUUID();
    const part = { metadata: undefined, filename: "", mediaType: "" };
    const stream = client.sendMessageStream(
      {
        tenant: "",
        message: {
          messageId,
          contextId: session ?? "",
          taskId: "",
          role: Role.ROLE_USER,
          parts: [
            ...(text
              ? [{ ...part, content: { $case: "text" as const, value: text } }]
              : []),
            // A file is named by where its upload said that it is.
            ...files.map((file) => ({
              ...part,
              content: { $case: "url" as const, value: file.url },
              filename: file.name,
              mediaType: file.media_type ?? "",
            })),
          ],
          metadata: undefined,
          extensions: [],
          referenceTaskIds: [],
        },
        configuration: undefined,
        metadata: undefined,
      },
      { signal, serviceParameters: asked() },
    );
    // The turn's message is the one that was sent.
    yield* told(stream, { messageId, ...messageOf({ text, files }) });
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
    const client = await this.#client(agent);
    yield* told(
      client.sendMessageStream(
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
        { signal, serviceParameters: asked() },
      ),
    );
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
  async turn(agent: string, id: string): Promise<Turn | undefined> {
    const client = await this.#client(agent);
    const task = await client.getTask(
      { tenant: "", id },
      { serviceParameters: asked() },
    );
    return turnOf(task)?.turn;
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
// the first of the task's history.
function turnOf(
  task: Task,
  sent?: Message,
): { turn: Turn; session: string } | undefined {
  const record: unknown = task.metadata?.[ACTIVITY];
  if (typeof record !== "object" || record === null) return undefined;
  const { approvals, ...turn } = record as Omit<Turn, "message"> & {
    approvals?: unknown[];
  };
  const began = task.history.find(({ role }) => role === Role.ROLE_USER);
  return {
    turn: {
      ...turn,
      // The record lists the requests that wait for a person.
      ...(approvals?.length && { waiting: true }),
      message: sent ?? {
        messageId: began?.messageId ?? "",
        role: "ROLE_USER",
        parts: (began?.parts ?? []).map(partOf),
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
