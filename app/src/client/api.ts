// A client of an installation's API under /v1. The types are the API's
// responses, as its reference describes them.
import { EventSourceParserStream } from "eventsource-parser/stream";
import type { Fetch } from "../platform/platform.ts";
import { addressed, bodyPath } from "./bodies.ts";
import { limited } from "./limited.ts";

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
  // True for administrators and where callers do not sign in.
  admin: boolean;
  // The caller's roles, by the names of the spaces in which it has one.
  roles?: Record<string, Role>;
  // Whether a turn of theirs has not ended, or background work goes on.
  working?: boolean;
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
  // Whether the agent draws surfaces, such as charts and forms, for the
  // clients that show them.
  a2ui?: boolean;
  // Messages with which a person may begin.
  examples?: string[];
  // What it is drawn as, if one was picked.
  look?: string;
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
  | "name"
  | "description"
  | "instructions"
  | "provider"
  | "model"
  | "mcp_servers"
  | "a2ui"
  | "examples"
  | "look"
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

// The tokens that were new to the model: all but those that it read again
// from its cache, which are most of what a long conversation takes.
export function fresh(usage?: Usage): number | undefined {
  if (usage?.total_tokens === undefined) return undefined;
  return Math.max(usage.total_tokens - (usage.cached_read_tokens ?? 0), 0);
}

// What a list in the order places a session by, beside its ID.
const placed: Record<SessionOrder, (of: Session) => string | number> = {
  active: ({ active_at }) => active_at,
  inactive: ({ active_at }) => active_at,
  waiting: ({ waiting_since }) => waiting_since!,
  tokens: ({ usage }) =>
    (usage?.total_tokens ?? 0) - (usage?.cached_read_tokens ?? 0),
};

// What all of them took together, if that is known of each.
export function together(all: readonly (Usage | undefined)[]) {
  const sum: Usage = {};
  for (const usage of all) {
    if (usage?.total_tokens === undefined) return undefined;
    for (const [kind, tokens] of Object.entries(usage) as [
      keyof Usage,
      number,
    ][]) {
      sum[kind] = (sum[kind] ?? 0) + tokens;
    }
  }
  return sum;
}

// A person, where callers sign in: who opened a session, or sent a message.
export interface Person {
  issuer: string;
  subject: string;
  name?: string;
}

// How an open session is, one of these at a time. In the background only
// work beside its turns goes on.
export type SessionStatus =
  "waiting" | "running" | "queued" | "failed" | "background" | "idle";

// One strip of recent sessions uses only this small part of each session.
export interface SessionSummary {
  id: string;
  agent_id: string;
  title: string;
  active_at: string;
  status: SessionStatus | "ended" | "unknown";
  needs_response: boolean;
}

// What was asked of agents in some time, and what it took, as far as that is
// known.
export interface Asked {
  requests: number;
  distinct_sessions: number;
  failed_requests: number;
  usage?: Usage;
}

// A whole period of it.
export interface SessionPeriod extends Asked {
  ended_sessions: number;
  waiting_requests: number;
  reported_requests: number;
}

// How the sessions are now.
export interface SessionCounts {
  open: number;
  waiting: number;
  needs_response: number;
  running: number;
  queued: number;
  failed: number;
  background: number;
  idle: number;
  last_active_at?: string;
}

export interface SessionStats {
  observed_at: string;
  total: SessionCounts;
  agents: ({ agent_id: string } & SessionCounts)[];
}

// How long a part of a period is.
export type Bucket = "1m" | "15m" | "1h" | "1d" | "1w";

// What was asked in a period, of all together, part by part, and of each.
export interface UsageStats {
  since: string;
  until: string;
  total: { period: SessionPeriod };
  buckets: ({ start: string } & Asked)[];
  agents: { agent_id: string; period: SessionPeriod }[];
}

// Which sessions a list has first: those that were active last, or those that
// were not for the longest, those that have waited longest for an answer, of
// those that wait alone, or those that took the most tokens.
export type SessionOrder = "active" | "inactive" | "waiting" | "tokens";

export interface SessionFilters {
  q?: string;
  status?: readonly SessionStatus[];
  // Only those that wait for the caller's answer.
  needsResponse?: boolean;
  // Only those that agents opened, or only those that none did.
  called?: boolean;
  // Those that were active last are first unless it says otherwise.
  order?: SessionOrder;
}

// A session: a conversation with an agent, in a sandbox of its own.
export interface Session {
  id: string;
  agent_id: string;
  // That of its first message, until a client gives it another.
  title: string;
  created_at: string;
  // When the newest message to it came.
  active_at: string;
  // The session whose agent opened this one over A2A, if one did.
  parent_session?: string;
  owner?: Person;
  ended_at?: string;
  end_reason?: string;
  sandbox?: "awake" | "asleep" | "lost";
  last_turn?: TurnState;
  // The turn to answer can be older than the last message in the queue.
  waiting_turn_id?: string;
  // Since when it waits for an answer, while it does, and what it asks first.
  waiting_since?: string;
  waiting_for?: WaitingFor;
  // The MCP servers that the session's next turns use: its agent's, but
  // for those that the session turned on or off for itself.
  mcp_servers?: { id: string; name: string }[];
  usage?: Usage;
  background?: Background;
}

// What a session asks, in short, which is not enough to answer it: leave to
// call a tool, with what the harness calls the call and what the agent says
// that it is for, if they were told, or an answer on a surface.
export interface WaitingFor {
  kind: "approval" | "surface";
  tool_kind?: string;
  title?: string;
  description?: string;
}

// What goes on in a session beside its turns, if anything does: how many
// commands and subagents run, how many requests for leave wait for the
// session's owner, and whether the agent writes without a message to
// reply to.
export interface Background {
  running?: number;
  waiting?: number;
  responding?: boolean;
}

export function waitingTurn(session: Session): string | undefined {
  if (session.ended_at) return;
  return (
    session.waiting_turn_id ??
    (session.last_turn?.waiting ? session.last_turn.id : undefined)
  );
}

// Whether the session waits for its owner to answer: in a turn, or in what
// goes on beside its turns.
export function waits(session: Session): boolean {
  return (
    waitingTurn(session) !== undefined ||
    (!session.ended_at && !!session.background?.waiting)
  );
}

// Whether a turn of the session is not over, which keeps it from being ended.
// Ending it is the way out of a turn whose stop nobody could confirm.
export function busy(session: Session): boolean {
  return (
    !!session.waiting_turn_id ||
    (!!session.last_turn &&
      !session.last_turn.ended_at &&
      session.last_turn.execution !== "quarantined")
  );
}

// Each wait on the same surface has its own request.
export interface SurfaceRequest {
  id: string;
  request: string;
}

// A turn of a session, without what was said and done in it.
export interface TurnState {
  id: string;
  // The turn's number in its session, from 1.
  seq: number;
  state:
    "queued" | "running" | "completed" | "failed" | "cancelled" | "expired";
  execution?:
    "not_granted" | "granted" | "unknown" | "stopping" | "quarantined";
  // Whether the turn waits for a person's answer.
  waiting?: boolean;
  surface_requests?: SurfaceRequest[];
  created_at: string;
  started_at?: string;
  ended_at?: string;
  stop_reason?: string;
  failure?: { reason: string; message?: string };
  usage?: Usage;
  // The turn whose agent sent the message over A2A, if one did.
  parent_turn?: string;
}

// What a turn in the queue waits for: an earlier turn of its session, one of
// its sender's sessions that are at work, as many as limit lets be so at
// once, or a worker with room. A turn that has left the queue waits for
// nothing. Only the sender is told which sessions.
export interface Queued {
  waits_for?: "turn" | "sender" | "worker";
  limit?: number;
  sessions?: ActiveSession[];
}

// A session that is at work, by its agent and that one's space, and what keeps
// it so: a turn, what goes on beside the turns, or a terminal, a command or a
// transfer of files that a person has open.
export interface ActiveSession {
  id: string;
  agent_id: string;
  space: string;
  title: string;
  at: ("turn" | "background" | "workspace")[];
}

// What the agent of a session asked of another over A2A: the turn that its
// message began, and the session of that turn.
export interface Call {
  turn: TurnState;
  session: Session;
}

// A long value, of which an item or an event has only the beginning, or
// nothing: its place as a JSON Pointer, the text that has the whole of it, and
// how many bytes of that text are of the value.
export interface Body {
  at: string;
  body: string;
  end: number;
  sha256?: string;
  // The text follows what is at the place, as the head of a data URL.
  appends?: boolean;
  // The text is the JSON of the value.
  json?: boolean;
  // There is nothing to read: the server had no room to keep it.
  dropped?: boolean;
}

// A long value of a turn's item, by its number from 1. The turn itself, with
// its message and why it failed, is 0.
export interface Excerpt extends Body {
  turn_id: string;
  item: number;
  // Whether a message has files that its beginning does not tell of.
  media?: boolean;
}
export interface ItemPage {
  surface_requests?: SurfaceRequest[];
  items?: Item[];
  excerpts?: Excerpt[];
  revision?: number;
  next_item?: number;
}

// A turn, with the message that began it and what the agent said and did.
export interface Turn extends TurnState, ItemPage {
  // The session of the parent turn, while it is kept.
  parent_session?: string;
  sender?: Person;
  // Who stopped a turn that was cancelled, where callers sign in.
  cancelled_by?: Person;
  message: Message;
  waiting_item?: number;
  last_message_item?: number;
  // Whether the saved history has a gap.
  incomplete?: boolean;
  // When the server learned that the agent remembers the turn no longer,
  // as when its sandbox was lost: all of it, or what came after the
  // request of its harness with this ID.
  forgotten_at?: string;
  forgotten_after?: string;
  // The last responses that the agent began by itself after the turn, in
  // order, and whether there are more before them.
  follow_ups?: Work[];
  earlier_follow_ups?: boolean;
}

// What an agent does beside the turns of its session: a command that runs
// in the background, an agent that it gave a task, or a response that it
// began without a message to reply to. It goes on as the turn that started
// it ends.
export interface Work {
  id: string;
  kind: "terminal" | "subagent" | "response";
  // The command, or what the harness calls a subagent, and what else it
  // says of the subagent. Both are cut short.
  title?: string;
  description?: string;
  // A subagent waits for an answer. The harness does not say how work is
  // that is unknown, or it was lost with its sandbox if it has ended.
  state: "running" | "waiting" | "ended" | "unknown";
  stop_reason?: string;
  // The turn that started the work, if it is known, or that a response
  // follows.
  turn_id?: string;
  turn_seq?: number;
  subagent_id?: string;
  // What names a command in the content of the call that ran it.
  terminal_id?: string;
  started_at: string;
  ended_at?: string;
  // Whether the harness can stop this work alone.
  cancellable?: boolean;
  // Whether later output of a command was not kept.
  output_truncated?: boolean;
  // Whether a response goes on with the turn that it follows, whose own work
  // ended right before it, and what it took, once it has ended.
  continues?: boolean;
  usage?: Usage;
  // The last request to stop it. The harness has until confirm_by to end
  // the work, which can be asked for again after that.
  cancel?: { at: string; by?: Person; confirm_by: string };
  // The last events of a response, in the list of turns, where that has room
  // for them.
  events?: WorkEvents;
}

// An event of work, as those of a turn are, and the long values that its data
// has not.
export interface WorkEvent {
  seq: number;
  type: string;
  at: string;
  data: Record<string, unknown>;
  bodies?: Body[];
}

// Events of work, in order, the positions that they cover, and whether
// there are more in the direction in which they were read.
export interface WorkEvents {
  events: WorkEvent[];
  first?: number;
  last?: number;
  more?: boolean;
}

// A request for a person's leave that no turn waits for: the work that
// asks, if the harness says, the answer that the owner gave, which the
// harness has until confirm_by to take, and the outcome once it is closed.
export interface WorkApproval extends Pick<
  Approval,
  "id" | "tool_call" | "options" | "option_id"
> {
  work_id?: string;
  bodies?: Body[];
  asked_at: string;
  answered_at?: string;
  confirm_by?: string;
  outcome?: "selected" | "cancelled" | "unknown";
}

// The commands and subagents of a session, those that go on oldest first or
// those that have ended last first, and its open requests, oldest first.
// tracked tells whether the harness reports what it runs in the background,
// once a turn has started. A session's stream adds the response that the
// agent writes or, if it writes none, the last one after the newest turn.
export interface SessionWork {
  work: Work[];
  // How many have ended, in the list of those.
  total?: number;
  approvals: WorkApproval[];
  tracked?: boolean;
  response?: Work;
}

// A message, as A2A has it: with what its extensions say in its metadata,
// and the tasks that it refers to, such as the one whose surface it acts on.
export interface Message {
  messageId: string;
  role: "ROLE_USER" | "ROLE_AGENT";
  parts: Part[];
  metadata?: Record<string, unknown>;
  referenceTaskIds?: string[];
}

// A part of a message: a text, or a file by its bytes or its address, or
// data.
export interface Part {
  text?: string;
  raw?: string;
  url?: string;
  data?: unknown;
  filename?: string;
  mediaType?: string;
}

// A file that was uploaded for a message to an agent to name, by its url.
export interface Uploaded {
  id: string;
  url: string;
  name: string;
  media_type?: string;
  size: number;
  created_at: string;
}

// What was read of a file: its bytes, or the first of them, and how large
// the whole file is, unless the API's answer did not show it.
export interface Read {
  bytes: Blob;
  size?: number;
}

// An entry of a session's workspace, the directory of its sandbox where
// its agent works: a file, a directory, or something else. A link has the
// type of what it names, or symlink if that is missing or outside the
// workspace, and the path that it names in target. A file has its size,
// in bytes, and its version, which changes when the file does. What a
// search found has its path in the workspace.
export interface Entry {
  name: string;
  type: "file" | "directory" | "other" | "symlink";
  size?: number;
  modified_at: string;
  version?: string;
  target?: string;
  path?: string;
}

// A page of a directory of a workspace: its directories first, and each
// kind by name. next goes on to the entries after it, if there are any.
export interface Listed {
  entries: Entry[];
  next?: string;
}

// What a write requires of the file that is at its path: that it has the
// version still, or that there is none.
export interface Unless {
  version?: string;
  absent?: boolean;
}

// How full the context of a session's harness is: the tokens in it, of the
// size of the model's window, if the harness tells that.
export interface Context {
  used: number;
  size?: number;
}

// How much of the CPU and memory of a session's sandbox is in use, of what
// the sandbox has: CPUs, of which 0.5 is half of one, and bytes of memory.
export interface Resources {
  cpu: { used: number; limit: number };
  memory: { used: number; limit: number };
}

// What the server tells of a session that is followed: the session as it
// is and as it changes, a turn that was queued, by its task, with its
// number in the session and who sent it, how full the context of the
// session's harness is, how much of the CPU and memory of its sandbox is in
// use while a turn runs, and how the session's sandbox is readied for a
// turn: it starts or wakes, and then it is ready, or the turn has ended
// before. Of what goes on beside the turns it tells all as a stream begins,
// then each work and each request as it changes, and that work has more
// events. id is the event's, from which a later stream goes on.
export type SessionEvent = { id?: string } & (
  | { type: "session"; session: Session }
  | { type: "task"; task: string; seq: number; sender?: Person }
  | { type: "context"; context: Context }
  // The title that the harness gives the conversation, which the session
  // does not have by that.
  | { type: "title"; title: string }
  | { type: "resources"; resources: Resources }
  | { type: "background"; background: SessionWork }
  | { type: "work"; work: Work }
  | { type: "approval"; approval: WorkApproval }
  | { type: "output" }
  | {
      type: "sandbox";
      task: string;
      state: "starting" | "waking" | "ready" | "ended";
    }
);

// What an agent said, thought or did in a turn: what it said or thought
// is a text, or pieces of content that are not text. A turn has other
// kinds of items too, which have a type of their own.
export type Item =
  | { type: "message" | "thought"; text?: string; content?: Block[] }
  | Unsupported
  | ToolCall
  | Plan
  | Approval
  | SurfaceItem
  | AnswerItem
  | SubagentItem
  | { type: "mcp_unsupported" };

// Where the agent gave work to a subagent of its harness, which the
// session's background work has by the ID.
export interface SubagentItem {
  type: "subagent";
  id: string;
}

// A surface that the agent drew, as A2UI messages in order, and whether the
// agent waited on it for a person's answer.
export interface SurfaceItem {
  type: "surface";
  id: string;
  messages: Record<string, unknown>[];
  asked?: boolean;
}

// A person's answer on a surface on which the agent waited: what they said,
// and the button that they pressed, if they pressed one.
export interface AnswerItem {
  type: "answer";
  surface: string;
  request?: string;
  text?: string;
  // It is null where the button sent more than an item has.
  action?: { name: string; context?: Record<string, unknown> } | null;
  answered_by?: Person;
}

// The MCP servers of the agent that its harness cannot use, as their
// transport is not one that it has: the turn runs without them.
export interface Unsupported {
  type: "mcp_unsupported";
  servers?: { id?: string; name: string; transport?: string }[];
}

// A request of the agent's harness for a person's leave to call a tool,
// by its ID in its turn: the call, and the answers that the harness
// takes. Once someone has answered it has who did, and once the harness
// has the answer, or the turn stopped before one came, the outcome.
export interface Approval {
  type: "approval";
  id: string;
  tool_call?: Omit<ToolCall, "type">;
  options?: ApprovalOption[];
  waiting?: boolean;
  answer?: Message;
  answered_by?: Person;
  outcome?: "selected" | "cancelled";
  // The option that was chosen.
  option_id?: string;
}

export interface ApprovalOption {
  id: string;
  name?: string;
  // allow_once, allow_always, reject_once, or reject_always.
  kind?: string;
}

// The plan that the agent made for a turn, as it was last: what it means
// to do, in order, and how far each is.
export interface Plan {
  type: "plan";
  entries?: PlanEntry[];
}

export interface PlanEntry {
  content: string;
  status?: "pending" | "in_progress" | "completed";
}

// A call of a tool, as the agent's harness tells it. Harnesses fill it
// differently: what a call is about is in its title, its input or its
// locations.
export interface ToolCall {
  type: "tool_call";
  id: string;
  title?: string;
  // What the tool does: read, edit, delete, move, search, execute, think,
  // fetch, or other.
  kind?: string;
  // pending, in_progress, completed, or failed.
  status?: string;
  // What the tool was given.
  input?: unknown;
  output?: unknown;
  // What the call shows: texts, and the changes of files.
  content?: ToolContent[];
  // The files that the call is about.
  locations?: { path: string; line?: number }[];
  // The MCP server, by its ID, and its tool, if the call is of one.
  mcp?: { server: string; tool: string };
  // When the harness told of the call first, and that it had ended.
  started_at?: string;
  ended_at?: string;
}

// A piece of content that is not text, as the agent's harness sent it: a
// picture or a sound with its bytes, in base64, what a file is named and
// where it is, or a file with its text or its bytes.
export interface Block {
  // How large the block's file is, in bytes, where the file is read, and what
  // tells it from others, if the block came without it. The server had no room
  // to keep one that was dropped.
  size?: number;
  url?: string;
  digest?: string;
  dropped?: boolean;
  // image, audio, resource_link, or resource.
  type: string;
  data?: string;
  mimeType?: string;
  uri?: string;
  name?: string;
  title?: string;
  resource?: { uri?: string; mimeType?: string; text?: string; blob?: string };
}

// A piece of what a tool call shows: a text, with a path the change of a
// file, from its old text to its new one, or a piece of content that is
// not text. Other types have other fields.
export interface ToolContent extends Block {
  text?: string;
  path?: string;
  old_text?: string | null;
  new_text?: string;
  changes?: { operation: string; path: string; oldPath?: string }[];
  patch?: { format: string; text: string };
  terminal_id?: string;
}

// What the server tells as something of a space changes: a session of the
// space's agents as it is now, or what else changed, by its kind, and what
// is gone.
export type SpaceEvent =
  | { type: "session"; session: Session }
  | { type: "space" | "agent" | "provider" | "mcp_server" }
  | { type: "deleted"; kind: string; id: string };

// The title that the server gives a session from the message that opens it:
// the first line of its text, or else the name of its first file, of at most
// 200 characters, with plain spaces and without control characters.
export function titleOf({ parts }: Pick<Message, "parts">): string {
  const lines = parts.flatMap((part) => part.text?.split("\n") ?? []);
  const names = parts.flatMap((part) => part.filename ?? []);
  const plain = (line: string) =>
    line
      .trim()
      .replace(/\s/g, " ")
      .replace(/\p{Cc}/gu, "");
  const line = [...lines, ...names].find(plain) ?? "";
  return [...plain(line)].slice(0, 200).join("");
}

// How many a page of each list has, and the list of an agent's newest
// sessions. A page with fewer is the last.
export const pageSize = {
  sessions: 50,
  turns: 20,
  recent: 5,
  calls: 50,
  entries: 200,
  work: 50,
};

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
  // The API sends only a few files at once to a person.
  readonly #few = limited(4);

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

  // How the sessions of the space and of each of its agents are now.
  sessionStats(space: string, signal?: AbortSignal) {
    return this.#get<SessionStats>(
      `/v1/spaces/${encodeURIComponent(space)}/sessions/stats`,
      signal,
    );
  }

  // What was asked of the space's agents, or of one, since a time until
  // another, or until now, in parts that begin by the clock of this device.
  usage(
    space: string,
    within: { since: string; until?: string; bucket: Bucket },
    agent?: string,
    signal?: AbortSignal,
  ) {
    const query = new URLSearchParams({
      ...within,
      time_zone: Intl.DateTimeFormat().resolvedOptions().timeZone,
      ...(agent && { agent }),
    });
    return this.#get<UsageStats>(
      `/v1/spaces/${encodeURIComponent(space)}/sessions/stats?${query}`,
      signal,
    );
  }

  async recentSessions(
    space: string,
    signal?: AbortSignal,
  ): Promise<SessionSummary[]> {
    const result = await this.#get<{ sessions: SessionSummary[] }>(
      `/v1/spaces/${encodeURIComponent(space)}/sessions/recent?limit=20`,
      signal,
    );
    return result.sessions;
  }

  // How many open sessions in this scope are in each state, and how many of
  // them the caller can answer.
  async sessionCounts(
    space: string,
    mine: boolean,
    agents: readonly string[],
    signal?: AbortSignal,
  ): Promise<SessionCounts> {
    const query = new URLSearchParams();
    if (mine) query.set("mine", "true");
    for (const agent of agents) query.append("agent", agent);
    const stats = await this.#get<{ total: SessionCounts }>(
      `/v1/spaces/${encodeURIComponent(space)}/sessions/stats${query.size ? "?" + query : ""}`,
      signal,
    );
    return stats.total;
  }

  // A page of the sessions of the space's agents: those after the one that
  // the page before ended with, only the caller's own with mine, with agents
  // only those of the agents with those IDs, and with ended only those that
  // have ended, or only those that have not.
  async sessions(
    space: string,
    page: SessionFilters & {
      before?: Session;
      mine?: boolean;
      agents?: readonly string[];
      ended?: boolean;
    } = {},
    signal?: AbortSignal,
  ): Promise<Session[]> {
    const { order = "active" } = page;
    const query = new URLSearchParams({
      order,
      limit: String(pageSize.sessions),
    });
    if (page.mine) query.set("mine", "true");
    if (page.ended !== undefined) query.set("ended", String(page.ended));
    if (page.called !== undefined) query.set("called", String(page.called));
    for (const agent of page.agents ?? []) query.append("agent", agent);
    if (page.q) query.set("q", page.q);
    for (const status of page.status ?? []) query.append("status", status);
    if (page.needsResponse) query.set("needs_response", "true");
    if (page.before)
      query.set("before", `${placed[order](page.before)},${page.before.id}`);
    const listed = await this.#get<{ sessions: Session[] }>(
      `/v1/spaces/${encodeURIComponent(space)}/sessions?${query}`,
      signal,
    );
    return listed.sessions;
  }

  session(id: string, signal?: AbortSignal): Promise<Session> {
    return this.#get(`/v1/sessions/${encodeURIComponent(id)}`, signal);
  }

  // Those of the sessions that are in the space, by their IDs, of which a
  // request takes at most 100.
  async sessionsNamed(
    space: string,
    ids: readonly string[],
  ): Promise<Session[]> {
    const query = new URLSearchParams(ids.map((id) => ["id", id]));
    const listed = await this.#get<{ sessions: Session[] }>(
      `/v1/spaces/${encodeURIComponent(space)}/sessions?${query}`,
    );
    return listed.sessions;
  }

  // The few sessions of the agent that got a message last, of those that
  // have not ended and no agent opened: only the caller's own with mine.
  async recent(
    agent: string,
    mine: boolean,
    signal?: AbortSignal,
  ): Promise<Session[]> {
    const query = new URLSearchParams({
      order: "active",
      limit: String(pageSize.recent),
      ended: "false",
      called: "false",
    });
    if (mine) query.set("mine", "true");
    const listed = await this.#get<{ sessions: Session[] }>(
      `/v1/agents/${encodeURIComponent(agent)}/sessions?${query}`,
      signal,
    );
    return listed.sessions;
  }

  // A page of the session's turns, newest first: the turns before the one
  // with the number before.
  async turns(
    session: string,
    before?: number,
    signal?: AbortSignal,
  ): Promise<Turn[]> {
    const query = new URLSearchParams({ limit: String(pageSize.turns) });
    if (before !== undefined) query.set("before", String(before));
    const listed = await this.#get<{ turns: Turn[] }>(
      `/v1/sessions/${encodeURIComponent(session)}/turns?${query}`,
      signal,
    );
    return listed.turns.map((turn) =>
      addressed(turn, turnPath(session, turn.id)),
    );
  }

  // A page of what the session's agent asked of others, newest first: what
  // began before the turn with the ID.
  async calls(session: string, before?: string, signal?: AbortSignal) {
    const query = new URLSearchParams({ limit: String(pageSize.calls) });
    if (before !== undefined) query.set("before", before);
    const listed = await this.#get<{ calls: Call[] }>(
      `/v1/sessions/${encodeURIComponent(session)}/calls?${query}`,
      signal,
    );
    return listed.calls;
  }

  // One turn of the session, which may be far before those that were read.
  async turn(session: string, id: string, signal: AbortSignal) {
    const page = await this.#get<{ turns: Turn[] }>(
      `/v1/sessions/${encodeURIComponent(session)}/turns?turn=${encodeURIComponent(id)}`,
      signal,
    );
    const turn = page.turns.find((turn) => turn.id === id);
    return turn ? addressed(turn, turnPath(session, id)) : null;
  }

  // What the turn waits for in the queue, as this moment has it.
  queued(session: string, id: string, signal?: AbortSignal): Promise<Queued> {
    return this.#get(`${turnPath(session, id)}/queue`, signal);
  }

  async items(
    session: string,
    turn: Turn,
    after: number,
    signal?: AbortSignal,
  ): Promise<ItemPage> {
    const query = new URLSearchParams({ revision: String(turn.revision ?? 0) });
    if (after) query.set("after", String(after));
    const base = turnPath(session, turn.id);
    const page = await this.#get<ItemPage>(`${base}/items?${query}`, signal);
    if (
      page.revision !== (turn.revision ?? 0) ||
      (page.next_item !== undefined &&
        (!page.items?.length || page.next_item !== after + page.items.length))
    )
      throw new Error("The turn changed. Reload the conversation.");
    return addressed(page, base, after);
  }

  // The text of a long value of what is at the base, a turn, a work or a
  // request, or the rest of it from a byte on.
  body(
    base: string,
    ref: Body,
    start = 0,
    signal?: AbortSignal,
  ): Promise<string> {
    return this.#file(async () => {
      const response = await this.#ask(bodyPath(base, ref), {
        signal,
        headers: start > 0 ? { Range: `bytes=${start}-` } : undefined,
      });
      const range = `bytes ${start}-${ref.end - 1}/${ref.end}`;
      if (
        start > 0
          ? response.status !== 206 ||
            response.headers.get("content-range") !== range
          : response.status !== 200
      )
        throw new Error("Unexpected range of the value.");
      const bytes = await response.arrayBuffer();
      if (bytes.byteLength !== ref.end - start)
        throw new Error("The whole value could not be read.");
      return new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(
        bytes,
      );
    });
  }

  // The commands and subagents that go on in the session, and its open
  // requests.
  work(session: string, signal?: AbortSignal): Promise<SessionWork> {
    return this.#get(
      `/v1/sessions/${encodeURIComponent(session)}/work`,
      signal,
    );
  }

  // Those that have ended, the last first, or those that ended before the
  // one with the ID.
  endedWork(
    session: string,
    before?: string,
    signal?: AbortSignal,
  ): Promise<SessionWork> {
    const query = new URLSearchParams({
      ended: "true",
      limit: String(pageSize.work),
    });
    if (before) query.set("before", before);
    return this.#get(
      `/v1/sessions/${encodeURIComponent(session)}/work?${query}`,
      signal,
    );
  }

  // The last events of the work, those before a position, or the first after
  // one.
  workEvents(
    session: string,
    work: string,
    from: { before?: number; after?: number } = {},
    signal?: AbortSignal,
  ): Promise<WorkEvents> {
    const query = new URLSearchParams();
    if (from.before !== undefined) query.set("before", String(from.before));
    if (from.after !== undefined) query.set("after", String(from.after));
    return this.#get(
      `${workOf(session, work)}/events${query.size ? "?" + query : ""}`,
      signal,
    );
  }

  // Asks the harness to stop the work alone. The work has ended only once
  // the session's stream tells so.
  cancelWork(session: string, work: string): Promise<Work> {
    return this.#send("POST", `${workOf(session, work)}/cancel`);
  }

  // Answers a request that no turn waits for with one of its options.
  answerApproval(
    session: string,
    approval: string,
    option: string,
  ): Promise<WorkApproval> {
    return this.#send("POST", approvalPath(session, approval), {
      body: { option_id: option },
    });
  }

  // The responses that the agent began by itself after the turn, before the
  // one with the ID, and whether there are earlier ones.
  followUps(
    session: string,
    turn: string,
    before: string,
  ): Promise<{ follow_ups: Work[]; earlier?: boolean }> {
    return this.#get(
      `/v1/sessions/${encodeURIComponent(session)}/turns/${encodeURIComponent(turn)}/follow-ups?${new URLSearchParams({ before })}`,
    );
  }

  // Gives the session the title, which must not be blank.
  retitle(id: string, title: string): Promise<Session> {
    return this.#send("PUT", `/v1/sessions/${encodeURIComponent(id)}`, {
      body: { title },
    });
  }

  // Ends the session, which deletes its sandbox. The API refuses while a
  // turn of the session has not ended.
  end(id: string): Promise<Session> {
    return this.#send("DELETE", `/v1/sessions/${encodeURIComponent(id)}`);
  }

  // Deletes what the server keeps of a session that has ended: the session,
  // its turns and the files of its messages. It cannot be read again.
  deleteRecord(id: string): Promise<void> {
    return this.#send(
      "DELETE",
      `/v1/sessions/${encodeURIComponent(id)}/record`,
    );
  }

  // Turns an MCP server of the agent's space on or off for the session's
  // next turns, and resolves with the session.
  serve(session: string, server: string, enabled: boolean): Promise<Session> {
    return this.#send(
      "PUT",
      `/v1/sessions/${encodeURIComponent(session)}/mcp-servers/${encodeURIComponent(server)}`,
      { body: { enabled } },
    );
  }

  // Gives the session's next turns its agent's MCP servers again, and
  // resolves with the session.
  serveAgents(session: string): Promise<Session> {
    return this.#send(
      "DELETE",
      `/v1/sessions/${encodeURIComponent(session)}/mcp-servers`,
    );
  }

  // Keeps the file for a message to the agent to name. The API refuses a
  // file that is larger than the installation allows. While it has too much
  // to do, or the person has sent it a lot at once, the file goes again.
  async upload(
    agent: string,
    file: File,
    signal?: AbortSignal,
  ): Promise<Uploaded> {
    const query = new URLSearchParams({ name: file.name });
    for (let pause = 1000; ; pause = Math.min(2 * pause, 15_000)) {
      signal?.throwIfAborted();
      try {
        const response = await this.#ask(
          `/v1/agents/${encodeURIComponent(agent)}/files?${query}`,
          {
            method: "POST",
            headers: {
              accept: "application/json",
              "content-type": file.type || "application/octet-stream",
            },
            body: file,
            signal,
          },
        );
        return (await response.json()) as Uploaded;
      } catch (error) {
        const later =
          error instanceof ApiError &&
          ["request_busy", "storage_rate"].includes(error.code);
        if (!later) throw error;
      }
      await new Promise((resolve) => setTimeout(resolve, pause));
    }
  }

  // The bytes of a file that a message or an event names by the URL, or with
  // first as many of them from its beginning, or from its end if that is
  // negative. They are read at the API's address here, whichever address the
  // URL has for it.
  read(url: string, first?: number, signal?: AbortSignal): Promise<Read> {
    const { pathname, search } = new URL(url, "http://api.invalid");
    return this.#file(() => this.#bytes(pathname + search, first, signal));
  }

  // A page of the directory at the path of the session's workspace, or of
  // the workspace itself: the entries after the one that after names, the
  // next of the page before. The request wakes a sandbox that sleeps, as
  // every request about a workspace does.
  entries(
    session: string,
    path: string,
    after?: string,
    signal?: AbortSignal,
  ): Promise<Listed> {
    const query = new URLSearchParams({ limit: String(pageSize.entries) });
    if (path) query.set("path", path);
    if (after) query.set("after", after);
    return this.#get(`${workspaceOf(session)}?${query}`, signal);
  }

  // The entries of the session's workspace whose names have the text,
  // each with its path, and whether there are more.
  found(
    session: string,
    text: string,
    signal?: AbortSignal,
  ): Promise<{ entries: Entry[]; truncated: boolean }> {
    const query = new URLSearchParams({ query: text });
    return this.#get(`${workspaceOf(session)}/search?${query}`, signal);
  }

  // The bytes of the file at the path of the session's workspace, or with
  // first as many of them from its beginning, and the version of the file.
  file(
    session: string,
    path: string,
    first?: number,
    signal?: AbortSignal,
  ): Promise<Read & { version?: string }> {
    const query = new URLSearchParams({ path });
    return this.#patiently(() =>
      this.#bytes(`${workspaceOf(session)}/content?${query}`, first, signal),
    );
  }

  // Writes the bytes to the file at the path of the session's workspace,
  // with the directories above it that are missing, and returns its entry.
  // The API refuses a write whose file is not as unless requires.
  async write(
    session: string,
    path: string,
    bytes: Blob,
    unless: Unless = {},
    signal?: AbortSignal,
  ): Promise<Entry> {
    const query = new URLSearchParams({ path });
    const response = await this.#ask(
      `${workspaceOf(session)}/content?${query}`,
      {
        method: "PUT",
        headers: {
          accept: "application/json",
          "content-type": "application/octet-stream",
          ...(unless.version && { "if-match": `"${unless.version}"` }),
          ...(unless.absent && { "if-none-match": "*" }),
        },
        body: bytes,
        signal,
      },
    );
    return (await response.json()) as Entry;
  }

  // Makes the directory at the path of the session's workspace, with those
  // above it that are missing.
  makeDirectory(session: string, path: string): Promise<Entry> {
    const query = new URLSearchParams({ path });
    return this.#send("PUT", `${workspaceOf(session)}/directory?${query}`);
  }

  // Moves the file or the directory of the session's workspace to another
  // path of it, where nothing is.
  move(session: string, from: string, to: string): Promise<Entry> {
    return this.#send("POST", `${workspaceOf(session)}/move`, {
      body: { from, to },
    });
  }

  // Deletes the file at the path of the session's workspace, or the
  // directory with all that it holds.
  remove(session: string, path: string): Promise<void> {
    const query = new URLSearchParams({ path });
    return this.#send("DELETE", `${workspaceOf(session)}?${query}`);
  }

  // The directory at the path of the session's workspace, or the workspace
  // itself, as a ZIP file.
  async archive(
    session: string,
    path: string,
    signal?: AbortSignal,
  ): Promise<Blob> {
    const query = new URLSearchParams(path ? { path } : {});
    const response = await this.#ask(
      `${workspaceOf(session)}/archive?${query}`,
      {
        signal,
      },
    );
    return response.blob();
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
        if (type === "session") yield { type, session: told as Session };
        else if (type === "deleted") {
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

  // Opens the stream of the session's events, and resolves once it is
  // open, with the events as the server tells them until the stream ends.
  // after is the ID of the last event that a stream before told, from
  // which this one goes on: without it, the stream tells what happens
  // from now.
  async sessionEvents(
    session: string,
    after: string | undefined,
    signal: AbortSignal,
  ): Promise<AsyncGenerator<SessionEvent>> {
    const response = await this.#ask(
      `/v1/sessions/${encodeURIComponent(session)}/events`,
      {
        headers: {
          accept: "text/event-stream",
          ...(after && { "last-event-id": after }),
        },
        signal,
      },
    );
    return (async function* (): AsyncGenerator<SessionEvent> {
      for await (const { event: type, id, data } of events(response)) {
        const told = JSON.parse(data) as object;
        if (type === "session") yield { type, session: told as Session };
        else if (type === "context") {
          yield { type, id, context: told as Context };
        } else if (type === "title") {
          yield { type, id, title: (told as { title: string }).title };
        } else if (type === "resources") {
          yield { type, id, resources: told as Resources };
        } else if (type === "background") {
          yield { type, id, background: told as SessionWork };
        } else if (type === "work") {
          yield { type, id, work: told as Work };
        } else if (type === "approval") {
          yield { type, id, approval: told as WorkApproval };
        } else if (type === "output") {
          yield { type, id };
        } else if (type === "sandbox") {
          yield {
            type,
            id,
            ...(told as Pick<
              SessionEvent & { type: "sandbox" },
              "task" | "state"
            >),
          };
        } else if (type === undefined || type === "task") {
          yield {
            type: "task",
            id,
            ...(told as Pick<
              SessionEvent & { type: "task" },
              "task" | "seq" | "sender"
            >),
          };
        }
      }
    })();
  }

  // Reads, and again after each of the pauses, in milliseconds, if the API has
  // no room, as when many windows read at once. Nobody else tries a read again
  // for that.
  async #patiently<T>(
    read: () => Promise<T>,
    pauses = [1000, 2000, 4000],
  ): Promise<T> {
    for (const pause of pauses) {
      try {
        return await read();
      } catch (error) {
        if (!(error instanceof ApiError && error.status === 429)) throw error;
      }
      await new Promise((resolve) => setTimeout(resolve, pause));
    }
    return read();
  }

  // Reads a file of a conversation when few enough others are read. Those that
  // other windows read are over soon.
  #file<T>(read: () => Promise<T>): Promise<T> {
    return this.#few(() => this.#patiently(read, [200, 400, 800, 1600]));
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

  // The bytes at the path, or with first as many of them from the
  // beginning, how large all of them are unless the answer did not show
  // it, and the version that the answer names.
  async #bytes(
    path: string,
    first?: number,
    signal?: AbortSignal,
  ): Promise<Read & { version?: string }> {
    const send = this.#fetch;
    const response = await send(this.#base + path, {
      ...(first !== undefined && {
        headers: { range: `bytes=${first < 0 ? first : `0-${first - 1}`}` },
      }),
      signal,
    });
    // What has nothing in it has no first bytes.
    if (response.status === 416) return { bytes: new Blob([]), size: 0 };
    if (!response.ok) throw await refusal(response);
    const bytes = await response.blob();
    const version = response.headers.get("etag")?.replace(/^"|"$/g, "");
    if (response.status !== 206) return { bytes, size: bytes.size, version };
    const whole = /\/(\d+)$/.exec(response.headers.get("content-range") ?? "");
    return { bytes, size: whole ? Number(whole[1]) : undefined, version };
  }

  async #get<T>(path: string, signal?: AbortSignal): Promise<T> {
    return (await this.#read<T>(path, signal)).value;
  }

  // Reads what is at the path, with the version that the answer names.
  #read<T>(path: string, signal?: AbortSignal): Promise<Versioned<T>> {
    return this.#patiently(async () => {
      const response = await this.#ask(path, {
        headers: { accept: "application/json" },
        signal,
      });
      return {
        value: (await response.json()) as T,
        version: response.headers.get("etag") ?? undefined,
      };
    });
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

// The path of the requests about the session's workspace.
function workspaceOf(session: string): string {
  return `/v1/sessions/${encodeURIComponent(session)}/workspace`;
}

// The path of a turn of the session, and of an open request of its work, where
// their long values are.
export function turnPath(session: string, turn: string): string {
  return `/v1/sessions/${encodeURIComponent(session)}/turns/${encodeURIComponent(turn)}`;
}
export function approvalPath(session: string, approval: string): string {
  return `/v1/sessions/${encodeURIComponent(session)}/approvals/${encodeURIComponent(approval)}`;
}

// The path of the requests about a work of the session.
export function workOf(session: string, work: string): string {
  return `/v1/sessions/${encodeURIComponent(session)}/work/${encodeURIComponent(work)}`;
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
export async function* events(response: Response) {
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
    await reader.cancel().catch(() => {});
    reader.releaseLock();
  }
}
