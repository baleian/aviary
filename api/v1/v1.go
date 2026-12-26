// Package v1 defines the requests and responses of the Supervisor's API
// under /v1, as JSON. A resource has one type for both: a request that
// creates or replaces a resource ignores the fields that only the Supervisor
// sets, such as the ID and the times.
//
// The API keys of model providers and the values of headers are only ever
// sent to the Supervisor. Its responses name the headers without their
// values, and say whether a provider has a key.
package v1

import (
	"encoding/json"
	"strconv"
	"time"
)

// Error is the body of a response that refuses a request.
type Error struct {
	// Code names the refusal for programs, such as "not_found".
	Code string `json:"code"`
	// Message describes it for people.
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Message }

// ETag returns the entity tag of a provider, an MCP server or an agent that
// was last updated at updated, its UpdatedAt. A GET request of one of them
// gets it in the ETag header, and a PUT request that sends it in If-Match
// replaces the resource only if it has not been replaced since.
func ETag(updated time.Time) string {
	return `"` + strconv.FormatInt(updated.UnixMicro(), 10) + `"`
}

// Harness is a harness that agents can use.
type Harness struct {
	Name string `json:"name"`
}

// Harnesses is the response that lists the harnesses.
type Harnesses struct {
	Harnesses []Harness `json:"harnesses"`
}

// Me is who calls the API, as GET /v1/me tells it.
type Me struct {
	// Kind is "person" for a person or a service with a token of one of the
	// installation's identity providers, and "anyone" where callers do not
	// sign in.
	Kind string `json:"kind"`
	// Issuer and Subject name a caller with a token: its identity provider,
	// and the caller's ID there. Name is the caller's name, from the claim
	// that the installation names, if the token has it.
	Issuer  string `json:"issuer,omitempty"`
	Subject string `json:"subject,omitempty"`
	Name    string `json:"name,omitempty"`
	// Admin is true for administrators and where callers do not sign in.
	Admin bool `json:"admin"`
	// Roles are the caller's roles in spaces, by the spaces' names: "editor"
	// or "member". A space in which the caller has none is not named.
	Roles map[string]string `json:"roles,omitempty"`
	// Working is true while the caller has a turn that has not ended, queued
	// ones included, or background work.
	Working bool `json:"working,omitempty"`
}

// Auth is how callers sign in, as GET /v1/auth tells it to anyone.
type Auth struct {
	// Issuers are the URLs of the identity providers whose tokens the API
	// takes. There are none where callers do not sign in.
	Issuers []string `json:"issuers"`
	// CLI is the client of one of the issuers with which command-line tools
	// sign people in, if the installation names one.
	CLI *AuthClient `json:"cli,omitempty"`
}

// AuthClient is a public client of an identity provider: the issuer, the
// client's ID there, and the scopes that it asks for.
type AuthClient struct {
	Issuer   string   `json:"issuer"`
	ClientID string   `json:"client_id"`
	Scopes   []string `json:"scopes,omitempty"`
}

// Space holds agents, model providers and MCP servers, and the sessions of
// its agents. The installation declares its spaces.
type Space struct {
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	// Role is the caller's role in the space where callers sign in: "editor"
	// or "member", or empty for an administrator without one.
	Role string `json:"role,omitempty"`
	// SecretProvider is the secret store that the space declares, if it
	// declares one, whose keys the values of its model providers and MCP
	// servers can name.
	SecretProvider *SecretProvider `json:"secret_provider,omitempty"`
}

// SecretProvider is a space's secret store, as the space declares it.
type SecretProvider struct {
	// Vault is a secret of a Vault or OpenBao server, whose keys hold the
	// values.
	Vault *VaultSecret `json:"vault,omitempty"`
}

// VaultSecret is a secret of a Vault or OpenBao server's KV version 2
// secrets engine.
type VaultSecret struct {
	Address string `json:"address"`
	// Mount is the mount path of the secrets engine, and Path the path of
	// the secret below it.
	Mount string `json:"mount"`
	Path  string `json:"path"`
}

// SecretStoreCheck is the response that tells what the Supervisor found as it
// read a space's secret store, as the turns' requests would: whether it read
// the store, and which of the keys that the values of the space's model
// providers and MCP servers name the store has. It has no values.
type SecretStoreCheck struct {
	Reached bool `json:"reached"`
	// Reason says why the store was not read.
	Reason string `json:"reason,omitempty"`
	// Keys are the keys that the values name, sorted, each with whether the
	// store has it: none has if the store was not read.
	Keys []SecretKey `json:"keys"`
}

// SecretKey is a key of a space's secret store, and whether the store has a
// value under it.
type SecretKey struct {
	Key     string `json:"key"`
	Present bool   `json:"present"`
}

// Spaces is the response that lists the spaces, in the order of their names.
type Spaces struct {
	Spaces []Space `json:"spaces"`
}

// Header is a header of the requests to a model provider or an MCP server.
type Header struct {
	// Name is the header's name, which is kept in lowercase.
	Name string `json:"name"`
	Credential
}

// Credential is a value that the egress gateway puts into the requests to
// an endpoint, such as a header's: in plain text in Value, which responses
// show, or in Secret, which they do not. Sandboxes get neither.
type Credential struct {
	Value  string  `json:"value,omitempty"`
	Secret *Secret `json:"secret,omitempty"`
}

// Secret is a value that responses do not show. A request gives it in Value,
// and the installation stores it encrypted. A response has Stored in its
// place, which a request that replaces the resource gives back to keep the
// value, while the resource's URL stays the same. Or Key names the value by
// its key in the secret store of the resource's space, which responses show.
type Secret struct {
	Value  string `json:"value,omitempty"`
	Stored bool   `json:"stored,omitempty"`
	Key    string `json:"key,omitempty"`
}

// Provider is a model provider: a model endpoint and what the requests to it
// carry. Sandboxes never get its key or the values of its headers: the
// egress gateway puts them into the requests to the provider.
type Provider struct {
	ID string `json:"id"`
	// Space is the name of the space that the provider is in. A request that
	// creates the provider names it. One that replaces the provider may leave
	// it out, and cannot change it.
	Space string `json:"space"`
	Name  string `json:"name"`
	// URL is the base URL of the model endpoint.
	URL string `json:"url"`
	// Headers are the headers that every request to the endpoint carries
	// besides its key.
	Headers []Header `json:"headers,omitempty"`
	// APIKey is the endpoint's key, if it takes one. Every request to the
	// endpoint carries it as a bearer token.
	APIKey *Credential `json:"api_key,omitempty"`
	// Auth is AuthUserToken for a provider whose requests carry the token of
	// the turn's sender as a bearer token, in place of a key. It is empty for
	// one that has a key or none.
	Auth      string    `json:"auth,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Providers is the response that lists the providers.
type Providers struct {
	Providers []Provider `json:"providers"`
}

// AuthUserToken authorizes the requests to an endpoint with the token of the
// turn's sender, where callers sign in.
const AuthUserToken = "user_token"

// Transports of MCP servers.
const (
	// TransportHTTP is a server at a URL, over Streamable HTTP.
	TransportHTTP = "http"
	// TransportStdio is a command that the harness runs in the sandbox.
	TransportStdio = "stdio"
)

// Check is the response that tells what the Supervisor found as it asked a
// model provider for its models, or an MCP server for its tools, as the
// turns' requests would: whether the endpoint answered, whatever it answered,
// and what it listed.
type Check struct {
	Reached bool `json:"reached"`
	// Status is the HTTP status of the endpoint's answer, if it answered.
	Status int `json:"status,omitempty"`
	// Reason says why the endpoint was not reached, or why it listed nothing,
	// and Message what the endpoint said as it refused, if it said anything.
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
	// Models are the names of the provider's models, and Tools those of the
	// server's tools, sorted, if the endpoint listed them.
	Models []string `json:"models,omitzero"`
	Tools  []string `json:"tools,omitzero"`
}

// McpServer is an MCP server, whose tools agents can use.
type McpServer struct {
	ID string `json:"id"`
	// Space is the name of the space that the server is in, as for a
	// provider.
	Space string `json:"space"`
	Name  string `json:"name"`
	// Transport is TransportHTTP or TransportStdio.
	Transport string `json:"transport"`
	// URL and Headers are those of a server over TransportHTTP. Every
	// request to the server carries the headers, which the egress gateway
	// puts into it.
	URL     string   `json:"url,omitempty"`
	Headers []Header `json:"headers,omitempty"`
	// Auth is AuthUserToken for a server over TransportHTTP whose requests
	// carry the token of the turn's sender as a bearer token.
	Auth string `json:"auth,omitempty"`
	// Command, Args and Env are the command of a server over
	// TransportStdio, its arguments and its environment variables. They
	// reach the sandbox as they are.
	Command   string            `json:"command,omitempty"`
	Args      []string          `json:"args,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}

// McpServers is the response that lists the MCP servers.
type McpServers struct {
	McpServers []McpServer `json:"mcp_servers"`
}

// Agent is an agent: a harness with a model, instructions and tools. Clients
// talk to it over the A2A protocol at /a2a/agents/{id}.
type Agent struct {
	ID string `json:"id"`
	// Space is the name of the space that the agent is in, as for a
	// provider. The agent's provider and MCP servers are in it too.
	Space       string `json:"space"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Harness is the name of one of the installation's harnesses. It does
	// not change.
	Harness string `json:"harness"`
	// Instructions, if not empty, are given to the agent before every turn.
	Instructions string `json:"instructions,omitempty"`
	// Provider is the ID of the provider of the agent's model, and Model
	// the provider's name for the model.
	Provider string `json:"provider"`
	Model    string `json:"model"`
	// McpServers are the IDs of the MCP servers that the agent uses, and
	// McpServerNames their names, in the same order.
	McpServers     []string `json:"mcp_servers,omitempty"`
	McpServerNames []string `json:"mcp_server_names,omitempty"`
	// A2UI, if true, lets the agent draw A2UI surfaces, such as charts,
	// tables and forms, in the turns whose messages come from a client that
	// shows them.
	A2UI bool `json:"a2ui,omitempty"`
	// Examples are messages with which a person may begin, for clients to
	// offer. The agent's card has them too.
	Examples []string `json:"examples,omitempty"`
	// Look is how clients draw the agent, such as the name of a picture.
	// The API keeps it as given.
	Look string `json:"look,omitempty"`
	// OpenSessions is how many of the agent's sessions have not ended. Only
	// the list of agents and GET /v1/agents/{agent} tell it.
	OpenSessions int `json:"open_sessions,omitempty"`
	// Usage is the sum of the usage of the agent's sessions. Only GET
	// /v1/agents/{agent} tells it.
	Usage     Usage     `json:"usage,omitzero"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Agents is the response that lists the agents.
type Agents struct {
	Agents []Agent `json:"agents"`
}

// Session is a conversation with an agent, which runs in a sandbox of its
// own. It is the context of the A2A protocol with the same ID, and begins
// with the first message that is sent to the agent without a context.
type Session struct {
	ID      string `json:"id"`
	AgentID string `json:"agent_id"`
	// Title is the title that a client gave the session, and until one does,
	// the first line of the text of the message that opened it, or else the
	// name of its first file, or else its first part as JSON.
	Title     string    `json:"title"`
	CreatedAt time.Time `json:"created_at"`
	// ActiveAt is when the newest message arrived.
	ActiveAt time.Time  `json:"active_at"`
	EndedAt  *time.Time `json:"ended_at,omitempty"`
	// EndReason is "expired" for a session that ended because it was not
	// used for longer than the installation keeps sandboxes, and
	// "agent_deleted" for one whose agent was deleted.
	EndReason string `json:"end_reason,omitempty"`
	// Sandbox is the state of the session's sandbox: "awake", "asleep" or
	// "lost". It is empty if the session has none.
	Sandbox string `json:"sandbox,omitempty"`
	// ParentSession is the session whose agent opened this one over A2A,
	// and RootSession the first session of that chain, which a client
	// opened. Both are empty for a session that a client opened.
	ParentSession string `json:"parent_session,omitempty"`
	RootSession   string `json:"root_session,omitempty"`
	// Owner is the only caller who can send messages or answer requests
	// where callers sign in. Administrators can also cancel turns and end
	// or delete the session.
	Owner *Sender `json:"owner,omitempty"`
	// LastTurn is the session's newest turn.
	LastTurn *Turn `json:"last_turn,omitempty"`
	// WaitingTurnID names the turn waiting for an answer, even if a newer
	// message has been queued since it asked.
	WaitingTurnID string `json:"waiting_turn_id,omitempty"`
	// WaitingSince is when the session began to wait for an answer that a
	// turn or background work asked for. Further requests leave it
	// unchanged. It is nil unless the session waits.
	WaitingSince *time.Time `json:"waiting_since,omitempty"`
	// WaitingFor is what the session asks first. It is nil unless the session
	// waits.
	WaitingFor *WaitingFor `json:"waiting_for,omitempty"`
	// Background is what goes on in the session beside its turns, if
	// anything does.
	Background *Background `json:"background,omitempty"`
	// McpServers are the MCP servers on for the session's next turns: its
	// agent's, but those that the session turned off, and those that it
	// turned on. A session that has ended has none.
	McpServers []SessionMcpServer `json:"mcp_servers,omitempty"`
	// Usage is the sum of the token usage that the harness reported for the
	// session's turns and responses that have ended. ThoughtTokens,
	// CachedReadTokens and CachedWriteTokens are set once one reported them.
	Usage Usage `json:"usage,omitzero"`
}

// The kinds of WaitingFor.
const (
	// WaitingForApproval is leave to call a tool.
	WaitingForApproval = "approval"
	// WaitingForSurface is an answer on a surface, such as a form.
	WaitingForSurface = "surface"
)

// WaitingFor is what a session asks its owner, in short: enough to tell the
// requests of a list apart, not to answer one.
type WaitingFor struct {
	// Kind is one of the kinds of WaitingFor.
	Kind string `json:"kind"`
	// ToolKind is the kind of the tool, such as "execute" or "edit", and Title
	// what the harness calls the call, such as the command. Description is
	// what the agent says that the call is for. Each is cut to 200 characters,
	// and absent if it was not told.
	ToolKind    string `json:"tool_kind,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
}

// Background counts what goes on in a session beside its turns.
type Background struct {
	// Running is how many commands and subagents have not ended.
	Running int `json:"running,omitempty"`
	// Waiting is how many approval requests wait for the session's owner,
	// apart from those of its turns.
	Waiting int `json:"waiting,omitempty"`
	// Responding reports that the agent is writing without a message to
	// reply to.
	Responding bool `json:"responding,omitempty"`
}

// The kinds of Work.
const (
	// WorkTerminal is a command that runs in the background.
	WorkTerminal = "terminal"
	// WorkSubagent is an agent that the session's agent gave a task.
	WorkSubagent = "subagent"
	// WorkResponse is what the agent says and does without a message to
	// reply to, as after a command that it waited for ended.
	WorkResponse = "response"
)

// The states of Work.
const (
	WorkRunning = "running"
	// WorkWaiting means that a subagent waits for an answer.
	WorkWaiting = "waiting"
	WorkEnded   = "ended"
	// WorkUnknown means that the harness does not say. Once EndedAt is set,
	// the work was lost with its harness or its sandbox.
	WorkUnknown = "unknown"
)

// Work is what an agent does beside the turns of its session. It goes on
// when the turn that started it ends.
type Work struct {
	ID string `json:"id"`
	// Kind is one of the kinds of work.
	Kind string `json:"kind"`
	// Title is the command, or the harness's title for a subagent, and
	// Description what else it says of a subagent. Both are cut short.
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	// State is one of the states of work.
	State string `json:"state"`
	// StopReason is why the harness says that a subagent or a response
	// ended, such as "end_turn" or "cancelled". It is "out_of_memory" for any
	// work that was lost because the sandbox ran out of memory.
	StopReason string `json:"stop_reason,omitempty"`
	// TurnID and TurnSeq are the turn that started the work, if it is known,
	// or for a response the turn that it follows.
	TurnID  string `json:"turn_id,omitempty"`
	TurnSeq int    `json:"turn_seq,omitempty"`
	// SubagentID is the harness's ID for a subagent, which its events name.
	SubagentID string `json:"subagent_id,omitempty"`
	// TerminalID is the harness's ID for a command, which the content of the
	// tool call that ran it names.
	TerminalID string     `json:"terminal_id,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	EndedAt    *time.Time `json:"ended_at,omitempty"`
	// Cancellable reports whether the harness can stop this work alone.
	Cancellable bool `json:"cancellable,omitempty"`
	// OutputTruncated reports that later output of a command was not kept,
	// since the work of its turn had printed too much.
	OutputTruncated bool `json:"output_truncated,omitempty"`
	// Continues reports that a response goes on with the turn that it follows:
	// that turn, or a response to it, started the work that ended right before.
	Continues bool `json:"continues,omitempty"`
	// Usage is what a response took, once it has ended, if the harness
	// reported it.
	Usage *Usage `json:"usage,omitempty"`
	// Cancel is the last request to stop the work.
	Cancel *WorkCancel `json:"cancel,omitempty"`
	// Events are the last events of a response, in the list of a session's
	// turns. It is not set if the list has no room for them.
	Events *WorkEvents `json:"events,omitempty"`
}

// WorkCancel is a request to stop work. The work has ended only once its
// EndedAt is set, and can end by itself before the harness stops it.
type WorkCancel struct {
	At time.Time `json:"at"`
	// By is who asked, where callers sign in.
	By *Sender `json:"by,omitempty"`
	// ConfirmBy is until when the harness has to end the work. The work can
	// be cancelled again after that.
	ConfirmBy time.Time `json:"confirm_by"`
}

// WorkApproval is an approval request that comes outside of a turn. Only the
// session's owner can answer it.
type WorkApproval struct {
	ID string `json:"id"`
	// WorkID is the work that asks, if the harness says.
	WorkID  string    `json:"work_id,omitempty"`
	AskedAt time.Time `json:"asked_at"`
	// ToolCall and Options are those of an approval.requested event. Bodies
	// have what the tool call is given without.
	ToolCall json.RawMessage `json:"tool_call"`
	Options  json.RawMessage `json:"options"`
	Bodies   []Body          `json:"bodies,omitempty"`
	// OptionID is the owner's answer. The harness has until ConfirmBy to
	// take it. The same answer can be sent again after that.
	OptionID   string     `json:"option_id,omitempty"`
	AnsweredAt *time.Time `json:"answered_at,omitempty"`
	ConfirmBy  *time.Time `json:"confirm_by,omitempty"`
	// Outcome is set once the request is closed: "selected" for one that was
	// answered, "cancelled" for one that the harness withdrew or whose work
	// was stopped, or "unknown" for one that was lost with its harness or its
	// sandbox.
	Outcome string `json:"outcome,omitempty"`
}

// ApprovalAnswer is the body of POST
// /v1/sessions/{session}/approvals/{approval}: one of the request's options.
type ApprovalAnswer struct {
	OptionID string `json:"option_id"`
}

// SessionWork is the response that lists the commands and subagents of a
// session, and the data of a background event.
type SessionWork struct {
	// Work goes on, oldest first, or has ended, last first.
	Work []Work `json:"work"`
	// Total is how many have ended. Only the list of those has it.
	Total int `json:"total,omitempty"`
	// Approvals are the open requests, oldest first.
	Approvals []WorkApproval `json:"approvals"`
	// Tracked reports whether the harness tells of the work that it runs in
	// the background. It is not set before the session's first turn starts.
	Tracked *bool `json:"tracked,omitempty"`
	// Response is the response that the agent is writing or, if it writes
	// none, the last one after the newest turn that started. Only a background
	// event has it.
	Response *Work `json:"response,omitempty"`
}

// WorkEvent is an event of work, as the activity extension of A2A describes
// those of a turn.
type WorkEvent struct {
	Seq  int64     `json:"seq"`
	Type string    `json:"type"`
	At   time.Time `json:"at"`
	// Data is what happened. Bodies have what it is given without.
	Data   json.RawMessage `json:"data"`
	Bodies []Body          `json:"bodies,omitempty"`
}

// WorkEvents is the response that lists events of work, in order.
type WorkEvents struct {
	Events []WorkEvent `json:"events"`
	// First and Last are the positions that the list covers. Read on with
	// after=Last, or back with before=First.
	First int64 `json:"first,omitempty"`
	Last  int64 `json:"last,omitempty"`
	// More reports whether more events follow in the direction of the list.
	More bool `json:"more,omitempty"`
}

// SessionMcpServer is an MCP server on for a session's next turns: its ID,
// and its name.
type SessionMcpServer struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// WorkspaceEntry is an entry of a session's workspace: a file, a directory,
// or something else that its sandbox has there.
type WorkspaceEntry struct {
	Name string `json:"name"`
	// Type is "file", "directory", "other", or "symlink" for a link whose
	// target is missing or outside the workspace. Another link has the type
	// of its target.
	Type string `json:"type"`
	// Size is the size of a file, in bytes.
	Size       *int64    `json:"size,omitempty"`
	ModifiedAt time.Time `json:"modified_at"`
	// Version is set for a file, and changes when the file does. A request
	// that writes the file names it in If-Match to replace only the file
	// that was read.
	Version string `json:"version,omitempty"`
	// Target is the path that a link names.
	Target string `json:"target,omitempty"`
	// Path is the entry's path in the workspace, in the answer to a search.
	Path string `json:"path,omitempty"`
}

// WorkspaceListing is the response that lists a directory of a session's
// workspace: its directories first, and each kind by name. Next is set if the
// directory has more entries, which a request with it as after lists.
type WorkspaceListing struct {
	Entries []WorkspaceEntry `json:"entries"`
	Next    string           `json:"next,omitempty"`
}

// WorkspaceFound is the response to a search of a session's workspace.
// Truncated tells that the workspace has, or may have, more such entries.
type WorkspaceFound struct {
	Entries   []WorkspaceEntry `json:"entries"`
	Truncated bool             `json:"truncated"`
}

// WorkspaceMove is the body of POST /v1/sessions/{session}/workspace/move:
// the path of a file or a directory of the workspace, and the path that it
// is to have.
type WorkspaceMove struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Deleted is the data of a deleted event of GET /v1/spaces/{space}/events:
// the kind of what is gone, "space", "agent", "provider", "mcp_server" or
// "session", and its ID.
type Deleted struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// McpServerSwitch is the body of PUT
// /v1/sessions/{session}/mcp-servers/{server}: whether the server is on for
// the session's next turns.
type McpServerSwitch struct {
	Enabled *bool `json:"enabled"`
}

// ContextWindow is how full the context of a session's harness is: Used
// tokens of a window of Size, or 0 if the size is not known. It is the data
// of a context event of GET /v1/sessions/{session}/events.
type ContextWindow struct {
	Used uint64 `json:"used"`
	Size uint64 `json:"size,omitempty"`
}

// TitleEvent is the title that a session's harness gives the conversation.
// The session does not take it: a client that wants it gives it to the
// session. It is the data of a title event of GET
// /v1/sessions/{session}/events.
type TitleEvent struct {
	Title string `json:"title"`
}

// Resources is how much of the CPU and memory of a session's sandbox is in
// use, of what the sandbox has, as the sandbox tells it while a turn runs:
// CPUs, of which 0.5 is half of one, and bytes of memory. It is the data of
// a resources event of GET /v1/sessions/{session}/events.
type Resources struct {
	CPU struct {
		Used  float64 `json:"used"`
		Limit float64 `json:"limit"`
	} `json:"cpu"`
	Memory struct {
		Used  uint64 `json:"used"`
		Limit uint64 `json:"limit"`
	} `json:"memory"`
}

// SandboxEvent is the data of a sandbox event of GET
// /v1/sessions/{session}/events: how a session's sandbox is readied for a
// turn.
type SandboxEvent struct {
	// Task is the ID of the turn's task.
	Task string `json:"task"`
	// State is "starting" as a new sandbox starts for the turn, or "waking"
	// as the sandbox wakes from its snapshot; then "ready" once the turn's
	// harness is ready for the message, or "ended" if the turn ends before.
	State string `json:"state"`
}

// SessionEvent is an event of a session, as GET
// /v1/sessions/{session}/events tells it: that a turn of the session was
// queued.
type SessionEvent struct {
	// Task is the ID of the turn's task.
	Task string `json:"task"`
	// Seq is the turn's number in its session, in whose order the turns
	// run.
	Seq int `json:"seq"`
	// Sender is who sent the turn's message, where callers sign in.
	Sender *Sender `json:"sender,omitempty"`
}

// Sender is the person or service that sent a turn's message, that owns a
// session, or that cancelled a turn: the issuer of its token, its subject
// there, and its name if the token has one.
type Sender struct {
	Issuer  string `json:"issuer"`
	Subject string `json:"subject"`
	Name    string `json:"name,omitempty"`
}

// Sessions is the response that lists sessions, newest first: the latest
// active first with order=active, and the longest waiting first with
// order=waiting.
type Sessions struct {
	Sessions []Session `json:"sessions"`
}

// Calls is the response that lists the calls of a session, newest first.
type Calls struct {
	Calls []Call `json:"calls"`
}

// Call is a message that the agent of a session sent to an agent over A2A.
type Call struct {
	// Turn is the turn that the message began, with what a session's
	// LastTurn has. Its ParentTurn is the turn from which the agent called.
	Turn Turn `json:"turn"`
	// Session is the session of Turn.
	Session Session `json:"session"`
}

// RecentSessions is a short history for each agent in a space. Each agent
// has its own limit, independent of activity in the rest of the space.
type RecentSessions struct {
	Sessions []SessionSummary `json:"sessions"`
}

type SessionSummary struct {
	ID            string    `json:"id"`
	AgentID       string    `json:"agent_id"`
	Title         string    `json:"title"`
	ActiveAt      time.Time `json:"active_at"`
	Status        string    `json:"status"`
	NeedsResponse bool      `json:"needs_response"`
}

// SessionStats describes the selected agents at one point in time. Since
// and Until bound the optional period, including Since and excluding Until.
// Buckets divide the period of the total, if asked.
type SessionStats struct {
	ObservedAt time.Time            `json:"observed_at"`
	Since      *time.Time           `json:"since,omitempty"`
	Until      *time.Time           `json:"until,omitempty"`
	Total      SessionCounts        `json:"total"`
	Buckets    []RequestBucket      `json:"buckets,omitempty"`
	Agents     []AgentSessionCounts `json:"agents"`
}

type AgentSessionCounts struct {
	AgentID string `json:"agent_id"`
	SessionCounts
}

// SessionCounts partitions open sessions by status. NeedsResponse counts
// the subset of Waiting that the caller may answer.
type SessionCounts struct {
	Open          int64          `json:"open"`
	Waiting       int64          `json:"waiting"`
	NeedsResponse int64          `json:"needs_response"`
	Running       int64          `json:"running"`
	Queued        int64          `json:"queued"`
	Failed        int64          `json:"failed"`
	Idle          int64          `json:"idle"`
	Background    int64          `json:"background"`
	LastActiveAt  *time.Time     `json:"last_active_at,omitempty"`
	Period        *SessionPeriod `json:"period,omitempty"`
}

// SessionPeriod counts sessions that ended in the interval and original
// turns received in it, with the usage reported so far for those turns and
// for the follow-ups that began in it.
type SessionPeriod struct {
	EndedSessions    int64  `json:"ended_sessions"`
	Requests         int64  `json:"requests"`
	DistinctSessions int64  `json:"distinct_sessions"`
	FailedRequests   int64  `json:"failed_requests"`
	WaitingRequests  int64  `json:"waiting_requests"`
	ReportedRequests int64  `json:"reported_requests"`
	Usage            *Usage `json:"usage,omitempty"`
}

// RequestBucket is the part of a SessionPeriod from Start until the next
// bucket starts or the period ends.
type RequestBucket struct {
	Start            time.Time `json:"start"`
	Requests         int64     `json:"requests"`
	DistinctSessions int64     `json:"distinct_sessions"`
	FailedRequests   int64     `json:"failed_requests"`
	Usage            *Usage    `json:"usage,omitempty"`
}

// Turn states.
const (
	TurnQueued    = "queued"
	TurnRunning   = "running"
	TurnCompleted = "completed"
	TurnFailed    = "failed"
	TurnCancelled = "cancelled"
	TurnExpired   = "expired"
)

// Execution describes a stop or an unsuccessful outcome. A grant permits
// the runner to act, but does not prove which external actions took effect.
const (
	ExecutionNotGranted  = "not_granted"
	ExecutionGranted     = "granted"
	ExecutionUnknown     = "unknown"
	ExecutionStopping    = "stopping"
	ExecutionQuarantined = "quarantined"
)

// ExecutionNotice describes what is known independently of the public task state.
func ExecutionNotice(execution string) string {
	switch execution {
	case ExecutionNotGranted:
		return "The request ended before execution."
	case ExecutionGranted:
		return "The request ended after execution was authorized."
	case ExecutionUnknown:
		return "Outcome unknown. Check whether external actions took effect before sending another request."
	case ExecutionStopping:
		return "Waiting for confirmation that execution stopped."
	case ExecutionQuarantined:
		return "Session quarantined. Execution may still be running."
	}
	return ""
}

// SurfaceRequest identifies one wait on a surface, which may ask again.
type SurfaceRequest struct {
	ID      string `json:"id"`
	Request string `json:"request"`
}

// Turn is how a message to a session, and the work that the agent does in
// reply, runs. It is the task of the A2A protocol with the same ID. Only the
// list of a session's turns has Sender, Message, Items, FollowUps, Incomplete
// and what the agent forgot.
type Turn struct {
	ID string `json:"id"`
	// Seq is the turn's number in its session, from 1.
	Seq int `json:"seq"`
	// State is one of the turn states.
	State     string `json:"state"`
	Execution string `json:"execution,omitempty"`
	// Waiting reports whether the turn waits for a person's answer to an
	// approval request of its harness, or on a surface.
	Waiting bool `json:"waiting,omitempty"`
	// Surfaces are the surfaces on which calls of the turn wait for a
	// person's answer, by ID, until the turn ends. Only the list of a
	// session's turns has them.
	Surfaces        []string         `json:"surfaces,omitempty"`
	SurfaceRequests []SurfaceRequest `json:"surface_requests,omitempty"`
	CreatedAt       time.Time        `json:"created_at"`
	// StartedAt is when the harness was ready for the message.
	StartedAt *time.Time `json:"started_at,omitempty"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
	// StopReason is why the harness ended a completed turn, such as
	// "end_turn".
	StopReason string `json:"stop_reason,omitempty"`
	// Failure explains a failure or the decision to stop a turn.
	Failure *Failure `json:"failure,omitempty"`
	// Usage is the token usage that the harness reported.
	Usage *Usage `json:"usage,omitempty"`
	// ParentTurn is the turn whose agent sent the message over A2A. It is
	// empty for a message that a client sent.
	ParentTurn string `json:"parent_turn,omitempty"`
	// ParentSession is the session of ParentTurn, unless it was deleted.
	// Only the list of a session's turns has it.
	ParentSession string `json:"parent_session,omitempty"`
	// Sender is who sent the turn's message, where callers sign in.
	Sender *Sender `json:"sender,omitempty"`
	// CancelledBy is who cancelled a cancelled turn, where callers sign in.
	// A turn that was cancelled at no one's request, as when its space was
	// deleted, has none.
	CancelledBy *Sender `json:"cancelled_by,omitempty"`
	// Message is the A2A message that began the turn, as its sender sent it,
	// if it is kept.
	Message json.RawMessage `json:"message,omitempty"`
	// Items are what the agent said and did in the turn, in the order in
	// which each began: what the turn's events amount to, as the activity
	// extension of A2A describes them.
	Items    []json.RawMessage `json:"items,omitempty"`
	Sources  []Excerpt         `json:"sources,omitempty"`
	Excerpts []Excerpt         `json:"excerpts,omitempty"`
	// Continue after NextItem at the same Revision while NextItem is set.
	NextItem        int    `json:"next_item,omitempty"`
	Revision        *int64 `json:"revision,omitempty"`
	WaitingItem     int    `json:"waiting_item,omitempty"`
	LastMessageItem int    `json:"last_message_item,omitempty"`
	// FollowUps are the last responses that the agent began by itself after
	// the turn, in order. EarlierFollowUps reports whether there are more.
	FollowUps        []Work `json:"follow_ups,omitempty"`
	EarlierFollowUps bool   `json:"earlier_follow_ups,omitempty"`
	// Incomplete reports a gap in the saved history. Items can be partial.
	Incomplete bool `json:"incomplete,omitempty"`
	// ForgottenAt is when the Supervisor learned that the agent no longer
	// remembers the turn, as after the session's sandbox went back to an
	// earlier snapshot. ForgottenAfter is the turn's approval request up to
	// which the agent remembers it, if it remembers a part.
	ForgottenAt    *time.Time `json:"forgotten_at,omitempty"`
	ForgottenAfter string     `json:"forgotten_after,omitempty"`
}

// What a queued turn waits for.
const (
	// WaitsForTurn is an earlier turn of its session, which has not ended.
	WaitsForTurn = "turn"
	// WaitsForSender is a place of its sender's: their sessions that are at
	// work use as many as one sender may.
	WaitsForSender = "sender"
	// WaitsForWorker is a worker with room for the session's sandbox.
	WaitsForWorker = "worker"
)

// Queued is why a turn is still in the queue.
type Queued struct {
	// WaitsFor is empty for a turn that is no longer queued.
	WaitsFor string `json:"waits_for,omitempty"`
	// Limit is how many sessions of one sender can be at work at once, and
	// Sessions are the sender's that are, while the turn waits for one of
	// them. Only the sender is told which.
	Limit    int             `json:"limit,omitempty"`
	Sessions []ActiveSession `json:"sessions,omitempty"`
}

// What keeps a session at work.
const (
	// AtTurn is a turn that runs.
	AtTurn = "turn"
	// AtBackground is work that goes on beside the turns.
	AtBackground = "background"
	// AtWorkspace is a terminal, a command or a transfer of files that a
	// person has open.
	AtWorkspace = "workspace"
)

// ActiveSession is a session that is at work.
type ActiveSession struct {
	ID      string `json:"id"`
	AgentID string `json:"agent_id"`
	// Space is the space of the session's agent.
	Space string `json:"space"`
	Title string `json:"title"`
	// At is what keeps it at work.
	At []string `json:"at"`
}

// Turns is the response that lists the turns of a session, newest first.
type Turns struct {
	Turns []Turn `json:"turns"`
}

// FollowUps is the response that lists earlier responses that an agent began
// by itself after a turn, in order.
type FollowUps struct {
	FollowUps []Work `json:"follow_ups"`
	// Earlier reports whether there are more before them.
	Earlier bool `json:"earlier,omitempty"`
}

// Failure is why a turn failed: one of the reasons, such as "timed_out",
// and a description.
type Failure struct {
	Reason  string `json:"reason"`
	Message string `json:"message,omitempty"`
	// Data is what the harness gave with its error, as it gave it.
	Data json.RawMessage `json:"data,omitempty"`
}

// Usage is the token usage that a harness reports for a turn, or the sum of
// that of turns. Harnesses count differently: some report the sum over the
// turn's model requests, others only the last request. TotalTokens is the
// harness's sum of all kinds, since some count the cached tokens in
// InputTokens and others apart from them.
type Usage struct {
	TotalTokens       int64  `json:"total_tokens"`
	InputTokens       int64  `json:"input_tokens"`
	OutputTokens      int64  `json:"output_tokens"`
	ThoughtTokens     *int64 `json:"thought_tokens,omitempty"`
	CachedReadTokens  *int64 `json:"cached_read_tokens,omitempty"`
	CachedWriteTokens *int64 `json:"cached_write_tokens,omitempty"`
}

// File is a file that a client uploads for a message to the agent to name by
// its URL.
type File struct {
	ID string `json:"id"`
	// URL is where the file is read, which a message's part names.
	URL       string    `json:"url"`
	Name      string    `json:"name"`
	MediaType string    `json:"media_type"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"created_at"`
}
