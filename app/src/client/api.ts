// A client of an installation's API under /v1. The types are the API's
// responses, as its reference describes them.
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
  created_at: string;
  updated_at: string;
}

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
