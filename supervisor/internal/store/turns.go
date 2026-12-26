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
	"aviary/supervisor/internal/turnrecord"
)

// CreateSession opens a session and queues its owner's first message.
// The parent links sessions only. For a delegated turn, use Submit with
// Submission.Delegation. A missing or deleted agent gives ErrNotFound or
// ErrAgentDeleted. A refused message leaves no session behind.
func (s *Store) CreateSession(ctx context.Context, agentID, turnID uuid.UUID, message json.RawMessage, maxQueued int, parent *Session, owner Person, name string, files ...uuid.UUID) (Session, Turn, int, error) {
	return s.Submit(ctx, turnID, Submission{
		AgentID: agentID, ParentSession: parent, Message: message, Sender: owner, Name: name, Files: files,
	}, Limits{Queued: maxQueued})
}

// CreateTurn queues the owner's next message and returns the queue size.
// A zero maxQueued disables the limit of the queue.
func (s *Store) CreateTurn(ctx context.Context, id, sessionID uuid.UUID, message json.RawMessage, sender Person, name string, maxQueued int, files ...uuid.UUID) (Turn, int, error) {
	_, turn, queued, err := s.Submit(ctx, id, Submission{SessionID: sessionID, Message: message, Sender: sender, Name: name, Files: files}, Limits{Queued: maxQueued})
	return turn, queued, err
}

// Submission queues a message in SessionID or opens a session with AgentID,
// which gets the Title.
// Key identifies an initial send across Supervisors. Answers have their own keys.
type Submission struct {
	AgentID, SessionID uuid.UUID
	ParentSession      *Session
	Title              string
	Delegation         Delegation
	Sender             Person
	Name               string
	Files              []uuid.UUID
	Message            json.RawMessage
	Key                []byte
	// Waiter is the session whose turn waits for the outcome, if one does.
	Waiter uuid.UUID
}

// Limits are what turns must fit into, for the installation and for each
// signed-in sender. Zero is no limit.
type Limits struct {
	Queued, QueuedPerSender int
	// Places are the sandboxes that the workers hold at once. Only a
	// submission that another turn waits for is checked against them.
	Places, PlacesPerSender int
}

// What one turn can generate.
const (
	MaxTurnEvents = 32768
	MaxTurnBytes  = 32 << 20
)

// A request can have this many delegated turns that have not ended, and go
// through as many in a row. The latter stops agents that keep calling each
// other, as a hop limit does.
const (
	maxDelegated       = 64
	maxDelegationDepth = 64
)

// Refusals of a delegation. An agent reads their texts.
var (
	ErrDelegation      = errors.New("only the one turn that is running in a session can start a task; this one has stopped, or background work could have sent the message")
	ErrDelegated       = errors.New("the request already has 64 tasks that have not ended; wait for one of them, or do the work yourself")
	ErrDelegationDepth = errors.New("the request has gone through 64 tasks in a row; do the work yourself")
	ErrDeadlock        = errors.New("the task might never start while this turn waits for it; do the work yourself, or send the message with returnImmediately and end the turn")
)

var ErrSubmitted = errors.New("message ID already submitted")

// Submit commits the message and its key together with any new session,
// claimed files and storage charges. A duplicate rolls all of them back.
func (s *Store) Submit(ctx context.Context, id uuid.UUID, in Submission, limits Limits) (Session, Turn, int, error) {
	if err := s.previewTurn(ctx, in.Sender, in.Message); err != nil {
		return Session{}, Turn{}, 0, err
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return Session{}, Turn{}, 0, err
	}
	defer tx.Rollback(ctx)
	queries := s.queries.WithTx(tx)
	sessionID := in.SessionID
	var opened Session
	if sessionID == uuid.Nil {
		opened, err = openSession(ctx, queries, in.AgentID, in.Title, in.Sender, in.ParentSession)
		if err != nil {
			return Session{}, Turn{}, 0, err
		}
		sessionID = opened.ID
	} else {
		// Lock the session before its status, as EndTurn does. Read the next
		// sequence number in a separate statement after any prior writer commits.
		row, err := queries.SetSessionActive(ctx, sessionID)
		if errors.Is(err, pgx.ErrNoRows) {
			return Session{}, Turn{}, 0, ErrNotFound
		}
		if err != nil {
			return Session{}, Turn{}, 0, err
		}
		if storedPerson(row.OwnerIssuer, row.OwnerSubject) != in.Sender {
			return Session{}, Turn{}, 0, ErrNotOwner
		}
	}
	turn, queued, err := s.queue(ctx, queries, id, sessionID, in, limits)
	if err != nil {
		return Session{}, Turn{}, 0, err
	}
	return opened, turn, queued, tx.Commit(ctx)
}

func openSession(ctx context.Context, queries *db.Queries, agentID uuid.UUID, title string, owner Person, parent *Session) (Session, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return Session{}, err
	}
	params := db.CreateSessionParams{ID: id, AgentID: agentID, Title: title}
	params.OwnerIssuer, params.OwnerSubject = owner.nullable()
	if parent != nil {
		if owner != parent.Owner {
			return Session{}, ErrNotOwner
		}
		root := parent.RootID()
		params.ParentID, params.RootID, params.Depth = &parent.ID, &root, int32(parent.Depth+1)
	}
	row, err := queries.CreateSession(ctx, params)
	if errors.Is(err, pgx.ErrNoRows) {
		if _, err := queries.GetAgent(ctx, agentID); errors.Is(err, pgx.ErrNoRows) {
			return Session{}, ErrNotFound
		} else if err != nil {
			return Session{}, err
		}
		return Session{}, ErrAgentDeleted
	}
	if err != nil {
		return Session{}, err
	}

	return sessionFrom(row), nil
}

func (s *Store) SubmittedTurn(ctx context.Context, key []byte) (uuid.UUID, error) {
	id, err := s.queries.SubmittedTurn(ctx, key)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, ErrNotFound
	}
	return id, err
}

func (s *Store) SameMessage(ctx context.Context, id uuid.UUID, message json.RawMessage) (bool, error) {
	same, err := s.queries.SameMessage(ctx, db.SameMessageParams{TurnID: id, Sent: message})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	return same, err
}

func (s *Store) queue(ctx context.Context, queries *db.Queries, id, sessionID uuid.UUID, in Submission, limits Limits) (Turn, int, error) {
	params := db.CreateTurnParams{ID: id, SessionID: sessionID, Message: in.Message, SubmissionKey: in.Key}
	delegated := in.Delegation.Parent != uuid.Nil
	if delegated {
		depth, err := queries.DelegationDepth(ctx, db.DelegationDepthParams{
			ParentID: in.Delegation.Parent, RootID: in.Delegation.Root, TargetID: sessionID,
		})
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return Turn{}, 0, ErrDelegation
		case err != nil:
			return Turn{}, 0, err
		case depth > maxDelegationDepth:
			return Turn{}, 0, ErrDelegationDepth
		}
		params.ParentTurnID, params.RootTurnID, params.Depth = &in.Delegation.Parent, &in.Delegation.Root, depth
	}
	row, err := queries.CreateTurn(ctx, params)
	switch {
	case violates(err, "turn_messages_submission"):
		return Turn{}, 0, ErrSubmitted
	case errors.Is(err, pgx.ErrNoRows):
		return Turn{}, 0, ErrSessionEnded
	case err != nil:
		return Turn{}, 0, err
	}
	if files := in.Files; len(files) > 0 {
		named, err := queries.NameFiles(ctx, db.NameFilesParams{TurnID: &id, Ids: files})
		if err != nil {
			return Turn{}, 0, err
		}
		if named != int64(len(files)) {
			return Turn{}, 0, ErrFileTaken
		}
	}
	sender := storedPerson(row.SenderIssuer, row.SenderSubject)
	if name := in.Name; !sender.IsZero() && name != "" {
		if err := queries.NamePerson(ctx, db.NamePersonParams{Issuer: sender.Issuer, Subject: sender.Subject, Name: name}); err != nil {
			return Turn{}, 0, err
		}
	}
	cost, err := queries.ChargeTurn(ctx, db.ChargeTurnParams{TurnID: id, Issuer: sender.Issuer, Subject: sender.Subject, Base: turnOverhead})
	if err != nil {
		return Turn{}, 0, err
	}
	// The sender's account makes counts of one sender exact. What all of
	// them share needs the queue lock. Acquire both together after the
	// session and files are settled.
	if err := s.allocateTurn(ctx, queries, sender, cost, nil, limits.Queued > 0 || delegated); err != nil {
		return Turn{}, 0, err
	}
	// Count in a fresh snapshot after both locks are ours.
	queued, err := countQueued(ctx, queries, sender, limits)
	if err != nil {
		return Turn{}, 0, err
	}
	if delegated {
		if err := checkDelegated(ctx, queries, sessionID, in, limits); err != nil {
			return Turn{}, 0, err
		}
	}
	return turnFrom(db.Turn(row)), queued, nil
}

// Count the new turn too. Only queued turns occupy a place, so dispatch,
// cancellation and expiry free it without a separate counter to reconcile.
func countQueued(ctx context.Context, queries *db.Queries, sender Person, limits Limits) (int, error) {
	counts, err := queries.CountQueuedTurns(ctx, db.CountQueuedTurnsParams{Issuer: sender.Issuer, Subject: sender.Subject})
	if err != nil {
		return 0, err
	}
	if limits.Queued > 0 && counts.Total > int64(limits.Queued) {
		return 0, ErrQueueFull
	}
	own := limits.QueuedPerSender
	if own > 0 && limits.Queued > 1 {
		// Leave one place per 64, rounded up (8 in the default 500).
		// A single sender cannot borrow these even when alone: queued
		// turns cannot be evicted when a different sender arrives.
		own = min(own, limits.Queued-1-(limits.Queued-1)/64)
	}
	if own > 0 && !sender.IsZero() && counts.BySender > int64(own) {
		return 0, ErrSenderQueueFull
	}
	return int(counts.Total), nil
}

// checkDelegated counts the new turn too, under the queue lock.
func checkDelegated(ctx context.Context, queries *db.Queries, sessionID uuid.UUID, in Submission, limits Limits) error {
	n, err := queries.CountDelegatedTurns(ctx, in.Delegation.Root)
	if err != nil {
		return err
	}
	if n > maxDelegated {
		return ErrDelegated
	}
	if in.Waiter != uuid.Nil {
		starts, err := canStart(ctx, queries, in.Sender, in.Waiter, sessionID, limits)
		if err != nil {
			return err
		}
		if !starts {
			return ErrDeadlock
		}
	}
	return nil
}

// CanStart reports whether a queued turn of the target gets a place at some
// time although the waiter's turn waits for it. Both are the sender's
// sessions.
func (s *Store) CanStart(ctx context.Context, sender Person, waiter, target uuid.UUID, limits Limits) (bool, error) {
	return canStart(ctx, s.queries, sender, waiter, target, limits)
}

// One place that is free, or is held by a turn that ends by itself, lets
// the turns in the queue run one after the other. The place that a session
// has already lets its own turns do so. None of them starts before a turn
// of that session that waits for it has ended.
func canStart(ctx context.Context, queries *db.Queries, sender Person, waiter, target uuid.UUID, limits Limits) (bool, error) {
	if waiter == target {
		return false, nil
	}
	stuck, err := queries.StuckWorkerPlaces(ctx, db.StuckWorkerPlacesParams{
		Issuer: sender.Issuer, Subject: sender.Subject, Waiter: waiter, Target: target,
	})
	return stuck.TargetGoesOn || stuck.Total < int64(limits.Places) &&
		(limits.PlacesPerSender == 0 || stuck.BySender < int64(limits.PlacesPerSender)), err
}

// AgentTurn checks task membership without publishing a status change.
func (s *Store) AgentTurn(ctx context.Context, agent, id uuid.UUID) (Turn, Session, error) {
	row, err := s.queries.GetAgentTurn(ctx, db.GetAgentTurnParams{AgentID: agent, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return Turn{}, Session{}, ErrNotFound
	}
	if err != nil {
		return Turn{}, Session{}, err
	}
	turn := Turn{ID: row.ID, SessionID: row.SessionID, Seq: int(row.Seq), State: row.State, EndedAt: row.EndedAt, CancelRequestedAt: row.CancelRequestedAt}
	if row.FailureReason != nil {
		turn.Failure = &Failure{Reason: *row.FailureReason}
	}
	return turn, sessionFrom(row.Session), nil
}

// Turn publishes a due quarantine before returning the visible status.
func (s *Store) Turn(ctx context.Context, id uuid.UUID) (Turn, error) {
	row, err := s.queries.GetTurn(ctx, id)
	if err == nil && quarantineDue(row.Turn, row.ObservedAt) {
		if err := s.queries.PublishQuarantines(ctx, []uuid.UUID{id}); err != nil {
			return Turn{}, err
		}
		row, err = s.queries.GetTurn(ctx, id)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return Turn{}, ErrNotFound
	}
	return turnFromAt(row.Turn, row.ObservedAt), err
}

func (s *Store) HasUnfinishedTurn(ctx context.Context, sessionID uuid.UUID) (bool, error) {
	return s.queries.HasUnfinishedTurn(ctx, sessionID)
}

// Generation counts granted executions and their committed Runner events.
type Generation struct {
	Executions, Events, Bytes int64
}

// RootGeneration measures the retained turns of an original request.
// A child can still be running after the root has ended.
func (s *Store) RootGeneration(ctx context.Context, root uuid.UUID) (Generation, error) {
	row, err := s.queries.RootGeneration(ctx, root)
	return Generation(row), err
}

// Turns returns up to limit turns of the session with sequence numbers below
// before, newest first.
func (s *Store) Turns(ctx context.Context, sessionID uuid.UUID, before, limit int) ([]Turn, error) {
	rows, err := s.queries.ListTurns(ctx, db.ListTurnsParams{
		SessionID: sessionID, Before: int32(before), Count: int32(limit),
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
	// Asked is what the waiting turn asks first.
	Asked *Asked
	// SessionWaitsSince is when the session began to wait for an answer that
	// a turn or background work asked for. It is nil unless the session waits.
	SessionWaitsSince *time.Time
}

// LastTurns returns the newest turn of each of the sessions, keyed by session ID.
func (s *Store) LastTurns(ctx context.Context, sessionIDs []uuid.UUID) (map[uuid.UUID]LastTurn, error) {
	rows, err := s.turnSummaries(ctx, db.ListTurnCardsParams{SessionIds: sessionIDs, Before: 1 << 31, Count: 1})
	if err != nil {
		return nil, err
	}
	turns := make(map[uuid.UUID]LastTurn, len(rows))
	for _, row := range rows {
		last := LastTurn{
			Turn: turnFromAt(cardTurn(row), row.ObservedAt), WaitingTurnID: row.WaitingTurnID, SessionWaitsSince: row.SessionWaitsSince,
		}
		if row.Asks {
			last.Asked = &Asked{Surface: row.AsksSurface, ToolKind: row.AsksToolKind, Title: row.AsksTitle, Description: row.AsksDescription}
		}
		turns[row.SessionID] = last
	}
	return turns, nil
}

// turnSummaries reads the turns with a preview of their failures.
func (s *Store) turnSummaries(ctx context.Context, params db.ListTurnCardsParams) ([]db.ListTurnCardsRow, error) {
	rows, err := s.queries.ListTurnCards(ctx, params)
	if err != nil {
		return nil, err
	}
	if due := dueCards(rows); len(due) > 0 {
		if err := s.queries.PublishQuarantines(ctx, due); err != nil {
			return nil, err
		}
		rows, err = s.queries.ListTurnCards(ctx, params)
		if err != nil {
			return nil, err
		}
	}
	for i := range rows {
		if rows[i].FailureBytes > int32(len(rows[i].FailureMessage)) {
			rows[i].FailureMessage += "…"
		}
	}
	return rows, nil
}

// Call is a turn that an agent began over A2A, and its session.
type Call struct {
	Turn    Turn
	Session Session
}

// Calls returns a page of the turns that the session's agent began with
// agents of the spaces, newest first: those before the turn with the ID.
func (s *Store) Calls(ctx context.Context, session uuid.UUID, spaces []uuid.UUID, before uuid.UUID, limit int) ([]Call, error) {
	rows, err := s.queries.ListCalls(ctx, db.ListCallsParams{SessionID: session, SpaceIds: spaces, Before: before, Count: int32(limit)})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	ids := make([]uuid.UUID, len(rows))
	for i, row := range rows {
		ids[i] = row.TurnID
	}
	summaries, err := s.turnSummaries(ctx, db.ListTurnCardsParams{TaskIds: ids})
	if err != nil {
		return nil, err
	}
	turns := make(map[uuid.UUID]Turn, len(summaries))
	for _, row := range summaries {
		turns[row.ID] = turnFromAt(cardTurn(row), row.ObservedAt)
	}
	calls := make([]Call, 0, len(rows))
	for _, row := range rows {
		// The session can be deleted between the reads.
		if turn, ok := turns[row.TurnID]; ok {
			calls = append(calls, Call{Turn: turn, Session: sessionFrom(row.Session)})
		}
	}
	return calls, nil
}

// QueuedTurn is a queued turn with its session's sandbox.
type QueuedTurn struct {
	Sender            Person
	TurnID, SessionID uuid.UUID
	Harness           string
	// The sandbox fields are empty if the session has no sandbox.
	Sandbox, SandboxUID, SandboxState string
	// Atespace holds the sandboxes of the agent's space, or is empty for the
	// installation's atespace.
	Atespace string
	// QueuedSince is the later of the message and the end of earlier
	// turns in the session, on the database clock.
	QueuedSince time.Time
}

// NextTurns returns queued turns that are next in their sessions,
// in rounds by sender. The limit applies separately to awake sandboxes and all others.
// It leaves out turns that no place is left for if each signed-in sender may
// have as many places, or any number if that is zero.
func (s *Store) NextTurns(ctx context.Context, limit, places int) ([]QueuedTurn, error) {
	rows, err := s.queries.NextTurns(ctx, db.NextTurnsParams{Max: int32(limit), Places: int32(places)})
	if err != nil {
		return nil, err
	}
	turns := make([]QueuedTurn, len(rows))
	for i, row := range rows {
		turns[i] = QueuedTurn{
			Sender: Person{Issuer: row.Issuer, Subject: row.Subject},
			TurnID: row.TurnID, SessionID: row.SessionID, Harness: row.Harness,
			Sandbox: row.Sandbox, SandboxUID: row.SandboxUid, SandboxState: row.SandboxState,
			Atespace: row.Atespace, QueuedSince: row.QueuedSince,
		}
	}
	return turns, nil
}

// DispatchTurn dispatches an anonymous turn, returning zero if it already
// left the queue or needs a sender reservation.
func (s *Store) DispatchTurn(ctx context.Context, turnID uuid.UUID) (time.Time, error) {
	return s.DispatchReserved(ctx, turnID, false, nil)
}

// DispatchReserved exchanges a live reservation for the dispatched turn
// atomically. Anonymous turns have no sender reservation.
func (s *Store) DispatchReserved(ctx context.Context, turnID uuid.UUID, awake bool, token *uuid.UUID) (time.Time, error) {
	dispatched, err := s.queries.DispatchTurn(ctx, db.DispatchTurnParams{ID: turnID, Awake: awake, Token: token})
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, nil
	}
	return dispatched, err
}

// ExpireTurns expires and returns the next turns in their sessions
// for which more than wait has passed since QueuedSince.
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
	CheckInput bool
	// Rarely is set if the turn is quarantined, in a session that goes on.
	Rarely bool
}

func (s *Store) DispatchedTurns(ctx context.Context) ([]DispatchedTurn, error) {
	rows, err := s.queries.DispatchedTurns(ctx)
	if err != nil {
		return nil, err
	}
	turns := make([]DispatchedTurn, len(rows))
	for i, row := range rows {
		turns[i] = DispatchedTurn{ID: row.ID, Cancelling: seconds(row.Cancelling), CheckInput: row.CheckInput, Rarely: row.Rarely}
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
	Waiting     bool
	Quarantined bool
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
			Harness: row.Harness, State: row.State, Started: row.Started, Waiting: row.Waiting,
			Quarantined: row.Quarantined, Age: seconds(row.Age),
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
// execution. It returns ErrNotFound for queued or missing turns. To
// continue saved output, load the history with RestoreTurn first.
func (s *Store) FollowTurn(ctx context.Context, turnID uuid.UUID) (FollowedTurn, error) {
	row, err := s.queries.FollowedTurn(ctx, turnID)
	if errors.Is(err, pgx.ErrNoRows) {
		return FollowedTurn{}, ErrNotFound
	}
	if err != nil {
		return FollowedTurn{}, err
	}
	// Control must respect the deadline even before its status is published.
	at := time.Now()
	if quarantineDue(row.Turn, at) {
		row.Turn.StatusChangedAt = row.Turn.ControlDeadline.Truncate(time.Millisecond)
	}
	turn := turnFromAt(row.Turn, at)
	switch turn.State {
	case TurnDispatching, TurnRunning:
	case TurnQueued:
		return FollowedTurn{}, ErrNotFound
	default:
		return FollowedTurn{}, ErrTurnEnded
	}
	followed := FollowedTurn{Clock: clockOf(row.Turn),
		Checkpoint: checkpointOf(row.Turn, int(row.ItemCount)),
		Turn:       turn, AgentID: row.AgentID, Harness: row.Harness, Instructions: row.Instructions, Model: row.Model,
		Atespace: row.Atespace, Dispatched: seconds(row.Dispatched),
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

// TurnItems returns the saved items in the order they began, with all of
// their values.
func (s *Store) TurnItems(ctx context.Context, id uuid.UUID) ([]json.RawMessage, error) {
	saved, err := s.ItemsOf(ctx, id)
	if err != nil {
		return nil, err
	}
	items := make([]json.RawMessage, len(saved))
	for i, item := range saved {
		if item, err = whole(ctx, s.pool, id, item); err != nil {
			return nil, err
		}
		items[i] = item.Item
	}
	return items, nil
}

// ItemsOf returns the saved items of the turn as they are stored.
func (s *Store) ItemsOf(ctx context.Context, id uuid.UUID) ([]turnrecord.Item, error) {
	var items []turnrecord.Item
	err := readItems(ctx, s.pool, []uuid.UUID{id}, func(_ uuid.UUID, item turnrecord.Item) error {
		items = append(items, item)
		return nil
	})
	return items, err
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
		if seq >= turn.Seq {
			return nil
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

// Origin identifies a sandbox request. TurnID is zero without a unique caller.
type Origin struct {
	TurnID    uuid.UUID
	SessionID uuid.UUID
	AgentID   uuid.UUID
	Space     string
	Sandbox   string
	Owner     Person
}

// SandboxCaller authenticates active work. Only a unique origin can
// supply the parent and root for a new delegation.
func (s *Store) SandboxCaller(ctx context.Context, sessionID uuid.UUID) (Delegation, error) {
	row, err := s.queries.SandboxCaller(ctx, sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Delegation{}, ErrNotFound
	}
	return Delegation{Parent: row.Parent, Root: row.Root}, err
}

// RunningProvider authenticates the session while a prompt or background work is active.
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
		Owner: storedPerson(row.OwnerIssuer, row.OwnerSubject),
	}, provider, err
}

// RunningMcpServer also requires the server to be enabled for the session.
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
		Owner: storedPerson(row.OwnerIssuer, row.OwnerSubject),
	}, server, err
}

// SandboxOrigin attributes sandbox traffic to the session owner while a
// turn or background work is active. held reports workspace use.
func (s *Store) SandboxOrigin(ctx context.Context, sessionID uuid.UUID) (origin Origin, held bool, err error) {
	row, err := s.queries.SandboxOrigin(ctx, sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Origin{}, false, ErrNotFound
	}
	if err != nil {
		return Origin{}, false, err
	}
	origin = Origin{SessionID: sessionID, AgentID: row.AgentID, Space: row.Space, Sandbox: row.Sandbox}
	if row.Active {
		origin.TurnID = row.TurnID
		origin.Owner = storedPerson(row.OwnerIssuer, row.OwnerSubject)
	}
	return origin, row.Held, nil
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
// turn and whether this call requested cancellation first.
// It returns ErrNotFound if there is no such turn.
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

func endParams(turnID, writer uuid.UUID, outcome Outcome) db.EndTurnParams {
	params := db.EndTurnParams{ID: turnID, Writer: writer, StopReason: outcome.StopReason, Unknown: outcome.Unknown, Incomplete: outcome.Incomplete}
	if outcome.StopReason == "" || outcome.Unknown {
		params.Reason = outcome.Failure.Reason
		params.Message = strings.ReplaceAll(outcome.Failure.Message, "\x00", "")
		params.Data = withoutNUL(outcome.Failure.Data)
	}
	if usage := outcome.Usage; outcome.StopReason != "" && usage != nil {
		params.TotalTokens, params.InputTokens, params.OutputTokens = &usage.TotalTokens, &usage.InputTokens, &usage.OutputTokens
		params.ThoughtTokens, params.CachedReadTokens, params.CachedWriteTokens = usage.ThoughtTokens, usage.CachedReadTokens, usage.CachedWriteTokens
	}
	return params
}

func turnFrom(row db.Turn) Turn {
	return turnFromAt(row, time.Now())
}

func quarantineDue(row db.Turn, at time.Time) bool {
	return row.FailureReason != nil && row.ControlDeadline != nil && !at.Before(*row.ControlDeadline) &&
		row.StatusChangedAt.Before(row.ControlDeadline.Truncate(time.Millisecond))
}

func turnFromAt(row db.Turn, at time.Time) Turn {
	turn := Turn{
		ID: row.ID, SessionID: row.SessionID, Seq: int(row.Seq), State: row.State,
		CreatedAt: row.CreatedAt, StatusChangedAt: row.StatusChangedAt, DispatchedAt: row.DispatchedAt,
		StartedAt: row.StartedAt, CancelRequestedAt: row.CancelRequestedAt,
		EndedAt: row.EndedAt, WaitingSince: row.WaitingSince, StopReason: row.StopReason,
		RecordIncomplete: row.RecordIncomplete,
		ForgottenAt:      row.ForgottenAt, ForgottenAfter: row.ForgottenAfter,
	}
	turn.OutcomeUnknown = row.OutcomeUnknown
	turn.LastOutputSeq = uint64(row.LastOutputSeq)
	turn.RecordedSeq, turn.GeneratedBytes = uint64(row.RecordedSeq), row.GeneratedBytes
	if row.ParentTurnID != nil {
		turn.Delegation = Delegation{Parent: *row.ParentTurnID, Root: *row.RootTurnID}
	}
	turn.Quarantined = row.FailureReason != nil && row.ControlDeadline != nil && !at.Before(*row.ControlDeadline) &&
		!row.StatusChangedAt.Before(row.ControlDeadline.Truncate(time.Millisecond))
	if row.ExecutionID != nil {
		turn.ExecutionID = *row.ExecutionID
	}
	if row.FailureReason != nil {
		turn.Failure = &Failure{Reason: *row.FailureReason, Data: row.FailureData}
		if row.FailureMessage != nil {
			turn.Failure.Message = *row.FailureMessage
		}
	}
	turn.Sender = storedPerson(row.SenderIssuer, row.SenderSubject)
	turn.CancelledBy = storedPerson(row.CancelledByIssuer, row.CancelledBySubject)
	if row.TotalTokens != nil && row.InputTokens != nil && row.OutputTokens != nil {
		turn.Usage = &Usage{
			TotalTokens: *row.TotalTokens, InputTokens: *row.InputTokens, OutputTokens: *row.OutputTokens,
			ThoughtTokens: row.ThoughtTokens, CachedReadTokens: row.CachedReadTokens, CachedWriteTokens: row.CachedWriteTokens,
		}
	}
	return turn
}
