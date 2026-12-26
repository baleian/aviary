// Package store keeps the Supervisor's records in PostgreSQL: the model
// providers, MCP servers and agents that callers register, the sessions of
// the agents, and the turns and their records. `make sqlc` generates internal/db
// from queries.sql. items.sql and sandboxes.sql stream rows directly through pgx.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"aviary/supervisor/internal/store/internal/db"
)

var (
	ErrNotFound        = errors.New("not found")
	ErrSessionBusy     = errors.New("session has an unfinished turn")
	ErrSessionEnded    = errors.New("session has ended")
	ErrSessionOpen     = errors.New("session has not ended")
	ErrQueueFull       = errors.New("turn queue is full")
	ErrNotOwner        = errors.New("only the session owner may do this")
	ErrSenderQueueFull = errors.New("sender has too many turns queued")
	ErrTurnEnded       = errors.New("turn has ended")
	ErrAgentDeleted    = errors.New("agent is deleted")
	// ErrInUse means that a provider cannot be deleted because an agent uses
	// it.
	ErrInUse = errors.New("in use")
	// ErrNoProvider and ErrNoMcpServer mean that an agent names a provider or
	// an MCP server that does not exist.
	ErrNoProvider  = errors.New("no such provider")
	ErrNoMcpServer = errors.New("no such MCP server")
	// ErrSpaceExists means that a space that is not deleted has the name, or
	// that a space has had the atespace.
	ErrSpaceExists = errors.New("space exists")
	// ErrChanged means the caller no longer has the current version.
	ErrChanged = errors.New("changed")
)

// A dispatching turn is being prepared. A running turn may already be
// with the runner, even before the harness reports that it is ready.
const (
	TurnQueued      = "queued"
	TurnDispatching = "dispatching"
	TurnRunning     = "running"
	TurnCompleted   = "completed"
	TurnFailed      = "failed"
	TurnCancelled   = "cancelled"
	TurnExpired     = "expired"
)

// Sandbox states. An awake sandbox runs on a worker, or is being woken up.
// An asleep sandbox takes no worker: its snapshot holds the session. A lost
// sandbox is gone, although its session has not ended: the session's next
// turn gets a new one.
const (
	SandboxAwake  = "awake"
	SandboxAsleep = "asleep"
	SandboxLost   = "lost"
)

// End reasons for sessions that no caller ended.
const (
	// EndExpired is the end reason of a session that was inactive for
	// the installation's retention period.
	EndExpired = "expired"
	// EndAgentDeleted is the end reason of a session whose agent was
	// deleted.
	EndAgentDeleted = "agent_deleted"
)

// Transports of MCP servers.
const (
	// TransportHTTP is the Streamable HTTP transport, to a server at a URL.
	TransportHTTP = "http"
	// TransportStdio is a command that the harness runs in the sandbox.
	TransportStdio = "stdio"
)

// Space holds agents, model providers and MCP servers. The sessions of its
// agents have their sandboxes in its atespace.
type Space struct {
	ID   uuid.UUID
	Name string
	// Atespace holds the sandboxes of the space's sessions. It is empty for
	// the default space, whose sandboxes are in the installation's atespace.
	Atespace  string
	CreatedAt time.Time
	// DeletedAt is set if the space is deleted.
	DeletedAt *time.Time
}

// DefaultSpace is the ID of the default space.
var DefaultSpace = uuid.MustParse("00000000-0000-0000-0000-000000000001")

// Provider is a model provider: a model endpoint and what the requests to it
// carry.
type Provider struct {
	ID    uuid.UUID
	Space uuid.UUID
	Name  string
	// URL is the base URL of the model endpoint.
	URL string
	// Headers are the headers that every request to the endpoint carries
	// besides its key.
	Headers []Header
	// APIKey is zero if the endpoint takes no key.
	APIKey Credential
	// Auth is AuthFixed or AuthUserToken. A provider of AuthUserToken has no
	// key.
	Auth      string
	CreatedAt time.Time
	// UpdatedAt is when the provider was last replaced.
	UpdatedAt time.Time
}

// KeyPlace is where the provider's key is kept: a key that was sealed for it
// opens only there.
func (p Provider) KeyPlace() string {
	return "providers/" + p.ID.String() + "/api_key"
}

// HeaderPlace is where the value of the provider's header is kept.
func (p Provider) HeaderPlace(name string) string {
	return "providers/" + p.ID.String() + "/headers/" + name
}

// HeaderPlace is where the value of the server's header is kept.
func (s McpServer) HeaderPlace(name string) string {
	return "mcp_servers/" + s.ID.String() + "/headers/" + name
}

// Header is a header of the requests to an endpoint.
type Header struct {
	// Name is the header's name, in lowercase.
	Name string `json:"name"`
	Credential
}

// Credential is a value that the egress gateway puts into requests to an
// endpoint: in plain text, sealed with one of the installation's keys, which
// only the Supervisors open, or named by its key in the secret store of the
// endpoint's space.
type Credential struct {
	Plain  string `json:"value,omitempty"`
	Sealed []byte `json:"sealed,omitempty"`
	Ref    string `json:"ref,omitempty"`
}

// IsZero reports whether there is no value.
func (c Credential) IsZero() bool {
	return c.Plain == "" && len(c.Sealed) == 0 && c.Ref == ""
}

// McpServer is an MCP server, whose tools agents can use.
type McpServer struct {
	ID    uuid.UUID
	Space uuid.UUID
	Name  string
	// Transport is TransportHTTP or TransportStdio.
	Transport string
	// URL and Headers are those of a server over TransportHTTP. Every
	// request to the server carries the headers.
	URL     string
	Headers []Header
	// Command, Args and Env are the command of a server over
	// TransportStdio, its arguments and its environment variables.
	Command string
	Args    []string
	Env     map[string]string
	// Auth is AuthFixed or AuthUserToken, which only a server over
	// TransportHTTP has.
	Auth      string
	CreatedAt time.Time
	// UpdatedAt is when the server was last replaced.
	UpdatedAt time.Time
}

// How the requests to a model provider or an MCP server are authorized.
const (
	// AuthFixed authorizes them with the key and headers that are
	// registered.
	AuthFixed = "fixed"
	// AuthUserToken authorizes them with the token of the turn's sender, as
	// a bearer token.
	AuthUserToken = "user_token"
)

// authOr returns the auth, or AuthFixed if it is empty.
func authOr(auth string) string {
	if auth == "" {
		return AuthFixed
	}
	return auth
}

type Agent struct {
	ID          uuid.UUID
	Space       uuid.UUID
	Name        string
	Description string
	Harness     string
	// Instructions, if not empty, are given to the agent before every turn.
	Instructions string
	// Provider and Model are the agent's model: a provider and the
	// provider's name for the model. A deleted agent has no provider.
	Provider uuid.UUID
	Model    string
	// McpServers are the MCP servers that the agent uses, in the order of
	// the servers, and McpServerNames their names, in the same order. A
	// request to create or replace the agent gives only McpServers.
	McpServers     []uuid.UUID
	McpServerNames []string
	// A2UI reports whether the agent draws A2UI surfaces for the clients
	// that show them.
	A2UI bool
	// Look is how clients draw the agent. The store gives it no meaning.
	Look string
	// Examples are messages with which a person may begin.
	Examples  []string
	CreatedAt time.Time
	// UpdatedAt is when the agent was last replaced.
	UpdatedAt time.Time
	// DeletedAt is set if the agent is deleted: it is no longer listed and
	// gets no new sessions, and its sessions have ended.
	DeletedAt *time.Time
}

type Session struct {
	ID      uuid.UUID
	AgentID uuid.UUID
	// Title is a display title. It is empty until the session has one.
	Title     string
	CreatedAt time.Time
	// ActiveAt starts at CreatedAt and advances when a message arrives.
	ActiveAt time.Time
	EndedAt  *time.Time
	// WaitingSince is set in a list ordered by it: when the session began to
	// wait for an answer.
	WaitingSince *time.Time
	// EndReason is EndExpired or EndAgentDeleted if the session ended for
	// that reason. It is empty if a caller ended the session, or the session
	// has not ended.
	EndReason string
	// Sandbox is the name of the session's sandbox, or empty if the session
	// has none.
	Sandbox        string
	SandboxUID     string
	SandboxVersion int64
	// SandboxState is one of the sandbox states. It is empty if the session
	// has no sandbox.
	SandboxState string
	// Parent is the session from which an agent opened this one over A2A,
	// and Root the first session of that chain. Both are uuid.Nil for a
	// session that a client opened. Depth counts the agents above the
	// session: 0 for a session that a client opened.
	Parent, Root uuid.UUID
	Depth        int
	// Owner is the person or service that opened the session where callers
	// sign in. It is zero for a session opened where they do not.
	Owner Person
	// Usage is the sum of the token usage of the session's turns and
	// responses that have ended. A kind that only some harnesses report is
	// nil until one reports it.
	Usage Usage
}

// Person is a person or a service with a token of one of the installation's
// identity providers: its issuer, and its subject there. It owns sessions,
// sends their turns, and cancels them.
type Person struct {
	Issuer, Subject string
}

func storedPerson(issuer, subject *string) Person {
	if issuer == nil || subject == nil {
		return Person{}
	}
	return Person{Issuer: *issuer, Subject: *subject}
}

// IsZero reports whether the person is no one.
func (p Person) IsZero() bool {
	return p.Subject == ""
}

// TokenPlace is where the person's token is kept: a token that was sealed
// for it opens only there.
func (p Person) TokenPlace() string {
	return "tokens/" + p.Issuer + "\n" + p.Subject
}

// nullable returns the person's issuer and subject as the columns hold
// them: null for no one.
func (p Person) nullable() (*string, *string) {
	if p.IsZero() {
		return nil, nil
	}
	return &p.Issuer, &p.Subject
}

// RootID returns the first session of the session's chain: the session
// itself if a client opened it.
func (s Session) RootID() uuid.UUID {
	if s.Root == uuid.Nil {
		return s.ID
	}
	return s.Root
}

// Delegation identifies the calling turn and the original request. Both
// IDs are zero for a direct send.
type Delegation struct {
	Parent, Root uuid.UUID
}

// Turn is how a message to a session, and the work that the agent does in
// reply, runs.
type Turn struct {
	Delegation Delegation
	// ExecutionID identifies the granted reservation.
	ExecutionID uuid.UUID
	// Quarantined is true after the deadline to confirm a stop.
	Quarantined   bool
	LastOutputSeq uint64
	// RecordedSeq includes hidden events. GeneratedBytes covers the same committed prefix.
	RecordedSeq    uint64
	GeneratedBytes int64
	// OutcomeUnknown warns of possible external effects, even on cancellation.
	OutcomeUnknown bool
	ID             uuid.UUID
	SessionID      uuid.UUID
	Seq            int
	State          string
	CreatedAt      time.Time
	// StatusChangedAt tracks the visible task status, independently of the execution clock.
	StatusChangedAt time.Time
	DispatchedAt    *time.Time
	// StartedAt is when the harness was ready for the message.
	StartedAt         *time.Time
	CancelRequestedAt *time.Time
	EndedAt           *time.Time
	// WaitingSince is since when the turn waits for a person's answer, or
	// nil if it does not wait.
	WaitingSince *time.Time
	// StopReason is why the harness ended the turn, as the runner reported it.
	StopReason *string
	Failure    *Failure
	Usage      *Usage
	// Sender copies the session owner for history and queue ordering.
	Sender Person
	// CancelledBy is the person or service that first asked the turn to
	// stop, where callers sign in. It is zero if no one did.
	CancelledBy      Person
	RecordIncomplete bool
	// ForgottenAt is when the Supervisor learned that the agent no longer
	// remembers the turn, as after the session's sandbox went back to an
	// earlier snapshot. ForgottenAfter is the turn's approval request up to
	// which the agent remembers it, if it remembers a part.
	ForgottenAt    *time.Time
	ForgottenAfter *string
}

// Delegate returns the origin of a new message sent by this turn.
func (t Turn) Delegate() Delegation {
	root := t.Delegation.Root
	if root == uuid.Nil {
		root = t.ID
	}
	return Delegation{Parent: t.ID, Root: root}
}

// Failure describes why a turn failed.
type Failure struct {
	// Reason is one of the Failure constants.
	Reason string `json:"reason"`
	// Message is a human-readable description of the failure.
	Message string `json:"message,omitempty"`
	// Data is what the harness gave with its error, as it gave it.
	Data json.RawMessage `json:"data,omitempty"`
}

// Failure reasons.
const (
	// FailureHarness means that the harness could not be started or returned
	// an error, as it does when the model provider refuses a request.
	FailureHarness = "harness_error"
	// FailureStartup means that the harness was not ready for the message in
	// time, for example because the session's sandbox could not be created.
	FailureStartup = "startup_timed_out"
	// FailureResume means that the harness could not resume its session
	// because its saved conversation is missing or unreadable. The session
	// keeps its harness session, and its next turn tries again.
	FailureResume = "resume_failed"
	// FailureTimedOut means that the turn ran longer than a turn may.
	FailureTimedOut = "timed_out"
	// FailureStalled means that the turn went longer without progress than a
	// turn may.
	FailureStalled = "stalled"
	// FailureSandboxLost means that the session's sandbox was lost with the
	// agent's files, or crashed and went back to its last snapshot.
	FailureSandboxLost = "sandbox_lost"
	// FailureOutOfMemory means that the session's sandbox crashed at its
	// memory limit and went back to its last snapshot. Background work that
	// ran in it ends with the same reason.
	FailureOutOfMemory = "out_of_memory"
	// FailureSessionExpired means that the message arrived after the
	// retention period and the session's sandbox was gone.
	FailureSessionExpired = "session_expired"
	// FailureMessageLost means that the store does not have the turn's
	// message, so that the turn did not run: its sender sends it again.
	FailureMessageLost = "message_lost"
	// FailureOutputLimit means the turn exhausted its generation budget.
	FailureOutputLimit = "output_limit"
	// FailureRunner means that the runner failed in some other way.
	FailureRunner = "runner_error"
	// FailureHostNotAllowed means that the agent's model provider is at a
	// host that the installation does not let sandboxes reach.
	FailureHostNotAllowed = "host_not_allowed"
)

// FailureReasons are the failure reasons.
var FailureReasons = []string{
	FailureHarness, FailureStartup, FailureResume, FailureTimedOut, FailureStalled, FailureSandboxLost, FailureOutOfMemory,
	FailureSessionExpired, FailureMessageLost, FailureOutputLimit, FailureRunner,
}

// Usage is the token usage of a turn as reported by its harness. Harnesses
// count differently: some report the sum over the turn's model requests,
// others only the last request.
type Usage struct {
	TotalTokens       int64  `json:"total_tokens"`
	InputTokens       int64  `json:"input_tokens"`
	OutputTokens      int64  `json:"output_tokens"`
	ThoughtTokens     *int64 `json:"thought_tokens,omitempty"`
	CachedReadTokens  *int64 `json:"cached_read_tokens,omitempty"`
	CachedWriteTokens *int64 `json:"cached_write_tokens,omitempty"`
}

// Store keeps the records in a database that all Supervisors of an
// installation share. Its guarantees hold when Supervisors call it
// concurrently.
//
// Methods that read one record by ID return ErrNotFound if there is none.
// A lost commit reply leaves the caller uncertain. Read the record again
// before retrying a write.
type Store struct {
	storage StorageLimits
	pool    *pool
	queries *db.Queries
}

// Open connects to the database at address and checks that its schema suits
// this build. The Supervisor's tables are in the schema that the connection
// selects, by default the one named as its user.
func Open(ctx context.Context, address string) (*Store, error) {
	connections, err := connect(ctx, address)
	if err != nil {
		return nil, fmt.Errorf("connect to database: %w", err)
	}
	if err := checkSchema(ctx, connections); err != nil {
		connections.Close()
		return nil, err
	}
	pool := &pool{connections: connections, access: newAccess(int64(connections.Config().MaxConns))}
	return &Store{pool: pool, queries: db.New(pool)}, nil
}

func connect(ctx context.Context, address string) (*pgxpool.Pool, error) {
	config, err := pgxpool.ParseConfig(address)
	if err != nil {
		return nil, err
	}
	// PostgreSQL compiles a statement that it expects to be expensive each
	// time it runs. That can take a second, and none of ours runs so long.
	config.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		_, err := conn.Exec(ctx, "set jit = off")
		return err
	}
	return pgxpool.NewWithConfig(ctx, config)
}

func (s *Store) Close() {
	s.pool.connections.Close()
}

// violates reports whether err is a violation of the named constraint.
func violates(err error, constraint string) bool {
	var failure *pgconn.PgError
	return errors.As(err, &failure) && failure.ConstraintName == constraint
}

// seconds returns the number of seconds as a duration.
func seconds(n float64) time.Duration {
	return time.Duration(n * float64(time.Second))
}
