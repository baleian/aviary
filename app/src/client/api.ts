// A client of an installation's API under /v1. The types are the API's
// responses, as its reference describes them.
import { EventSourceParserStream } from "eventsource-parser/stream";
import type { Fetch } from "../platform/platform.ts";

// How callers sign in to the API.
export interface Auth {
  // The identity providers whose tokens the API takes: none where callers
  // do not sign in.
  issuers: string[];
  // The client of one of them with which command-line tools sign people
  // in, if the installation names one.
  cli?: { issuer: string; client_id: string; scopes?: string[] };
}

// Who the API takes the caller for.
export interface Me {
  // "anyone" where callers do not sign in.
  kind: "person" | "anyone";
  issuer?: string;
  subject?: string;
  name?: string;
  // Whether the caller may do everything.
  admin: boolean;
  // The caller's roles, by the names of the spaces in which it has one.
  roles?: Record<string, Role>;
}

export type Role = "editor" | "member";

export interface Space {
  name: string;
  created_at: string;
  // The caller's role in the space. An administrator may have none.
  role?: Role;
  // The secret store that the space declares, if it declares one: where
  // the server is, the mount of its secrets engine, and the path of the
  // secret.
  secret_provider?: {
    vault?: { address: string; mount: string; path: string };
  };
}

// The value of a key or of a header: in plain text, a secret that is
// stored and not shown again, or the name of a key in the secret store of
// the space. A request gives a secret its value to store it.
export type Value =
  | { value: string }
  | { secret: { stored: true } | { value: string } | { key: string } };

// A header that every request to an endpoint carries.
export type Header = { name: string } & Value;

// A model provider that a space registered for its agents: an endpoint
// with its key, or with auth "user_token" one that takes the token of
// each turn's sender.
export interface Provider {
  id: string;
  space: string;
  name: string;
  url: string;
  headers?: Header[];
  api_key?: Value;
  auth?: string;
  created_at: string;
  updated_at: string;
}

// A provider as a request registers it, or replaces one.
export type ProviderDraft = Pick<
  Provider,
  "name" | "url" | "headers" | "api_key" | "auth"
> & { space?: string };

// What a check of an endpoint found: whether it answered, with which HTTP
// status, why it was not reached or listed nothing, what it said as it
// refused, and the models of a provider or the tools of an MCP server that
// it listed.
export interface Check {
  reached: boolean;
  status?: number;
  reason?: string;
  message?: string;
  models?: string[];
  tools?: string[];
}

// What was read of the server with the version that it had then: a request
// that replaces it sends the version back, and is refused if someone has
// replaced it since.
export interface Versioned<Kind> {
  value: Kind;
  version?: string;
}

// What a check of a space's secret store found: whether the store was
// reached, why not if it was not, and which of the keys that the space's
// providers and MCP servers name it has.
export interface StoreCheck {
  reached: boolean;
  reason?: string;
  keys?: { key: string; present: boolean }[];
}

// An agent: a harness with a model, instructions and MCP servers.
export interface Agent {
  id: string;
  space: string;
  name: string;
  description?: string;
  harness: string;
  instructions?: string;
  // The ID of the model's provider, and the provider's name for the model.
  provider: string;
  model: string;
  // The IDs of the agent's MCP servers, and their names in the same order.
  mcp_servers?: string[];
  mcp_server_names?: string[];
  // How many of the agent's sessions have not ended, if any.
  open_sessions?: number;
  // What its sessions used, summed, where the agent is read alone.
  usage?: Usage;
  created_at: string;
  updated_at: string;
}

// An agent as a request registers it, or replaces one. A request that
// replaces one does not change its harness.
export type AgentDraft = Pick<
  Agent,
  "name" | "description" | "instructions" | "provider" | "model" | "mcp_servers"
> & { space?: string; harness?: string };

// An MCP server that a space registered for its agents: a server at a URL,
// or with the transport stdio a command that runs in the sandbox.
export interface McpServer {
  id: string;
  space: string;
  name: string;
  transport?: string;
  url?: string;
  headers?: Header[];
  auth?: string;
  command?: string;
  args?: string[];
  env?: Record<string, string>;
  created_at?: string;
  updated_at?: string;
}

// An MCP server as a request registers it, or replaces one.
export type McpServerDraft = Pick<
  McpServer,
  "name" | "transport" | "url" | "headers" | "auth" | "command" | "args" | "env"
> & { space?: string };

// The tokens that a harness reported, as it counts them.
export interface Usage {
  total_tokens?: number;
  input_tokens?: number;
  output_tokens?: number;
  thought_tokens?: number;
  cached_read_tokens?: number;
  cached_write_tokens?: number;
}

// What the server tells as something of a space changes: what changed, by
// its kind, and what is gone.
export type SpaceEvent =
  | { type: "space" | "agent" | "provider" | "mcp_server" }
  | { type: "deleted"; kind: string; id: string };

// A request that the API refused, with the code and the message of its
// answer.
export class ApiError extends Error {
  readonly status: number;
  readonly code: string;

  constructor(status: number, code: string, message: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
  }
}

export class Api {
  readonly #base: string;
  readonly #fetch: Fetch;

  // The API is at base, and send is how requests reach it.
  constructor(base: string, send: Fetch) {
    this.#base = base;
    this.#fetch = send;
  }

  // Answered without a token.
  auth(signal?: AbortSignal): Promise<Auth> {
    return this.#get("/v1/auth", signal);
  }

  me(signal?: AbortSignal): Promise<Me> {
    return this.#get("/v1/me", signal);
  }

  // The spaces that the caller sees, in the order of their names.
  async spaces(signal?: AbortSignal): Promise<Space[]> {
    const listed = await this.#get<{ spaces: Space[] }>("/v1/spaces", signal);
    return listed.spaces;
  }

  // The agents of the space, oldest first.
  async agents(space: string, signal?: AbortSignal): Promise<Agent[]> {
    const query = new URLSearchParams({ space });
    const listed = await this.#get<{ agents: Agent[] }>(
      `/v1/agents?${query}`,
      signal,
    );
    return listed.agents;
  }

  // The names of the harnesses that agents can use.
  async harnesses(signal?: AbortSignal): Promise<string[]> {
    const listed = await this.#get<{ harnesses: { name: string }[] }>(
      "/v1/harnesses",
      signal,
    );
    return listed.harnesses.map((harness) => harness.name);
  }

  // The agent, with what its sessions used and its version.
  agent(id: string, signal?: AbortSignal): Promise<Versioned<Agent>> {
    return this.#read(`/v1/agents/${encodeURIComponent(id)}`, signal);
  }

  registerAgent(draft: AgentDraft): Promise<Agent> {
    return this.#send("POST", "/v1/agents", { body: draft });
  }

  // Replaces the agent: only if it still has the version, if one is given,
  // and else the API refuses with 412.
  replaceAgent(
    id: string,
    draft: AgentDraft,
    version?: string,
  ): Promise<Agent> {
    return this.#send("PUT", `/v1/agents/${encodeURIComponent(id)}`, {
      body: draft,
      version,
    });
  }

  // Deletes the agent, which ends its sessions.
  deleteAgent(id: string): Promise<void> {
    return this.#send("DELETE", `/v1/agents/${encodeURIComponent(id)}`);
  }

  // The address at which the agent is called over A2A.
  agentAddress(id: string): string {
    return `${this.#base}/a2a/agents/${encodeURIComponent(id)}`;
  }

  // The model providers of the space, oldest first.
  async providers(space: string, signal?: AbortSignal): Promise<Provider[]> {
    const query = new URLSearchParams({ space });
    const listed = await this.#get<{ providers: Provider[] }>(
      `/v1/providers?${query}`,
      signal,
    );
    return listed.providers;
  }

  // The provider, with its version.
  provider(id: string, signal?: AbortSignal): Promise<Versioned<Provider>> {
    return this.#read(`/v1/providers/${encodeURIComponent(id)}`, signal);
  }

  registerProvider(draft: ProviderDraft): Promise<Provider> {
    return this.#send("POST", "/v1/providers", { body: draft });
  }

  // Replaces the provider: only if it still has the version, if one is
  // given, and else the API refuses with 412.
  replaceProvider(
    id: string,
    draft: ProviderDraft,
    version?: string,
  ): Promise<Provider> {
    return this.#send("PUT", `/v1/providers/${encodeURIComponent(id)}`, {
      body: draft,
      version,
    });
  }

  deleteProvider(id: string): Promise<void> {
    return this.#send("DELETE", `/v1/providers/${encodeURIComponent(id)}`);
  }

  // Checks a provider without keeping it: one that is not registered, or
  // with its ID one that is, with the values that it keeps.
  checkProvider(
    draft: ProviderDraft & { id?: string },
    signal?: AbortSignal,
  ): Promise<Check> {
    return this.#send("POST", "/v1/providers/check", { body: draft, signal });
  }

  // Checks the secret store of the space, which declares one: for its
  // editors and for administrators.
  checkStore(space: string, signal?: AbortSignal): Promise<StoreCheck> {
    return this.#send(
      "POST",
      `/v1/spaces/${encodeURIComponent(space)}/secret-store/check`,
      { signal },
    );
  }

  // The MCP servers of the space, the oldest first.
  async mcpServers(space: string, signal?: AbortSignal): Promise<McpServer[]> {
    const query = new URLSearchParams({ space });
    const listed = await this.#get<{ mcp_servers: McpServer[] }>(
      `/v1/mcp-servers?${query}`,
      signal,
    );
    return listed.mcp_servers;
  }

  // The MCP server, with its version.
  mcpServer(id: string, signal?: AbortSignal): Promise<Versioned<McpServer>> {
    return this.#read(`/v1/mcp-servers/${encodeURIComponent(id)}`, signal);
  }

  registerMcpServer(draft: McpServerDraft): Promise<McpServer> {
    return this.#send("POST", "/v1/mcp-servers", { body: draft });
  }

  // Replaces the server: only if it still has the version, if one is
  // given, and else the API refuses with 412.
  replaceMcpServer(
    id: string,
    draft: McpServerDraft,
    version?: string,
  ): Promise<McpServer> {
    return this.#send("PUT", `/v1/mcp-servers/${encodeURIComponent(id)}`, {
      body: draft,
      version,
    });
  }

  // Deletes the server, which the agents that use it lose.
  deleteMcpServer(id: string): Promise<void> {
    return this.#send("DELETE", `/v1/mcp-servers/${encodeURIComponent(id)}`);
  }

  // Checks a server at a URL without keeping it: one that is not
  // registered, or with its ID one that is, with the values that it keeps.
  checkMcpServer(
    draft: McpServerDraft & { id?: string },
    signal?: AbortSignal,
  ): Promise<Check> {
    return this.#send("POST", "/v1/mcp-servers/check", {
      body: draft,
      signal,
    });
  }

  // Opens the stream of what changes in the space, and resolves once it
  // is open, with the changes as the server tells them until the stream
  // ends. The stream tells only what changes after it opens.
  async spaceEvents(
    space: string,
    signal: AbortSignal,
  ): Promise<AsyncGenerator<SpaceEvent>> {
    const response = await this.#ask(
      `/v1/spaces/${encodeURIComponent(space)}/events`,
      { headers: { accept: "text/event-stream" }, signal },
    );
    return (async function* () {
      for await (const { event: type, data } of events(response)) {
        const told = JSON.parse(data) as object;
        if (type === "deleted") {
          yield { type, ...(told as { kind: string; id: string }) };
        } else if (
          type === "space" ||
          type === "agent" ||
          type === "provider" ||
          type === "mcp_server"
        ) {
          yield { type };
        }
      }
    })();
  }

  // Sends the request, and resolves with the answer if the API took it.
  async #ask(path: string, init: RequestInit): Promise<Response> {
    // Called on its own: a browser's fetch refuses to be another object's
    // method.
    const send = this.#fetch;
    const response = await send(this.#base + path, init);
    if (!response.ok) throw await refusal(response);
    return response;
  }

  async #get<T>(path: string, signal?: AbortSignal): Promise<T> {
    const response = await this.#ask(path, {
      headers: { accept: "application/json" },
      signal,
    });
    return (await response.json()) as T;
  }

  // Reads what is at the path, with the version that the answer names.
  async #read<T>(path: string, signal?: AbortSignal): Promise<Versioned<T>> {
    const response = await this.#ask(path, {
      headers: { accept: "application/json" },
      signal,
    });
    return {
      value: (await response.json()) as T,
      version: response.headers.get("etag") ?? undefined,
    };
  }

  // Sends a request that changes something, and resolves with the answer,
  // or with nothing if the answer has no content. version is the version
  // of what the request replaces, if it replaces only that.
  async #send<T>(
    method: string,
    path: string,
    {
      body,
      signal,
      version,
    }: { body?: object; signal?: AbortSignal; version?: string } = {},
  ): Promise<T> {
    const response = await this.#ask(path, {
      method,
      headers: {
        accept: "application/json",
        ...(body && { "content-type": "application/json" }),
        ...(version && { "if-match": version }),
      },
      ...(body && { body: JSON.stringify(body) }),
      signal,
    });
    return (response.status === 204 ? undefined : await response.json()) as T;
  }
}

// What stands in front of the API may refuse a request too, and not as the
// API does.
async function refusal(response: Response): Promise<ApiError> {
  const text = await response.text();
  try {
    const body: unknown = JSON.parse(text);
    if (
      typeof body === "object" &&
      body !== null &&
      "code" in body &&
      typeof body.code === "string" &&
      "message" in body &&
      typeof body.message === "string"
    ) {
      return new ApiError(response.status, body.code, body.message);
    }
  } catch {
    // Not JSON.
  }
  const said = text.trim().split("\n", 1)[0] || response.statusText;
  return new ApiError(response.status, "", said || `HTTP ${response.status}`);
}

// The events of a response that streams them, as the server sends each.
async function* events(response: Response) {
  const reader = response
    .body!.pipeThrough(new TextDecoderStream())
    .pipeThrough(new EventSourceParserStream())
    .getReader();
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) return;
      yield value;
    }
  } finally {
    reader.releaseLock();
  }
}
