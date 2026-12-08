import { Role } from "@a2a-js/sdk";
import {
  Client,
  DefaultAgentCardResolver,
  RestTransportFactory,
  ServiceParameters,
  withA2AExtensions,
} from "@a2a-js/sdk/client";
import type { Turn } from "./api.ts";
import type { TurnEvent } from "./turn.ts";

// Talks to the server's agents over the A2A protocol, with the protocol's
// own client. A session is a context of the protocol, and a turn a task.

// The extension with which an agent tells a turn as the server records it:
// what it thinks and does, beside what it says.
const ACTIVITY =
  "https://github.com/baleian/aviary/blob/main/docs/src/content/docs/reference/extensions/activity/v1.md";

// What a stream tells: first the turn as it is, with its session, and then
// its events, each with when it came, if the stream told.
export type Told =
  { turn: Turn; session: string } | { event: TurnEvent; at?: string };

export class A2A {
  readonly #server: string;
  readonly #fetch: typeof fetch;
  readonly #clients = new Map<string, Promise<Client>>();

  // The server is at the address, and fetch is how requests reach it.
  constructor(server: string, fetch: typeof globalThis.fetch) {
    this.#server = server;
    this.#fetch = fetch;
  }

  // Sends the text to the agent: to the session, or else as the first
  // message of a new one. Tells the turn that it begins, until the turn
  // has ended or waits for a person.
  async *send(
    agent: string,
    { text, session }: { text: string; session?: string },
    signal?: AbortSignal,
  ): AsyncGenerator<Told> {
    const client = await this.#client(agent);
    const messageId = crypto.randomUUID();
    const stream = client.sendMessageStream(
      {
        tenant: "",
        message: {
          messageId,
          contextId: session ?? "",
          taskId: "",
          role: Role.ROLE_USER,
          parts: [
            {
              content: { $case: "text", value: text },
              metadata: undefined,
              filename: "",
              mediaType: "",
            },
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
    for await (const { payload } of stream) {
      if (payload?.$case === "task") {
        // The turn's record has no message: it is the one that was sent.
        const record: unknown = payload.value.metadata?.[ACTIVITY];
        if (typeof record === "object" && record !== null) {
          yield {
            turn: {
              ...(record as Omit<Turn, "message">),
              message: { messageId, role: "ROLE_USER", parts: [{ text }] },
            },
            session: payload.value.contextId,
          };
        }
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

// What every request asks for: the activity extension.
function asked() {
  return ServiceParameters.create(withA2AExtensions(ACTIVITY));
}
