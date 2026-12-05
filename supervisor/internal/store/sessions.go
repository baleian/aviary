package store

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"aviary/supervisor/internal/store/internal/db"
)

func (s *Store) Session(ctx context.Context, id uuid.UUID) (Session, error) {
	row, err := s.queries.GetSession(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	return sessionFrom(row), err
}

// Sessions returns up to limit sessions of the agent with IDs below before,
// newest first. IDs increase with creation time.
func (s *Store) Sessions(ctx context.Context, agentID, before uuid.UUID, limit int) ([]Session, error) {
	rows, err := s.queries.ListSessions(ctx, db.ListSessionsParams{AgentID: agentID, Before: before, Count: int32(limit)})
	if err != nil {
		return nil, err
	}
	sessions := make([]Session, len(rows))
	for i, row := range rows {
		sessions[i] = sessionFrom(row)
	}
	return sessions, nil
}

// OwnedSessions returns up to limit sessions of the agent that the owner
// owns, with IDs below before, newest first.
func (s *Store) OwnedSessions(ctx context.Context, agentID uuid.UUID, owner Person, before uuid.UUID, limit int) ([]Session, error) {
	params := db.ListOwnedSessionsParams{AgentID: agentID, Before: before, Count: int32(limit)}
	params.OwnerIssuer, params.OwnerSubject = owner.nullable()
	rows, err := s.queries.ListOwnedSessions(ctx, params)
	if err != nil {
		return nil, err
	}
	sessions := make([]Session, len(rows))
	for i, row := range rows {
		sessions[i] = sessionFrom(row)
	}
	return sessions, nil
}

// SetSessionTitle replaces the session's title. It does nothing if there is
// no such session.
func (s *Store) SetSessionTitle(ctx context.Context, id uuid.UUID, title string) error {
	return s.queries.SetSessionTitle(ctx, db.SetSessionTitleParams{ID: id, Title: title})
}

// EndSession ends the session for the reason, which is empty if a caller
// ends it, and returns it with its sandbox. A session that has already ended
// is returned unchanged. EndSession returns ErrNotFound if there is no such
// session, and ErrSessionBusy if it has an unfinished turn.
func (s *Store) EndSession(ctx context.Context, id uuid.UUID, reason string) (Session, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Session{}, err
	}
	defer tx.Rollback(ctx)
	queries := s.queries.WithTx(tx)
	// Lock the session before checking its turns, so that a concurrent
	// message either has added its turn or finds the session ended.
	row, err := queries.LockSession(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	if err != nil {
		return Session{}, err
	}
	if row.EndedAt != nil {
		return sessionFrom(row), nil
	}
	row, err = queries.EndSession(ctx, db.EndSessionParams{ID: id, Reason: reason})
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, ErrSessionBusy
	}
	if err != nil {
		return Session{}, err
	}
	return sessionFrom(row), tx.Commit(ctx)
}

// SetSandbox changes the session's sandbox from from to to, where "" means
// none. A sandbox that is set is recorded asleep, since sandboxes are
// created asleep. It is a compare-and-swap: it reports false and changes
// nothing if the session's sandbox is not from, as when another Supervisor
// has changed it meanwhile, or if there is no such session.
func (s *Store) SetSandbox(ctx context.Context, sessionID uuid.UUID, from, to string) (bool, error) {
	changed, err := s.queries.SetSandbox(ctx, db.SetSandboxParams{ID: sessionID, Sandbox: to, Was: from})
	return changed == 1, err
}

// SetSandboxState records that the session's sandbox is awake, asleep or
// lost. It changes nothing if the session's sandbox is not the named one, as
// when the sandbox was deleted meanwhile.
func (s *Store) SetSandboxState(ctx context.Context, sessionID uuid.UUID, sandbox, state string) error {
	return s.queries.SetSandboxState(ctx, db.SetSandboxStateParams{ID: sessionID, Sandbox: sandbox, State: state})
}

// SessionsWithSandbox returns the sessions that have a sandbox, in no
// particular order. Sessions that have ended are among them.
func (s *Store) SessionsWithSandbox(ctx context.Context) ([]Session, error) {
	rows, err := s.queries.ListSessionsWithSandbox(ctx)
	if err != nil {
		return nil, err
	}
	sessions := make([]Session, len(rows))
	for i, row := range rows {
		sessions[i] = sessionFrom(row)
	}
	return sessions, nil
}

// SandboxCounts returns the number of sandboxes in each state, keyed by
// state. It counts the sandboxes of the sessions that have not ended. A
// state without sandboxes may be absent from the map.
func (s *Store) SandboxCounts(ctx context.Context) (map[string]int, error) {
	rows, err := s.queries.CountSandboxes(ctx)
	if err != nil {
		return nil, err
	}
	counts := make(map[string]int, len(rows))
	for _, row := range rows {
		if row.State != nil {
			counts[*row.State] = int(row.Sandboxes)
		}
	}
	return counts, nil
}

// IdleSandbox is the awake sandbox of a session that has no unfinished turn,
// or whose running turn waits for a person and is not asked to stop.
type IdleSandbox struct {
	SessionID uuid.UUID
	Sandbox   string
	// Idle is how long ago the session's last turn ended, or its running
	// turn began to wait for a person.
	Idle time.Duration
}

// IdleSandboxes returns up to limit sessions whose sandboxes are recorded
// awake and that have no unfinished turn, the longest idle first. A session
// whose running turn waits for a person is idle too, since the turn began to
// wait, unless the turn is asked to stop: also with turns queued behind it.
func (s *Store) IdleSandboxes(ctx context.Context, limit int) ([]IdleSandbox, error) {
	rows, err := s.queries.IdleSandboxes(ctx, int32(limit))
	if err != nil {
		return nil, err
	}
	idle := make([]IdleSandbox, len(rows))
	for i, row := range rows {
		idle[i] = IdleSandbox{SessionID: row.ID, Sandbox: row.Sandbox, Idle: seconds(row.Idle)}
	}
	return idle, nil
}

func sessionFrom(row db.Session) Session {
	session := Session{
		ID: row.ID, AgentID: row.AgentID, Title: row.Title, CreatedAt: row.CreatedAt, EndedAt: row.EndedAt,
	}
	if row.EndReason != nil {
		session.EndReason = *row.EndReason
	}
	if row.Sandbox != nil {
		session.Sandbox = *row.Sandbox
	}
	if row.SandboxState != nil {
		session.SandboxState = *row.SandboxState
	}
	if row.ParentID != nil {
		session.Parent = *row.ParentID
	}
	if row.RootID != nil {
		session.Root = *row.RootID
	}
	session.Depth = int(row.Depth)
	if row.OwnerIssuer != nil && row.OwnerSubject != nil {
		session.Owner = Person{Issuer: *row.OwnerIssuer, Subject: *row.OwnerSubject}
	}
	return session
}
