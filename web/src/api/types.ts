// The API's resources, as docs/src/content/docs/reference/api describes
// them.

// The caller, from GET /v1/me. Without an identity provider, only admin is
// set.
export interface Me {
  id?: string;
  subject?: string;
  username?: string;
  display_name?: string;
  groups?: string[];
  admin: boolean;
}

export interface Project {
  id: string;
  slug: string;
  // For display only; empty if not set.
  name: string;
  created_at: string;
}

export type Permission =
  | "project.view"
  | "agents.manage"
  | "connections.manage"
  | "sessions.run"
  | "sessions.view_all"
  | "sessions.control_all";

// A role and its permissions, the same in every project.
export interface Role {
  name: string;
  permissions: Permission[];
  updated_at?: string;
  updated_by?: string;
}

// A project member: a user or group of the identity provider, with a role,
// or with permissions for the role "custom".
export interface Member {
  id: string;
  project_id: string;
  // A user who has not signed in yet has only a username.
  user?: { id?: string; username: string; display_name?: string };
  group?: string;
  role: string;
  permissions?: Permission[];
  created_at: string;
  updated_at: string;
  updated_by?: string;
}

// Where a secret is kept: by Aviary, or in one of the project's secret
// stores.
export type Secret =
  { stored: true } | { store: string; path: string; key: string };

export type ApiKey = Secret;

// A header sent with requests to an endpoint: a value that project members
// can see, or a secret.
export interface Header {
  name: string;
  value?: string;
  secret?: Secret;
}

export interface Provider {
  id: string;
  project_id: string;
  name: string;
  url: string;
  headers?: Header[];
  api_key?: ApiKey;
  created_at: string;
  updated_at: string;
}

// The result of asking a model provider for its models. models is set if
// the endpoint answered with a list, and reason if it did not answer.
export interface ProviderModels {
  reached: boolean;
  status?: number;
  models?: string[];
  reason?: string;
  duration_ms: number;
}

export interface Agent {
  id: string;
  project_id: string;
  slug: string;
  name: string;
  description: string;
  harness: string;
  // The ID of a project provider, and that provider's name for the model.
  model: { provider: string; name: string };
  instructions?: string;
  // IDs of the project's MCP servers that the agent's sessions have on,
  // except where a session turned one on or off.
  mcp_servers?: string[];
  created_at: string;
  updated_at: string;
  deleted_at?: string;
}

// An MCP transport: Streamable HTTP, or HTTP with server-sent events.
export type Transport = "http" | "sse";

export interface Tool {
  name: string;
  description?: string;
}

export interface McpServer {
  id: string;
  project_id: string;
  // The name that agents know the server and its tools by.
  slug: string;
  // For display only; empty if not set.
  name: string;
  url: string;
  transport: Transport;
  headers?: Header[];
  // The tools that the server last listed, and when.
  tools?: Tool[];
  tools_listed_at?: string;
  created_at: string;
  updated_at: string;
}

// The result of asking an MCP server for its tools. reason says why the
// server did not answer or did not list its tools.
export interface McpServerTools {
  reached: boolean;
  status?: number;
  tools?: Tool[];
  reason?: string;
  duration_ms: number;
}

export interface Harness {
  name: string;
}

export interface SecretStore {
  id: string;
  project_id: string;
  name: string;
  // How the store is accessed, such as "kv-v2".
  kind: string;
  // What the kind needs to reach the store, without the credential, which
  // is never returned.
  settings?: Record<string, unknown>;
  created_at: string;
  updated_at: string;
}

// A tool call, as the harness reports it.
export interface ToolCall {
  id?: string;
  title?: string;
  kind?: string;
  input?: unknown;
  // For a call to an MCP server's tool: the server and the tool, as the turn
  // had them when the harness reported the call.
  mcp?: { server: string; slug: string; tool: string };
}

// An agent's request for a person to approve what it is about to do.
export interface ApprovalRequest {
  id: string;
  tool_call?: ToolCall;
  options: { id: string; name: string; kind: string }[];
}

export type TurnState =
  "queued" | "running" | "completed" | "failed" | "cancelled" | "expired";

// The installation's limits on message attachments: the largest file in
// bytes, and the most files per message. Both are 0 if messages take no
// files.
export interface Limits {
  max_attachment_bytes: number;
  max_attachments: number;
  // The largest file that can be uploaded to a workspace, in bytes.
  max_file_bytes: number;
}

// A workspace directory entry.
export interface Entry {
  name: string;
  // A symlink has its target's type, or "symlink" if the target is not in
  // the workspace. Anything that is neither a file nor a directory, such as
  // a pipe, is "other".
  type: "file" | "directory" | "symlink" | "other";
  // A file's size in bytes.
  size?: number;
  modified_at: string;
  // A symlink's target path.
  target?: string;
}

// A workspace directory's entries: directories first, each group by name.
// If there are more, next names the last entry returned.
export interface Listing {
  entries: Entry[];
  next?: string;
}

// A workspace search result, with its path in the workspace.
export interface Found extends Entry {
  path: string;
}

// A file attached to a message.
export interface Attachment {
  id: string;
  name: string;
  // The media type that the uploader gave, such as "application/pdf".
  media_type: string;
  // In bytes.
  size: number;
}

// A turn: a message to a session, and what the agent did with it. A session
// includes its newest turn, without its text, attachments and items.
export interface Turn {
  id: string;
  session_id: string;
  // The turn's position in its session, from 1.
  seq: number;
  state: TurnState;
  text?: string;
  // The message's attachments, in order.
  attachments?: Attachment[];
  created_by?: string;
  created_at: string;
  // When the harness was ready for the message.
  started_at?: string;
  ended_at?: string;
  cancel_requested_at?: string;
  // The turn's position in the queue while it waits. Only the turn's events
  // report it, not its record.
  position?: number;
  failure?: { reason: string; message?: string };
  // Why the harness ended the turn, if it reported a reason.
  stop_reason?: string;
  usage?: Usage;
  // Approval requests that wait for an answer, while the turn has not ended.
  approvals?: ApprovalRequest[];
  // IDs of the surfaces that wait for a person to act, while the turn has
  // not ended.
  surfaces?: string[];
  // Set if this turn's message is what a person did on a surface of an
  // earlier turn.
  action?: Acted;
  // What the agent said and did. The turn's record has it once the turn has
  // ended; until then the web UI assembles it from the events.
  items?: Item[];
}

// A turn's token usage, as the harness reports it.
export interface Usage {
  input_tokens: number;
  output_tokens: number;
  thought_tokens?: number;
  cached_read_tokens?: number;
  cached_write_tokens?: number;
}

// A part of what an agent said and did in a turn.
export type Item =
  | { type: "message"; text: string }
  | { type: "thought"; text: string }
  | { type: "plan"; entries?: PlanEntry[] }
  // MCP servers that the session had on but whose transport the harness
  // does not support. The turn ran without them.
  | {
      type: "mcp_unsupported";
      servers?: { id: string; name: string; transport: Transport }[];
    }
  | ({
      type: "tool_call";
      status?: string;
      output?: unknown;
      meta?: unknown;
    } & ToolCall)
  // A surface that the agent drew: its A2UI messages in order, with the
  // data that people sent from it. waiting is set while the agent waits for
  // an answer on it, and asked if the agent waited on it at all.
  | {
      type: "surface";
      id: string;
      messages: Record<string, unknown>[];
      waiting?: boolean;
      asked?: boolean;
    }
  // A person's answer on a surface that the agent waited on, at its place in
  // the turn: the text that the conversation shows, and the action of the
  // button they pressed, if any.
  | {
      type: "answer";
      surface: string;
      text: string;
      action?: { name: string; context?: Record<string, unknown> };
      by?: string;
    }
  | ({
      type: "approval";
      // How the request ended: "selected" with the chosen option_id, or
      // another outcome without one.
      outcome?: string;
      option_id?: string;
      answered_by?: string;
    } & Partial<ApprovalRequest>);

// A person's answer on a surface that an agent waits on: the text that the
// conversation shows, the action of the button they pressed, and the
// surface's data if they changed it.
export interface Answer {
  text: string;
  action?: { name: string; context?: Record<string, unknown> };
  data?: Record<string, unknown>;
}

// What a person did on a surface after its turn ended: the A2UI action with
// its context, and the surface's data if they changed it, which the surface
// then shows. The turn that it starts has the action's text as its message.
export interface Acted {
  // The turn that drew the surface.
  turn: string;
  surface: string;
  name: string;
  context?: Record<string, unknown>;
  data?: Record<string, unknown>;
}

export interface PlanEntry {
  content: string;
  status: "pending" | "in_progress" | "completed";
  priority?: string;
}

export interface Session {
  id: string;
  agent_id: string;
  title: string;
  created_by?: string;
  created_at: string;
  ended_at?: string;
  // Why the session ended, unless a caller ended it.
  end_reason?: "expired" | "agent_deleted";
  // Absent while the session has no sandbox: until its first turn or the
  // first file written to its workspace, and after it has ended.
  sandbox?: "awake" | "asleep" | "lost";
  // IDs of the MCP servers for the next turn: the agent's, with what the
  // session turned on or off. Absent once the session has ended.
  mcp_servers?: string[];
  last_turn?: Turn;
}
