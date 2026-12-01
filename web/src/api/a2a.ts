import {
  CancelTaskRequest,
  GetTaskRequest,
  ListTasksRequest,
  SendMessageRequest,
  SubscribeToTaskRequest,
  type Task,
} from "@a2a-js/sdk";
import {
  type Client,
  ClientFactory,
  ClientFactoryOptions,
  RestTransportFactory,
  ServiceParameters,
  withA2AExtensions,
} from "@a2a-js/sdk/client";
import { carried, type TurnEvent } from "./client.ts";
import { origin } from "./http.ts";
import type { Acted, Answer, Turn } from "./types.ts";

// The extension with which an agent tells a turn as Aviary records it: a
// task has its turn in its metadata, and the events of a task's stream have
// the turn's events.
export const ACTIVITY =
  "https://github.com/baleian/aviary/blob/main/docs/src/content/docs/reference/extensions/activity/v1.md";

// The extensions with which an agent draws surfaces, and asks for approvals.
const A2UI = "https://a2ui.org/a2a-extension/a2ui/v1.0";
const STRUCTURED_INPUT =
  "https://github.com/a2aproject/experimental-ext-structured-input/tree/main/v1";

// The media type of a part that carries an A2UI message.
const A2UI_TYPE = "application/a2ui+json";

// The catalog with which the web UI shows the surfaces that agents draw.
export const SHOWN = "urn:aviary:a2ui:v1";

// addressOf returns the address at which the agent is an agent of the A2A
// protocol, as the browser reaches the API.
export function addressOf(agent: string): string {
  return `${origin()}/a2a/agents/${agent}`;
}

const clients = new Map<string, Promise<Client>>();

// sent sends a request of the SDK's client. A request for a stream says
// that it takes JSON too: the agent then refuses a stream as it refuses any
// other request, rather than within the stream, where the client passes the
// refusal over.
function sent(input: RequestInfo | URL, init: RequestInit = {}) {
  const headers = new Headers(init.headers);
  if (headers.get("Accept") === "text/event-stream") {
    headers.set("Accept", "text/event-stream, application/json");
  }
  return carried(input, { ...init, headers });
}

// reach returns the client of an agent, which is an agent of the A2A
// protocol at the API, over HTTP+JSON.
function reach(agent: string): Promise<Client> {
  let client = clients.get(agent);
  if (!client) {
    const factory = new ClientFactory(
      ClientFactoryOptions.createFrom(ClientFactoryOptions.default, {
        transports: [new RestTransportFactory({ fetchImpl: sent })],
      }),
    );
    // The card is not read from the API: behind a proxy, the address that
    // the API knows as its own may not be the one at which the browser
    // reaches it.
    client = factory.createFromAgentCard({
      name: agent,
      description: "",
      version: "",
      supportedInterfaces: [
        {
          url: addressOf(agent),
          protocolBinding: "HTTP+JSON",
          protocolVersion: "1.0",
          tenant: "",
        },
      ],
      provider: undefined,
      documentationUrl: undefined,
      capabilities: {
        streaming: true,
        pushNotifications: false,
        extensions: [],
        extendedAgentCard: false,
      },
      securitySchemes: {},
      securityRequirements: [],
      defaultInputModes: [],
      defaultOutputModes: [],
      skills: [],
      signatures: [],
      iconUrl: undefined,
    });
    clients.set(agent, client);
  }
  return client;
}

// asking returns the options of a request: it asks for the extensions that
// the web UI uses, and is given up if signal says so.
function asking(signal?: AbortSignal) {
  const extensions = withA2AExtensions(ACTIVITY, A2UI, STRUCTURED_INPUT);
  return { signal, serviceParameters: ServiceParameters.create(extensions) };
}

// turnOf returns the turn of a task.
function turnOf(task: Task): Turn {
  const turn = task.metadata?.[ACTIVITY] as Turn | undefined;
  if (!turn) throw new Error("the agent's task does not tell its turn");
  return turn;
}

// messageID returns the ID of a new message.
function messageID(): string {
  const bytes = crypto.getRandomValues(new Uint8Array(16));
  return [...bytes].map((byte) => byte.toString(16).padStart(2, "0")).join("");
}

// pressed returns the part of a message that reports the action of a button
// on a surface, as an A2UI message.
function pressed(
  surface: string,
  name: string,
  context: Record<string, unknown> = {},
) {
  return {
    data: { version: "1.0", action: { name, surfaceId: surface, context } },
    mediaType: A2UI_TYPE,
    metadata: { mimeType: A2UI_TYPE },
  };
}

// left returns the metadata of a message that gives the data of a surface as
// a person left it.
function left(surface: string, data?: Record<string, unknown>) {
  if (!data) return {};
  return {
    a2uiRendererDataModel: { version: "1.0", surfaces: { [surface]: data } },
  };
}

// tell sends an agent a message, and returns the turn of the task that
// answers it, as it is when the message is accepted.
async function tell(agent: string, message: object): Promise<Turn> {
  const client = await reach(agent);
  const request = SendMessageRequest.fromJSON({
    message: { messageId: messageID(), role: "ROLE_USER", ...message },
    configuration: { returnImmediately: true },
  });
  const answered = await client.sendMessage(request, asking());
  return turnOf(answered as Task);
}

// a2a reaches the agents as agents of the A2A protocol, for what a
// conversation needs: its turns are the tasks of the session's context.
export const a2a = {
  // turns lists a session's turns, newest first: the first size of them, or
  // those before the turn with the sequence number.
  async turns(
    agent: string,
    session: string,
    size: number,
    before?: number,
  ): Promise<Turn[]> {
    const client = await reach(agent);
    const request = ListTasksRequest.fromJSON({
      contextId: session,
      pageSize: size,
      pageToken: before ? String(before) : "",
      includeArtifacts: true,
    });
    const listed = await client.listTasks(request, asking());
    return listed.tasks.map(turnOf);
  },

  async turn(agent: string, id: string): Promise<Turn> {
    const client = await reach(agent);
    return turnOf(
      await client.getTask(GetTaskRequest.fromJSON({ id }), asking()),
    );
  },

  // send sends a message to a session, with the attachments of the session
  // that it carries, in order, and the action of a button on a surface of
  // an earlier turn if it reports one. It returns the message's turn.
  send(
    agent: string,
    session: string,
    text: string,
    attachments: string[] = [],
    action?: Acted,
  ): Promise<Turn> {
    return tell(agent, {
      contextId: session,
      parts: [
        ...(text ? [{ text }] : []),
        ...attachments.map((id) => ({ url: "/v1/attachments/" + id })),
        ...(action
          ? [pressed(action.surface, action.name, action.context)]
          : []),
      ],
      // The web UI shows the surfaces that the agent draws in the turn.
      metadata: {
        a2uiRendererCapabilities: { "1.0": { supportedCatalogIds: [SHOWN] } },
        ...(action && left(action.surface, action.data)),
      },
      ...(action && { referenceTaskIds: [action.turn] }),
    });
  },

  // cancel asks the agent to stop a turn, or takes the turn out of the
  // queue, and returns the turn once it has ended.
  async cancel(agent: string, id: string): Promise<Turn> {
    const client = await reach(agent);
    const request = CancelTaskRequest.fromJSON({ id });
    return turnOf(await client.cancelTask(request, asking()));
  },

  // approve answers a turn's approval request with one of its options, and
  // returns the turn.
  approve(
    agent: string,
    turn: string,
    request: string,
    option: string,
  ): Promise<Turn> {
    const input = { type: "structured_input", id: request };
    return tell(agent, {
      taskId: turn,
      parts: [{ data: { option }, metadata: { [STRUCTURED_INPUT]: input } }],
    });
  },

  // answer answers on a surface that the turn's agent waits on, and returns
  // the turn.
  answer(
    agent: string,
    turn: string,
    surface: string,
    answer: Answer,
  ): Promise<Turn> {
    const { text, action, data } = answer;
    return tell(agent, {
      taskId: turn,
      parts: [
        ...(text ? [{ text }] : []),
        ...(action ? [pressed(surface, action.name, action.context)] : []),
      ],
      metadata: left(surface, data),
    });
  },

  // follow follows a turn. It calls onTurn with the turn as it is, with
  // what the agent has said and done so far, and then onEvent with each of
  // the turn's events from then on. It calls onEnd when the agent ends the
  // stream: the turn has ended, or waits for a person. follow returns a
  // function that stops following.
  follow(
    agent: string,
    turn: string,
    handlers: {
      onTurn: (turn: Turn) => void;
      onEvent: (event: TurnEvent) => void;
      onEnd: () => void;
      onError: (error: unknown) => void;
    },
  ): () => void {
    const closing = new AbortController();
    const read = async () => {
      const client = await reach(agent);
      const request = SubscribeToTaskRequest.fromJSON({ id: turn });
      const stream = client.resubscribeTask(request, asking(closing.signal));
      for await (const { payload } of stream) {
        if (closing.signal.aborted) return;
        if (payload?.$case === "task") {
          handlers.onTurn(turnOf(payload.value));
        } else if (
          payload?.$case === "statusUpdate" ||
          payload?.$case === "artifactUpdate"
        ) {
          const told = payload.value.metadata?.[ACTIVITY] as
            TurnEvent | undefined;
          if (told)
            handlers.onEvent({ type: told.type, data: told.data ?? {} });
        }
      }
      if (!closing.signal.aborted) handlers.onEnd();
    };
    read().catch((error) => {
      if (!closing.signal.aborted) handlers.onError(error);
    });
    return () => closing.abort();
  },
};
