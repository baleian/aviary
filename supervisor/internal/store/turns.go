package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"aviary/supervisor/internal/store/internal/db"
)

// CreateSession creates a session of the agent with its first turn, queued
// under turnID, with the message that began it, and also returns how many
// turns are then queued. parent is
// the session from which an agent opens the session, or nil if a client
// opens it, and owner owns it and sends its first turn. name is the owner's
// name, which the store keeps as the owner's, or empty. files are the files
// that the message is the first to name, as CreateTurn has them. It returns
// ErrNotFound if the agent does not exist, ErrAgentDeleted if it is deleted,
// and ErrQueueFull and ErrFileTaken as CreateTurn does. A session that is
// not created leaves nothing behind.
func (s *Store) CreateSession(ctx context.Context, agentID, turnID uuid.UUID, message json.RawMessage, maxQueued int, parent *Session, owner Person, name string, files ...uuid.UUID) (Session, Turn, int, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return Session{}, Turn{}, 0, err
	}
	params := db.CreateSessionParams{ID: id, AgentID: agentID}
	params.OwnerIssuer, params.OwnerSubject = owner.nullable()
	if parent != nil {
		root := parent.RootID()
		params.ParentID, params.RootID, params.Depth = &parent.ID, &root, int32(parent.Depth+1)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Session{}, Turn{}, 0, err
	}
	defer tx.Rollback(ctx)
	queries := s.queries.WithTx(tx)
	if err := limiting(ctx, queries, maxQueued); err != nil {
		return Session{}, Turn{}, 0, err
	}
	row, err := queries.CreateSession(ctx, params)
	if errors.Is(err, pgx.ErrNoRows) {
		if _, err := s.Agent(ctx, agentID); err != nil {
			return Session{}, Turn{}, 0, err
		}
		return Session{}, Turn{}, 0, ErrAgentDeleted
	}
	if err != nil {
		return Session{}, Turn{}, 0, err
	}
	turn, queued, err := queue(ctx, queries, turnID, id, message, owner, name, maxQueued, files)
	if err != nil {
		return Session{}, Turn{}, 0, err
	}
	return sessionFrom(row), turn, queued, tx.Commit(ctx)
}

// CreateTurn queues a turn under id as the session's next, with the message
// that the sender sent, and also returns how many turns are then queued,
// including the new one. The message is JSON as the client sent it, or nil
// for a turn without one, which cannot run. name is the sender's name, which
// the store keeps as the sender's, or empty. files are the files that the
// message is the first to name, which the turn takes. The turn leaves the
// queue only after the session's turns before it have ended. It returns
// ErrNotFound if the session does not exist, ErrSessionEnded if it has
// ended, ErrQueueFull if more than maxQueued turns would be queued, and
// ErrFileTaken if another message named one of the files first. A maxQueued
// of 0 means no limit.
func (s *Store) CreateTurn(ctx context.Context, id, sessionID uuid.UUID, message json.RawMessage, sender Person, name string, maxQueued int, files ...uuid.UUID) (Turn, int, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Turn{}, 0, err
	}
	defer tx.Rollback(ctx)
	queries := s.queries.WithTx(tx)
	if err := limiting(ctx, queries, maxQueued); err != nil {
		return Turn{}, 0, err
	}
	if _, err := queries.HoldSession(ctx, sessionID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Turn{}, 0, ErrNotFound
		}
		return Turn{}, 0, err
	}
	if err := queries.LockSessionTurns(ctx, sessionID); err != nil {
		return Turn{}, 0, err
	}
	turn, queued, err := queue(ctx, queries, id, sessionID, message, sender, name, maxQueued, files)
	if err != nil {
		return Turn{}, 0, err
	}
	if err := queries.SetSessionActive(ctx, sessionID); err != nil {
		return Turn{}, 0, err
	}
	return turn, queued, tx.Commit(ctx)
}

// limiting accepts messages one at a time across Supervisors until the
// transaction ends, so that the queue limit holds.
func limiting(ctx context.Context, queries *db.Queries, maxQueued int) error {
	if maxQueued == 0 {
		return nil
	}
	return queries.LockQueue(ctx)
}

// queue adds the turn with its message to the session in the transaction of
// queries, gives it the files, and returns it with the number of queued
// turns.
func queue(ctx context.Context, queries *db.Queries, id, sessionID uuid.UUID, message json.RawMessage, sender Person, name string, maxQueued int, files []uuid.UUID) (Turn, int, error) {
	params := db.CreateTurnParams{ID: id, SessionID: sessionID}
	params.SenderIssuer, params.SenderSubject = sender.nullable()
	row, err := queries.CreateTurn(ctx, params)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return Turn{}, 0, ErrSessionEnded
	case err != nil:
		return Turn{}, 0, err
	}
	if message != nil {
		if err := queries.CreateTurnMessage(ctx, db.CreateTurnMessageParams{TurnID: id, Message: message}); err != nil {
			return Turn{}, 0, err
		}
	}
	if len(files) > 0 {
		named, err := queries.NameFiles(ctx, db.NameFilesParams{TurnID: &id, Ids: files})
		if err != nil {
			return Turn{}, 0, err
		}
		if named != int64(len(files)) {
			return Turn{}, 0, ErrFileTaken
		}
	}
	if !sender.IsZero() && name != "" {
		if err := queries.NamePerson(ctx, db.NamePersonParams{Issuer: sender.Issuer, Subject: sender.Subject, Name: name}); err != nil {
			return Turn{}, 0, err
		}
	}
	queued, err := queries.CountQueuedTurns(ctx)
	if err != nil {
		return Turn{}, 0, err
	}
	if maxQueued > 0 && queued > int64(maxQueued) {
		return Turn{}, 0, ErrQueueFull
	}
	return turnFrom(row), int(queued), nil
}

func (s *Store) Turn(ctx context.Context, id uuid.UUID) (Turn, error) {
	row, err := s.queries.GetTurn(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Turn{}, ErrNotFound
	}
	return turnFrom(row), err
}

// Turns returns up to limit turns of the session with sequence numbers below
// before, newest first.
func (s *Store) Turns(ctx context.Context, sessionID uuid.UUID, before, limit int) ([]Turn, error) {
	return s.TurnsSince(ctx, sessionID, before, limit, nil)
}

// TurnsSince is like Turns but omits turns that ended before since, if
// given. Unfinished turns are included regardless of when they began.
func (s *Store) TurnsSince(ctx context.Context, sessionID uuid.UUID, before, limit int, since *time.Time) ([]Turn, error) {
	rows, err := s.queries.ListTurns(ctx, db.ListTurnsParams{
		SessionID: sessionID, Before: int32(before), Count: int32(limit), EndedSince: since,
	})
	if err != nil {
		return nil, err
	}
	turns := make([]Turn, len(rows))
	for i, row := range rows {
		turns[i] = turnFrom(row)
	}
	return turns, nil
}

// LastTurn is the newest turn and, if a turn waits for an answer, its ID.
// The turn waiting may be older than a message in the queue.
type LastTurn struct {
	Turn
	WaitingTurnID *uuid.UUID
}

// LastTurns returns the newest turn of each of the sessions, keyed by session ID.
func (s *Store) LastTurns(ctx context.Context, sessionIDs []uuid.UUID) (map[uuid.UUID]LastTurn, error) {
	rows, err := s.queries.ListLastTurns(ctx, sessionIDs)
	if err != nil {
		return nil, err
	}
	turns := make(map[uuid.UUID]LastTurn, len(rows))
	for _, row := range rows {
		turns[row.Turn.SessionID] = LastTurn{Turn: turnFrom(row.Turn), WaitingTurnID: row.WaitingTurnID}
	}
	return turns, nil
}

// QueuedTurn is a queued turn with its session's sandbox.
type QueuedTurn struct {
	TurnID, SessionID uuid.UUID
	Harness           string
	// The sandbox fields are empty if the session has no sandbox.
	Sandbox, SandboxUID, SandboxState string
	// Atespace holds the sandboxes of the agent's space, or is empty for the
	// installation's atespace.
	Atespace string
	// Waited is how long the turn has waited in the queue: since its message,
	// or since the turns before it in its session ended.
	Waited time.Duration
}

// NextTurns returns up to limit queued turns that are next in their
// sessions, the longest waiting first.
func (s *Store) NextTurns(ctx context.Context, limit int) ([]QueuedTurn, error) {
	rows, err := s.queries.NextTurns(ctx, int32(limit))
	if err != nil {
		return nil, err
	}
	turns := make([]QueuedTurn, len(rows))
	for i, row := range rows {
		turns[i] = QueuedTurn{
			TurnID: row.TurnID, SessionID: row.SessionID, Harness: row.Harness,
			Sandbox: row.Sandbox, SandboxUID: row.SandboxUid, SandboxState: row.SandboxState,
			Atespace: row.Atespace, Waited: seconds(row.Waited),
		}
	}
	return turns, nil
}

// DispatchTurn dispatches the turn if it is still queued, and reports whether
// it did.
func (s *Store) DispatchTurn(ctx context.Context, turnID uuid.UUID) (bool, error) {
	dispatched, err := s.queries.DispatchTurn(ctx, turnID)
	return dispatched == 1, err
}

// ExpireTurns ends the turns that are next in their sessions and have waited
// in the queue for longer than wait, as QueuedTurn.Waited counts it, as
// expired, and returns them.
func (s *Store) ExpireTurns(ctx context.Context, wait time.Duration) ([]Turn, error) {
	rows, err := s.queries.ExpireTurns(ctx, wait.Seconds())
	if err != nil {
		return nil, err
	}
	turns := make([]Turn, len(rows))
	for i, row := range rows {
		turns[i] = turnFrom(row)
	}
	return turns, nil
}

// DispatchedTurn is a dispatched turn that has not ended.
type DispatchedTurn struct {
	ID uuid.UUID
	// Cancelling is how long ago cancellation was requested, or zero if it
	// was not.
	Cancelling time.Duration
	// Waiting reports whether the turn waits for a person's answer.
	Waiting     bool
	Quarantined bool
}

func (s *Store) DispatchedTurns(ctx context.Context) ([]DispatchedTurn, error) {
	rows, err := s.queries.DispatchedTurns(ctx)
	if err != nil {
		return nil, err
	}
	turns := make([]DispatchedTurn, len(rows))
	for i, row := range rows {
		turns[i] = DispatchedTurn{ID: row.ID, Cancelling: seconds(row.Cancelling), Waiting: row.Waiting, Quarantined: row.Quarantined}
	}
	return turns, nil
}

// UnfinishedTurn is a turn that has not ended, as the state metrics count it.
type UnfinishedTurn struct {
	// Harness is the harness of the session's agent.
	Harness string
	// State is TurnQueued, TurnDispatching or TurnRunning.
	State string
	// Started reports whether the turn has started: its harness was ready for
	// the message.
	Started bool
	// Waiting reports whether the turn waits for a person's answer.
	Waiting bool
	// Age is how long ago the turn left the queue or, for a queued turn, how
	// long ago its message was sent.
	Age time.Duration
}

// UnfinishedTurns returns the turns that have not ended, in no particular
// order.
func (s *Store) UnfinishedTurns(ctx context.Context) ([]UnfinishedTurn, error) {
	rows, err := s.queries.ListUnfinishedTurns(ctx)
	if err != nil {
		return nil, err
	}
	turns := make([]UnfinishedTurn, len(rows))
	for i, row := range rows {
		turns[i] = UnfinishedTurn{
			Harness: row.Harness, State: row.State, Started: row.Started, Waiting: row.Waiting, Age: seconds(row.Age),
		}
	}
	return turns, nil
}

// FollowedTurn is a turn with what the Supervisor that follows it needs to
// run it.
type FollowedTurn struct {
	Turn
	Checkpoint TurnCheckpoint
	Clock      TurnClock
	AgentID    uuid.UUID
	// Harness, Instructions and Model come from the session's agent.
	Harness      string
	Instructions string
	Model        string
	// The sandbox fields are empty if the session has no sandbox.
	Sandbox      string
	SandboxUID   string
	SandboxState string
	// Atespace holds the sandboxes of the agent's space, or is empty for the
	// installation's atespace.
	Atespace string
	// Dispatched is how long ago the turn was dispatched.
	Dispatched time.Duration
	// Message is the turn's message as the client sent it, or nil if the
	// store does not have it.
	Message json.RawMessage
}

// FollowTurn reads a dispatched turn without claiming it or authorizing
// execution. It returns ErrNotFound for queued or missing turns.
func (s *Store) FollowTurn(ctx context.Context, turnID uuid.UUID) (FollowedTurn, error) {
	row, err := s.queries.FollowedTurn(ctx, turnID)
	if errors.Is(err, pgx.ErrNoRows) {
		return FollowedTurn{}, ErrNotFound
	}
	if err != nil {
		return FollowedTurn{}, err
	}
	turn := turnFrom(row.Turn)
	switch turn.State {
	case TurnDispatching, TurnRunning:
	case TurnQueued:
		return FollowedTurn{}, ErrNotFound
	default:
		return FollowedTurn{}, ErrTurnEnded
	}
	followed := FollowedTurn{Clock: clockOf(row.Turn),
		Checkpoint: TurnCheckpoint{
			turnID: turnID, revision: row.Turn.RecordRevision, count: int(row.ItemCount),
			RecordedSeq: uint64(row.Turn.RecordedSeq), LastOutputSeq: uint64(row.Turn.LastOutputSeq),
		},
		Turn: turn, AgentID: row.AgentID, Harness: row.Harness, Instructions: row.Instructions, Model: row.Model,
		Atespace: row.Atespace, Dispatched: seconds(row.Dispatched),
	}
	if row.Turn.WriterID != nil {
		followed.Checkpoint.WriterID = *row.Turn.WriterID
	}
	if row.Sandbox != nil {
		followed.Sandbox = *row.Sandbox
		followed.SandboxUID = *row.SandboxUid
	}
	if row.SandboxState != nil {
		followed.SandboxState = *row.SandboxState
	}
	followed.Message = row.Message
	return followed, nil
}

// RecordTurn writes the items of the ended turn, what the agent said and did
// in it in the order in which each item began, unless they are written.
// incomplete reports that the event log had lost the turn's events, so that
// items are missing. It reports whether it wrote the items.
func (s *Store) RecordTurn(ctx context.Context, id uuid.UUID, items []json.RawMessage, incomplete bool) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	queries := s.queries.WithTx(tx)
	recorded, err := queries.RecordTurn(ctx, db.RecordTurnParams{ID: id, Incomplete: incomplete})
	if err != nil || recorded == 0 {
		return false, err
	}
	if len(items) > 0 {
		encoded := make([][]byte, len(items))
		for i, item := range items {
			encoded[i] = withoutNUL(item)
		}
		if err := queries.CreateTurnItems(ctx, db.CreateTurnItemsParams{TurnID: id, Items: encoded}); err != nil {
			return false, err
		}
	}
	return true, tx.Commit(ctx)
}

// nulEscape is how JSON writes the NUL character, which PostgreSQL cannot
// store in text or jsonb.
var nulEscape = []byte(`\u0000`)

// withoutNUL returns the JSON value with the NUL characters removed from its
// strings, as a harness may write them in what a tool printed.
func withoutNUL(value json.RawMessage) json.RawMessage {
	if !bytes.Contains(value, nulEscape) {
		return value
	}
	kept := make(json.RawMessage, 0, len(value))
	for i := 0; i < len(value); i++ {
		switch {
		case value[i] != '\\':
			kept = append(kept, value[i])
		case bytes.HasPrefix(value[i:], nulEscape):
			i += len(nulEscape) - 1
		default:
			// Keep the escape whole, so that the backslash it escapes does
			// not begin another.
			kept = append(kept, value[i:min(i+2, len(value))]...)
			i++
		}
	}
	return kept
}

// Name returns the person's name, as their latest message's token had it, or
// empty if the store has none.
func (s *Store) Name(ctx context.Context, person Person) (string, error) {
	name, err := s.queries.GetPersonName(ctx, db.GetPersonNameParams{Issuer: person.Issuer, Subject: person.Subject})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return name, err
}

// TurnMessage returns the message that began the turn, as the client sent
// it, or nil if the store does not have it.
func (s *Store) TurnMessage(ctx context.Context, id uuid.UUID) (json.RawMessage, error) {
	message, err := s.queries.GetTurnMessage(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return message, err
}

// TurnItems returns the items of the turn as RecordTurn wrote them.
func (s *Store) TurnItems(ctx context.Context, id uuid.UUID) ([]json.RawMessage, error) {
	rows, err := s.queries.ListTurnItems(ctx, id)
	if err != nil {
		return nil, err
	}
	items := make([]json.RawMessage, len(rows))
	for i, row := range rows {
		items[i] = row
	}
	return items, nil
}

// MessagesOf returns the messages that began the turns, as their senders
// sent them, by turn. A turn whose message is not kept has none.
func (s *Store) MessagesOf(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]json.RawMessage, error) {
	rows, err := s.queries.ListTurnsMessages(ctx, ids)
	if err != nil {
		return nil, err
	}
	messages := make(map[uuid.UUID]json.RawMessage, len(rows))
	for _, row := range rows {
		messages[row.TurnID] = row.Message
	}
	return messages, nil
}

// ItemsOf returns the items of the turns as RecordTurn wrote them, by turn.
func (s *Store) ItemsOf(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID][]json.RawMessage, error) {
	rows, err := s.queries.ListTurnsItems(ctx, ids)
	if err != nil {
		return nil, err
	}
	items := make(map[uuid.UUID][]json.RawMessage, len(ids))
	for _, row := range rows {
		items[row.TurnID] = append(items[row.TurnID], row.Item)
	}
	return items, nil
}

// UnrecordedTurn is an ended turn whose items are yet to be written.
type UnrecordedTurn struct {
	ID uuid.UUID
	// Started reports whether the turn's harness had the message, so that
	// the turn may have items.
	Started bool
}

// Remembered is what the harness of a session remembers, as the runner tells
// when the session's next turn starts: the last turn that it had.
type Remembered struct {
	Turn uuid.UUID
	// Left reports that the turn had not ended when the next one came, as
	// when the sandbox went back to a snapshot taken while it ran: the harness
	// has the turn up to there.
	Left bool
	// Waiting is the approval request that the left turn waited for then, up
	// to which the harness has the turn, without the answer. It is empty if
	// the turn did not wait, and the turn counts as forgotten.
	Waiting string
}

// forget records what the agent of the turn's session no longer remembers
// when the turn starts: the turns before it that its harness had after
// remembered, or all of them if remembered is nil, and of a left turn what
// came after its waiting request. A remembered turn that is not one of the
// session's is ignored.
func forget(ctx context.Context, q *db.Queries, turn db.StartTurnRow, remembered *Remembered) error {
	var after int32
	if remembered != nil {
		seq, err := q.TurnSeq(ctx, db.TurnSeqParams{ID: remembered.Turn, SessionID: turn.SessionID})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		after = seq
		if remembered.Left {
			var request *string
			if remembered.Waiting != "" {
				request = &remembered.Waiting
			}
			if err := q.ForgetTurnAfter(ctx, db.ForgetTurnAfterParams{ID: remembered.Turn, Request: request}); err != nil {
				return err
			}
		}
	}
	return q.ForgetTurns(ctx, db.ForgetTurnsParams{SessionID: turn.SessionID, After: after, Before: turn.Seq})
}

// UnrecordedTurns returns up to limit turns that ended before before and
// whose items are yet to be written, the earliest ended first.
func (s *Store) UnrecordedTurns(ctx context.Context, before time.Time, limit int) ([]UnrecordedTurn, error) {
	rows, err := s.queries.ListUnrecordedTurns(ctx, db.ListUnrecordedTurnsParams{Before: before, Max: int32(limit)})
	if err != nil {
		return nil, err
	}
	turns := make([]UnrecordedTurn, len(rows))
	for i, row := range rows {
		turns[i] = UnrecordedTurn{ID: row.ID, Started: row.Started}
	}
	return turns, nil
}

// Origin identifies the source of a request from a sandbox: a turn of the
// sandbox's session, unless TurnID is zero, and the session's agent, the
// agent's space and the session's sandbox.
type Origin struct {
	TurnID    uuid.UUID
	SessionID uuid.UUID
	AgentID   uuid.UUID
	Space     string
	Sandbox   string
	// Sender is the turn's sender, if it has one.
	Sender Person
}

// RunningTurn returns the turn on whose behalf the sandbox may act.
func (s *Store) RunningTurn(ctx context.Context, sessionID uuid.UUID) (Turn, error) {
	row, err := s.queries.RunningTurn(ctx, sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Turn{}, ErrNotFound
	}
	return turnFrom(row), err
}

// RunningProvider returns the turn that runs in the session, and the provider
// of the model of the turn's agent. It returns ErrNotFound if no turn runs in
// the session.
func (s *Store) RunningProvider(ctx context.Context, sessionID uuid.UUID) (Origin, Provider, error) {
	row, err := s.queries.RunningProvider(ctx, sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Origin{}, Provider{}, ErrNotFound
	}
	if err != nil {
		return Origin{}, Provider{}, err
	}
	provider, err := providerFrom(row.Provider)
	return Origin{
		TurnID: row.TurnID, SessionID: sessionID, AgentID: row.AgentID, Space: row.Space, Sandbox: row.Sandbox,
		Sender: Person{Issuer: row.SenderIssuer, Subject: row.SenderSubject},
	}, provider, err
}

// RunningMcpServer returns the turn that runs in the session, and the MCP
// server with the ID. It returns ErrNotFound if no turn runs in the session,
// or if the server is not on in the session, as SessionMcpServers has it.
func (s *Store) RunningMcpServer(ctx context.Context, sessionID, serverID uuid.UUID) (Origin, McpServer, error) {
	row, err := s.queries.RunningMcpServer(ctx, db.RunningMcpServerParams{SessionID: sessionID, ServerID: serverID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Origin{}, McpServer{}, ErrNotFound
	}
	if err != nil {
		return Origin{}, McpServer{}, err
	}
	server, err := mcpServerFrom(row.McpServer)
	return Origin{
		TurnID: row.TurnID, SessionID: sessionID, AgentID: row.AgentID, Space: row.Space, Sandbox: row.Sandbox,
		Sender: Person{Issuer: row.SenderIssuer, Subject: row.SenderSubject},
	}, server, err
}

// SandboxOrigin returns the session's sandbox, its agent and the agent's
// space, and the session's turn that has left the queue and has not ended, if
// there is one, with its sender. held reports whether a person's command uses
// the sandbox, as UseSandbox records. It returns ErrNotFound if there is no
// such session.
func (s *Store) SandboxOrigin(ctx context.Context, sessionID uuid.UUID) (origin Origin, held bool, err error) {
	row, err := s.queries.SandboxOrigin(ctx, sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Origin{}, false, ErrNotFound
	}
	if err != nil {
		return Origin{}, false, err
	}
	origin = Origin{SessionID: sessionID, AgentID: row.AgentID, Space: row.Space, Sandbox: row.Sandbox}
	if row.TurnID != nil {
		origin.TurnID = *row.TurnID
		origin.Sender = Person{Issuer: row.SenderIssuer, Subject: row.SenderSubject}
	}
	return origin, row.Held, nil
}

// StartTurn records the first report of harness readiness and what the
// harness remembers together. Replaying the report changes neither.
func (s *Store) StartTurn(ctx context.Context, turnID, writer uuid.UUID, remembered *Remembered) (time.Duration, bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback(ctx)
	q := s.queries.WithTx(tx)
	turn, err := q.StartTurn(ctx, db.StartTurnParams{TurnID: turnID, Writer: writer})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	if err := forget(ctx, q, turn, remembered); err != nil {
		return 0, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, false, err
	}
	return seconds(turn.Startup), true, nil
}

// TurnHarness returns the harness of the turn's agent, or ErrNotFound if
// there is no such turn.
func (s *Store) TurnHarness(ctx context.Context, turnID uuid.UUID) (string, error) {
	harness, err := s.queries.GetTurnHarness(ctx, turnID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return harness, err
}

// BeginWaiting records a new request without restarting an ongoing wait.
// It reports whether the request was new.
func (s *Store) BeginWaiting(ctx context.Context, turnID, writer uuid.UUID, seq uint64, request string) (bool, error) {
	n, err := s.queries.BeginWaiting(ctx, db.BeginWaitingParams{ID: turnID, Writer: writer, EventSeq: int64(seq), RequestID: request})
	return n != 0, err
}

// Wait is the state before reading the log. Event is the latest request
// or the runner event confirming that all requests have been resolved.
type Wait struct {
	WriterID uuid.UUID
	turnID   uuid.UUID
	revision string
	Event    uint64
	Active   bool
}

// Waiting returns the latest wait, including one that has already ended.
func (s *Store) Waiting(ctx context.Context, turnID uuid.UUID) (Wait, error) {
	row, err := s.queries.Waiting(ctx, turnID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Wait{}, nil
	}
	wait := Wait{turnID: turnID, revision: row.Revision, Event: uint64(row.EventSeq), Active: row.Active}
	if row.WriterID != nil {
		wait.WriterID = *row.WriterID
	}
	return wait, err
}

// RestoreWaiting records a request again after the log lost it. If the
// turn changed in the meantime, the caller must check the log again.
func (s *Store) RestoreWaiting(ctx context.Context, wait Wait, request string) (bool, error) {
	n, err := s.queries.RestoreWaiting(ctx, db.RestoreWaitingParams{
		ID: wait.turnID, Revision: wait.revision, EventSeq: int64(wait.Event), RequestID: request,
	})
	return n != 0, err
}

// EndWaiting ends the wait only if the caller saw its latest request and
// the turn has not changed since. It returns the duration and whether this
// call ended the wait.
func (s *Store) EndWaiting(ctx context.Context, wait Wait, request string) (time.Duration, bool, error) {
	lasted, err := s.queries.EndWaiting(ctx, db.EndWaitingParams{ID: wait.turnID, Revision: wait.revision, RequestID: request})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	return seconds(lasted), err == nil, err
}

// ConfirmWaiting records that the runner has resolved all requests through seq.
func (s *Store) ConfirmWaiting(ctx context.Context, turnID, writer uuid.UUID, seq uint64) error {
	return s.queries.ConfirmWaiting(ctx, db.ConfirmWaitingParams{ID: turnID, Writer: writer, EventSeq: int64(seq)})
}

// Waited returns how long the turn has waited for people in all, including
// a wait that goes on. It returns ErrNotFound if there is no such turn.
func (s *Store) Waited(ctx context.Context, turnID uuid.UUID) (time.Duration, error) {
	waited, err := s.queries.Waited(ctx, turnID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNotFound
	}
	return seconds(waited), err
}

// CancelTurn cancels the turn at the request of by, who is no one if no
// person asked, as when the turn's space is deleted. A queued turn ends at
// once; a dispatched turn is marked, and ends when its harness has stopped.
// The first request names who cancelled the turn. name is the name of by,
// which the store keeps as theirs, or empty. CancelTurn returns the updated
// turn and whether it had not ended yet. It returns ErrNotFound if there is
// no such turn.
func (s *Store) CancelTurn(ctx context.Context, id uuid.UUID, by Person, name string) (Turn, bool, error) {
	params := db.CancelTurnParams{ID: id}
	params.ByIssuer, params.BySubject = by.nullable()
	row, err := s.queries.CancelTurn(ctx, params)
	if errors.Is(err, pgx.ErrNoRows) {
		turn, err := s.Turn(ctx, id)
		return turn, false, err
	}
	if err != nil {
		return Turn{}, false, err
	}
	if !by.IsZero() && name != "" {
		if err := s.queries.NamePerson(ctx, db.NamePersonParams{Issuer: by.Issuer, Subject: by.Subject, Name: name}); err != nil {
			return Turn{}, false, err
		}
	}
	return turnFrom(row), true, nil
}

// Outcome holds the harness's stop reason and optional usage, or a failure
// if the harness did not finish the turn.
type Outcome struct {
	Unknown, Incomplete bool
	StopReason          string
	Usage               *Usage
	Failure             Failure
}

// EndTurn records the outcome and counts the usage once. A cancellation
// takes precedence unless the harness stopped for a reason of its own.
// It reports false if the turn is gone, has ended or has another writer.
func (s *Store) EndTurn(ctx context.Context, turnID, writer uuid.UUID, outcome Outcome) (Turn, bool, error) {
	params := db.EndTurnParams{ID: turnID, Writer: writer, StopReason: outcome.StopReason, Unknown: outcome.Unknown, Incomplete: outcome.Incomplete}
	if outcome.StopReason == "" {
		params.Reason = outcome.Failure.Reason
		params.Message = strings.ReplaceAll(outcome.Failure.Message, "\x00", "")
		params.Data = withoutNUL(outcome.Failure.Data)
	} else if usage := outcome.Usage; usage != nil {
		params.TotalTokens, params.InputTokens, params.OutputTokens = &usage.TotalTokens, &usage.InputTokens, &usage.OutputTokens
		params.ThoughtTokens, params.CachedReadTokens, params.CachedWriteTokens = usage.ThoughtTokens, usage.CachedReadTokens, usage.CachedWriteTokens
	}
	row, err := s.queries.EndTurn(ctx, params)
	if errors.Is(err, pgx.ErrNoRows) {
		return Turn{}, false, nil
	}
	return turnFrom(row), err == nil, err
}

func turnFrom(row db.Turn) Turn {
	turn := Turn{
		ID: row.ID, SessionID: row.SessionID, Seq: int(row.Seq), State: row.State,
		CreatedAt: row.CreatedAt, StartedAt: row.StartedAt, CancelRequestedAt: row.CancelRequestedAt,
		EndedAt: row.EndedAt, WaitingSince: row.WaitingSince, StopReason: row.StopReason,
		RecordedAt: row.RecordedAt, RecordIncomplete: row.RecordIncomplete,
		ForgottenAt: row.ForgottenAt, ForgottenAfter: row.ForgottenAfter,
	}
	turn.OutcomeUnknown = row.OutcomeUnknown
	if row.ExecutionID != nil {
		turn.ExecutionID = *row.ExecutionID
	}
	if row.FailureReason != nil {
		turn.Failure = &Failure{Reason: *row.FailureReason, Data: row.FailureData}
		if row.FailureMessage != nil {
			turn.Failure.Message = *row.FailureMessage
		}
	}
	if row.SenderIssuer != nil && row.SenderSubject != nil {
		turn.Sender = Person{Issuer: *row.SenderIssuer, Subject: *row.SenderSubject}
	}
	if row.CancelledByIssuer != nil && row.CancelledBySubject != nil {
		turn.CancelledBy = Person{Issuer: *row.CancelledByIssuer, Subject: *row.CancelledBySubject}
	}
	if row.TotalTokens != nil && row.InputTokens != nil && row.OutputTokens != nil {
		turn.Usage = &Usage{
			TotalTokens: *row.TotalTokens, InputTokens: *row.InputTokens, OutputTokens: *row.OutputTokens,
			ThoughtTokens: row.ThoughtTokens, CachedReadTokens: row.CachedReadTokens, CachedWriteTokens: row.CachedWriteTokens,
		}
	}
	return turn
}
