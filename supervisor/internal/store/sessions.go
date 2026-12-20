package store

import (
	"context"
	_ "embed"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"aviary/supervisor/internal/store/internal/db"
)

func (s *Store) Session(ctx context.Context, id uuid.UUID) (Session, error) {
	row, err := s.queries.GetSession(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	return sessionFrom(row), err
}

// SessionAgentIDs returns the space's current agents, restricted to the
// selected IDs if given. Duplicates and IDs outside the space have no effect.
func (s *Store) SessionAgentIDs(ctx context.Context, space uuid.UUID, selected []uuid.UUID) ([]uuid.UUID, error) {
	return s.queries.SessionAgentIDs(ctx, db.SessionAgentIDsParams{SpaceID: space, Selected: selected})
}

// Listing asks for a page of sessions, the newest first.
type Listing struct {
	// Owner, if not zero, lists only the owner's sessions.
	Owner Person
	// Ended, if not nil, lists only the sessions that have ended, or only
	// those that have not.
	Ended *bool
	// Search matches the title, the agent's or owner's name or an ID suffix.
	Search string
	// Statuses, if given, lists open sessions in any of these states.
	Statuses []string
	// Active lists the sessions by ActiveAt, the latest active first, rather
	// than by their IDs, which increase with creation time.
	Active bool
	// Before and ActiveBefore are the ID and, if Active, the ActiveAt of the
	// last session of the page before: the page lists the sessions after it.
	// Zero values list the first page.
	Before       uuid.UUID
	ActiveBefore time.Time
	Limit        int
}

// endOfTime comes after every time that a session was active.
var endOfTime = time.Date(9999, time.December, 31, 0, 0, 0, 0, time.UTC)

// Sessions returns a page of the sessions of the agents, as listing asks.
func (s *Store) Sessions(ctx context.Context, agents []uuid.UUID, listing Listing) ([]Session, error) {
	before := listing.Before
	if before == uuid.Nil {
		before = uuid.Max
	}
	activeBefore := listing.ActiveBefore
	if listing.Active && activeBefore.IsZero() {
		activeBefore, before = endOfTime, uuid.Max
	}
	count := int32(listing.Limit)
	issuer, subject := listing.Owner.nullable()
	var rows []db.Session
	var err error
	if len(listing.Statuses) > 0 && listing.Ended != nil && *listing.Ended {
		return []Session{}, nil
	}
	switch owned := !listing.Owner.IsZero(); {
	case listing.Search != "" && len(listing.Statuses) == 0:
		// Keep matching names and titles even for a complete UUID. Other
		// formats accepted by uuid.Parse are not suffixes of a session ID.
		var fullID *uuid.UUID
		if id, err := uuid.Parse(listing.Search); err == nil && strings.EqualFold(id.String(), listing.Search) {
			fullID = &id
		}
		rows, err = s.queries.FindSessions(ctx, db.FindSessionsParams{
			AgentIds: agents, OwnerSubject: subject, OwnerIssuer: issuer, Ended: listing.Ended,
			Search: listing.Search, FullID: fullID,
			Active: listing.Active, ActiveBefore: activeBefore, Before: before, Count: count,
		})
	case len(listing.Statuses) > 0:
		rows, err = s.queries.ListSessionsByStatus(ctx, db.ListSessionsByStatusParams{
			AgentIds: agents, OwnerSubject: subject, OwnerIssuer: issuer, Statuses: listing.Statuses, Search: listing.Search,
			Active: listing.Active, ActiveBefore: activeBefore, Before: before, Count: count,
		})
	case listing.Ended != nil && !*listing.Ended && listing.Active:
		rows, err = s.queries.ListOpenActiveSessions(ctx, db.ListOpenActiveSessionsParams{
			AgentIds: agents, OwnerSubject: subject, OwnerIssuer: issuer, ActiveBefore: activeBefore, Before: before, Count: count,
		})
	case listing.Ended != nil && !*listing.Ended:
		rows, err = s.queries.ListOpenSessions(ctx, db.ListOpenSessionsParams{
			AgentIds: agents, OwnerSubject: subject, OwnerIssuer: issuer, Before: before, Count: count,
		})
	case listing.Ended != nil && listing.Active && owned:
		rows, err = s.queries.ListOwnedEndedActiveSessions(ctx, db.ListOwnedEndedActiveSessionsParams{
			AgentIds: agents, OwnerSubject: subject, OwnerIssuer: issuer, ActiveBefore: activeBefore, Before: before, Count: count,
		})
	case listing.Ended != nil && listing.Active:
		rows, err = s.queries.ListEndedActiveSessions(ctx, db.ListEndedActiveSessionsParams{
			AgentIds: agents, ActiveBefore: activeBefore, Before: before, Count: count,
		})
	case listing.Ended != nil && owned:
		rows, err = s.queries.ListOwnedEndedSessions(ctx, db.ListOwnedEndedSessionsParams{
			AgentIds: agents, OwnerSubject: subject, OwnerIssuer: issuer, Before: before, Count: count,
		})
	case listing.Ended != nil:
		rows, err = s.queries.ListEndedSessions(ctx, db.ListEndedSessionsParams{AgentIds: agents, Before: before, Count: count})
	case listing.Active && owned:
		rows, err = s.queries.ListOwnedActiveSessions(ctx, db.ListOwnedActiveSessionsParams{
			AgentIds: agents, OwnerSubject: subject, OwnerIssuer: issuer, ActiveBefore: activeBefore, Before: before, Count: count,
		})
	case listing.Active:
		rows, err = s.queries.ListActiveSessions(ctx, db.ListActiveSessionsParams{
			AgentIds: agents, ActiveBefore: activeBefore, Before: before, Count: count,
		})
	case owned:
		rows, err = s.queries.ListOwnedSessions(ctx, db.ListOwnedSessionsParams{
			AgentIds: agents, OwnerSubject: subject, OwnerIssuer: issuer, Before: before, Count: count,
		})
	default:
		rows, err = s.queries.ListSessions(ctx, db.ListSessionsParams{AgentIds: agents, Before: before, Count: count})
	}
	if err != nil {
		return nil, err
	}
	sessions := make([]Session, len(rows))
	for i, row := range rows {
		sessions[i] = sessionFrom(row)
	}
	return sessions, nil
}

// StatsScope restricts the counts to the selected agents and, with Mine,
// the caller's sessions. AllAnswers allows answering other owners' requests.
type StatsScope struct {
	Caller           Person
	Mine, AllAnswers bool
	Since, Until     *time.Time
}

// RecentSession is the part of a session shown in an agent's history strip.
type RecentSession db.RecentSessionsRow

func (s *Store) RecentSessions(ctx context.Context, agents []uuid.UUID, scope StatsScope, perAgent int) ([]RecentSession, error) {
	rows, err := s.queries.RecentSessions(ctx, db.RecentSessionsParams{
		AgentIds: agents, Mine: scope.Mine, AllAnswers: scope.AllAnswers,
		Issuer: scope.Caller.Issuer, Subject: scope.Caller.Subject, PerAgent: int32(perAgent),
	})
	if err != nil {
		return nil, err
	}
	recent := make([]RecentSession, len(rows))
	for i, row := range rows {
		recent[i] = RecentSession(row)
	}
	return recent, nil
}

// AgentStats holds the counts for one agent, including zeros.
type AgentStats db.SessionStatsRow

func (s *Store) SessionStats(ctx context.Context, agents []uuid.UUID, scope StatsScope) ([]AgentStats, error) {
	rows, err := s.queries.SessionStats(ctx, db.SessionStatsParams{
		AgentIds: agents, Mine: scope.Mine, AllAnswers: scope.AllAnswers,
		Issuer: scope.Caller.Issuer, Subject: scope.Caller.Subject,
		Since: scope.Since, Until: scope.Until,
	})
	if err != nil {
		return nil, err
	}
	stats := make([]AgentStats, len(rows))
	for i, row := range rows {
		stats[i] = AgentStats(row)
	}
	return stats, nil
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
	return s.endSession(ctx, id, reason, nil)
}

// ExpireSession ends the session as expired unless it has been active since
// lastActive, in which case it returns the session unchanged.
func (s *Store) ExpireSession(ctx context.Context, id uuid.UUID, lastActive time.Time) (Session, error) {
	return s.endSession(ctx, id, EndExpired, &lastActive)
}

func (s *Store) endSession(ctx context.Context, id uuid.UUID, reason string, lastActive *time.Time) (Session, error) {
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
	if row.EndedAt != nil || lastActive != nil && row.ActiveAt.After(*lastActive) {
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

// SessionInactiveBefore reports whether, just before turn seq, the session
// had been inactive since the given time. Opening a fork counts as activity.
func (s *Store) SessionInactiveBefore(ctx context.Context, id uuid.UUID, seq int, since time.Time) (bool, error) {
	return s.queries.SessionInactiveBefore(ctx, db.SessionInactiveBeforeParams{SessionID: id, Seq: int32(seq), Since: since})
}

// SessionFile is a file that a message of a session named, and the space of
// its agent.
type SessionFile struct {
	ID      uuid.UUID
	SpaceID uuid.UUID
}

// DeleteSession removes the record of an ended session and queues its
// external resources for deletion in the same transaction. Sessions that
// its agent opened stay, without it as their parent or root.
func (s *Store) DeleteSession(ctx context.Context, id uuid.UUID) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	queries := s.queries.WithTx(tx)
	row, err := queries.LockSession(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if row.EndedAt == nil {
		return ErrSessionOpen
	}
	for _, remove := range []func(context.Context, uuid.UUID) error{
		queries.DeleteSessionFiles, queries.DeleteSessionItems, queries.DeleteSessionMessages, queries.DeleteSessionTurns,
		func(ctx context.Context, id uuid.UUID) error { return queries.OrphanSessions(ctx, &id) },
		func(ctx context.Context, id uuid.UUID) error { return queries.UprootSessions(ctx, &id) },
		queries.DeleteSession,
	} {
		if err := remove(ctx, id); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// SessionCleanup identifies a file or the sandbox and snapshot to remove.
type SessionCleanup = db.SessionCleanup

// ForkCleanup lists only resources created by a fork. Tag is temporary
// even when the new session was committed.
type ForkCleanup struct {
	SessionID, SpaceID       uuid.UUID
	Tag, Sandbox, SandboxUID string
	// SourceTag identifies an unconfirmed creation. Unlike Tag, it may
	// belong to the parent and must never authorize deletion of a tag.
	SourceTag string
	Files     []SessionFile
}

// QueueForkCleanup returns the first attempt at removing the resources.
// A lost COMMIT reply can make a successful fork look like a failure.
func (s *Store) QueueForkCleanup(ctx context.Context, source uuid.UUID, left ForkCleanup, retry time.Duration) ([]SessionCleanup, error) {
	params := db.QueueForkCleanupParams{
		SessionID: left.SessionID, SpaceID: left.SpaceID, Tag: left.Tag, Seconds: retry.Seconds(),
	}
	if left.SandboxUID != "" {
		// ForkSession holds the source lock through COMMIT. Wait for that
		// transaction to end, then read the child with a fresh snapshot.
		// Only the original attempt can create this child ID.
		if _, err := s.queries.LockSession(ctx, source); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}
	if left.SandboxUID != "" || left.SourceTag != "" {
		if _, err := s.Session(ctx, left.SessionID); errors.Is(err, ErrNotFound) {
			params.Sandbox, params.Uid = left.Sandbox, left.SandboxUID
			params.ForkSource = left.SourceTag
			for _, file := range left.Files {
				params.Spaces = append(params.Spaces, file.SpaceID)
				params.Files = append(params.Files, file.ID)
			}
		} else if err != nil {
			return nil, err
		}
	}
	if params.Uid == "" && params.Tag == "" && params.ForkSource == "" {
		return nil, nil
	}
	return s.queries.QueueForkCleanup(ctx, params)
}

// IdentifyForkSandbox binds all future attempts to the actor we observed.
func (s *Store) IdentifyForkSandbox(ctx context.Context, id int64, name, uid string) (SessionCleanup, error) {
	item, err := s.queries.IdentifyForkSandbox(ctx, db.IdentifyForkSandboxParams{ID: id, Name: name, Uid: uid})
	if errors.Is(err, pgx.ErrNoRows) {
		return SessionCleanup{}, ErrChanged
	}
	return item, err
}

// QueueLateSandbox keeps a newly created actor for cleanup if its session
// ended or disappeared while the create was in flight.
func (s *Store) QueueLateSandbox(ctx context.Context, session uuid.UUID, atespace, name, uid string) error {
	return s.queries.QueueLateSandbox(ctx, db.QueueLateSandboxParams{
		SessionID: session, Atespace: atespace, Name: name, Uid: uid,
	})
}

// ClaimSessionCleanup takes up to limit deletions for one session, or for
// any session if id is nil. Unfinished work becomes available again after retry.
func (s *Store) ClaimSessionCleanup(ctx context.Context, id *uuid.UUID, limit int, retry time.Duration) ([]SessionCleanup, error) {
	return s.queries.ClaimSessionCleanup(ctx, db.ClaimSessionCleanupParams{
		SessionID: id, Max: int32(limit), Seconds: retry.Seconds(),
	})
}

// FinishSessionCleanup forgets the deletions that succeeded.
func (s *Store) FinishSessionCleanup(ctx context.Context, ids []int64) error {
	return s.queries.FinishSessionCleanup(ctx, ids)
}

// KeepSnapshot records that the tag with the ID keeps the snapshot of the
// ended session's sandbox, for kept from now.
func (s *Store) KeepSnapshot(ctx context.Context, id uuid.UUID, tag string, kept time.Duration) error {
	return s.queries.KeepSnapshot(ctx, db.KeepSnapshotParams{ID: id, Snapshot: tag, Seconds: kept.Seconds()})
}

// KeptSnapshot is the snapshot of a session's sandbox that is kept, as the
// ID of the tag that holds it.
type KeptSnapshot struct {
	SessionID uuid.UUID
	Snapshot  string
}

// ExpiredSnapshots returns up to limit snapshots that are no longer kept, the
// longest expired first.
func (s *Store) ExpiredSnapshots(ctx context.Context, limit int) ([]KeptSnapshot, error) {
	rows, err := s.queries.ListExpiredSnapshots(ctx, int32(limit))
	if err != nil {
		return nil, err
	}
	expired := make([]KeptSnapshot, len(rows))
	for i, row := range rows {
		expired[i] = KeptSnapshot{SessionID: row.ID, Snapshot: row.Snapshot}
	}
	return expired, nil
}

// ForgetSnapshot removes the snapshot from the session, unless the session
// has another one by now.
func (s *Store) ForgetSnapshot(ctx context.Context, kept KeptSnapshot) error {
	return s.queries.ForgetSnapshot(ctx, db.ForgetSnapshotParams{ID: kept.SessionID, Snapshot: kept.Snapshot})
}

// SessionFiles returns the files that the messages of the session's turns
// named.
func (s *Store) SessionFiles(ctx context.Context, id uuid.UUID) ([]SessionFile, error) {
	named, err := s.queries.ListSessionFiles(ctx, id)
	if err != nil {
		return nil, err
	}
	files := make([]SessionFile, len(named))
	for i, file := range named {
		files[i] = SessionFile{ID: file.ID, SpaceID: file.SpaceID}
	}
	return files, nil
}

// Fork is a session that goes on from the last turn of another.
type Fork struct {
	ID uuid.UUID
	// Seq is the other session's last turn, as ForkPoint returned it.
	Seq int
	// Sandbox is the fork's sandbox, which is asleep.
	Sandbox    string
	SandboxUID string
	// Owner owns the fork where callers sign in.
	Owner Person
	// Title is the fork's title, or nil for the other session's.
	Title *string
	// Files pairs each file that the other session's messages named with its
	// copy, which the fork's messages name instead.
	Files map[uuid.UUID]uuid.UUID
}

// ForkPoint returns the seq of the last turn of a session, from which the
// session can be forked now. It returns ErrNotFound if there is no such
// session, ErrSessionBusy if one of its turns has not ended.
func (s *Store) ForkPoint(ctx context.Context, id uuid.UUID) (int, error) {
	if _, err := s.Session(ctx, id); err != nil {
		return 0, err
	}
	return forkPoint(ctx, s.queries, id)
}

func forkPoint(ctx context.Context, queries *db.Queries, id uuid.UUID) (int, error) {
	point, err := queries.ForkPoint(ctx, id)
	if err != nil {
		return 0, err
	}
	if point.Unfinished > 0 {
		return 0, ErrSessionBusy
	}
	return int(point.Seq), nil
}

// ForkSession opens the fork of the session with the ID: a session of its
// agent, with fork.Title or its title, its usage, copies of its turns with
// what was said in them, and the MCP servers that it turned on or off. It returns
// ErrNotFound if there is no such session, and ErrSessionBusy if it has had a
// turn since fork.Seq.
func (s *Store) ForkSession(ctx context.Context, id uuid.UUID, fork Fork) (Session, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Session{}, err
	}
	defer tx.Rollback(ctx)
	queries := s.queries.WithTx(tx)
	// The lock keeps messages out of the session, and the session's record in
	// place, until the fork is open.
	if _, err := queries.LockSession(ctx, id); errors.Is(err, pgx.ErrNoRows) {
		return Session{}, ErrNotFound
	} else if err != nil {
		return Session{}, err
	}
	seq, err := forkPoint(ctx, queries, id)
	if err == nil && seq != fork.Seq {
		err = ErrSessionBusy
	}
	if err != nil {
		return Session{}, err
	}
	turns, err := queries.ListTurnIDs(ctx, db.ListTurnIDsParams{SessionID: id, Seq: int32(seq)})
	if err != nil {
		return Session{}, err
	}
	copies := make([]uuid.UUID, len(turns))
	for i := range copies {
		if copies[i], err = uuid.NewV7(); err != nil {
			return Session{}, err
		}
	}
	params := db.CreateForkParams{ID: fork.ID, Sandbox: fork.Sandbox, Uid: fork.SandboxUID, Title: fork.Title, Source: id}
	params.OwnerIssuer, params.OwnerSubject = fork.Owner.nullable()
	created, err := queries.CreateFork(ctx, params)
	if err != nil {
		return Session{}, err
	}
	if err := queries.CopyTurns(ctx, db.CopyTurnsParams{SessionID: fork.ID, FromIds: turns, ToIds: copies}); err != nil {
		return Session{}, err
	}
	var files, copied []uuid.UUID
	for file, to := range fork.Files {
		files, copied = append(files, file), append(copied, to)
	}
	err = queries.CopyTurnMessages(ctx, db.CopyTurnMessagesParams{
		FromIds: turns, ToIds: copies, FromFiles: files, ToFiles: copied, FilePath: FilePath,
	})
	if err != nil {
		return Session{}, err
	}
	if err := queries.CopyTurnItems(ctx, db.CopyTurnItemsParams{FromIds: turns, ToIds: copies}); err != nil {
		return Session{}, err
	}
	err = queries.CopyFiles(ctx, db.CopyFilesParams{FromIds: files, ToIds: copied, FromTurns: turns, ToTurns: copies})
	if err != nil {
		return Session{}, err
	}
	err = queries.CopySessionMcpServers(ctx, db.CopySessionMcpServersParams{ToSession: fork.ID, FromSession: id})
	if err != nil {
		return Session{}, err
	}
	return sessionFrom(created), tx.Commit(ctx)
}

// McpServerName is the ID and the name of an MCP server.
type McpServerName struct {
	ID   uuid.UUID
	Name string
}

// SessionMcpServers returns, for each of the sessions that has not ended,
// the MCP servers on for its next turns: those of its agent that it did not
// turn off, and those that it turned on, in the order of the servers.
func (s *Store) SessionMcpServers(ctx context.Context, sessionIDs []uuid.UUID) (map[uuid.UUID][]McpServerName, error) {
	rows, err := s.queries.ListSessionMcpServers(ctx, sessionIDs)
	if err != nil {
		return nil, err
	}
	on := map[uuid.UUID][]McpServerName{}
	for _, row := range rows {
		on[row.SessionID] = append(on[row.SessionID], McpServerName{ID: row.ID, Name: row.Name})
	}
	return on, nil
}

// SetSessionMcpServer turns an MCP server of the space of the session's
// agent on or off for the session's next turns. A server that the session
// turns as its agent has it follows the agent again. It returns ErrNotFound
// if there is no such session, ErrNoMcpServer if the server is not in the
// agent's space, and ErrSessionEnded if the session has ended.
func (s *Store) SetSessionMcpServer(ctx context.Context, sessionID, serverID uuid.UUID, enabled bool) error {
	return s.changeSessionMcpServers(ctx, sessionID, func(queries *db.Queries) error {
		bound, err := queries.SessionMcpServerBound(ctx, db.SessionMcpServerBoundParams{SessionID: sessionID, McpServerID: serverID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoMcpServer
		}
		if err != nil {
			return err
		}
		if bound == enabled {
			return queries.ClearSessionMcpServer(ctx, db.ClearSessionMcpServerParams{SessionID: sessionID, McpServerID: serverID})
		}
		return queries.SetSessionMcpServer(ctx, db.SetSessionMcpServerParams{SessionID: sessionID, McpServerID: serverID, Enabled: enabled})
	})
}

// ResetSessionMcpServers gives the session's next turns its agent's MCP
// servers again. It returns ErrNotFound if there is no such session, and
// ErrSessionEnded if the session has ended.
func (s *Store) ResetSessionMcpServers(ctx context.Context, sessionID uuid.UUID) error {
	return s.changeSessionMcpServers(ctx, sessionID, func(queries *db.Queries) error {
		return queries.ClearSessionMcpServers(ctx, sessionID)
	})
}

// changeSessionMcpServers makes the change to the MCP servers of the session
// while the session is locked, so that it does not end meanwhile.
func (s *Store) changeSessionMcpServers(ctx context.Context, sessionID uuid.UUID, change func(*db.Queries) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	queries := s.queries.WithTx(tx)
	row, err := queries.LockSession(ctx, sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if row.EndedAt != nil {
		return ErrSessionEnded
	}
	if err := change(queries); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// SetSandbox attaches a newly created actor only to a session without one.
func (s *Store) SetSandbox(ctx context.Context, sessionID uuid.UUID, name, uid string) (bool, error) {
	if name == "" || uid == "" {
		return false, ErrChanged
	}
	changed, err := s.queries.SetSandbox(ctx, db.SetSandboxParams{ID: sessionID, Name: name, Uid: uid})
	return changed == 1, err
}

// ClearSandbox cannot detach an actor under a granted execution. Read the
// turns after acquiring the session lock so a concurrent grant is visible.
func (s *Store) ClearSandbox(ctx context.Context, sessionID uuid.UUID, name, uid string) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	q := s.queries.WithTx(tx)
	if _, err := q.LockSession(ctx, sessionID); errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	changed, err := q.ClearSandbox(ctx, db.ClearSandboxParams{ID: sessionID, Name: name, Uid: uid})
	if err != nil || changed == 0 {
		return false, err
	}
	return true, tx.Commit(ctx)
}

// SetSandboxState records observations in Substrate's version order within a UID.
func (s *Store) SetSandboxState(ctx context.Context, sessionID uuid.UUID, uid string, version int64, state string) error {
	if version <= 0 || (state != SandboxAwake && state != SandboxAsleep) {
		return ErrChanged
	}
	return s.queries.SetSandboxState(ctx, db.SetSandboxStateParams{ID: sessionID, Uid: uid, Version: version, State: state})
}

func (s *Store) LoseSandbox(ctx context.Context, sessionID uuid.UUID, uid string) error {
	return s.queries.LoseSandbox(ctx, db.LoseSandboxParams{ID: sessionID, Uid: uid})
}

//go:embed sandboxes.sql
var listSandboxes string

// SandboxSession holds only the fields used by sandbox maintenance,
// including those needed to keep the snapshot of an ended session.
type SandboxSession struct {
	ID, AgentID uuid.UUID
	ActiveAt    time.Time
	EndedAt     *time.Time
	Snapshot    string
	UID, State  string
	Version     int64
}

// Session supplies the recorded fields for a sandbox that needs attention.
func (r SandboxSession) Session(name string) Session {
	return Session{
		ID: r.ID, AgentID: r.AgentID, ActiveAt: r.ActiveAt, EndedAt: r.EndedAt, Snapshot: r.Snapshot,
		Sandbox: name, SandboxUID: r.UID, SandboxState: r.State, SandboxVersion: r.Version,
	}
}

// SessionsWithSandbox indexes the sessions by sandbox name, including
// those that ended before their sandbox could be deleted.
func (s *Store) SessionsWithSandbox(ctx context.Context) (map[string]SandboxSession, error) {
	rows, err := s.pool.Query(ctx, listSandboxes)
	if err != nil {
		return nil, err
	}
	sessions := make(map[string]SandboxSession)
	var r SandboxSession
	var name string
	var id, agent pgtype.UUID
	_, err = pgx.ForEachRow(rows, []any{
		&id, &agent, &r.ActiveAt, &r.EndedAt, &r.Snapshot,
		&name, &r.UID, &r.Version, &r.State,
	}, func() error {
		r.ID, r.AgentID = id.Bytes, agent.Bytes
		sessions[name] = r
		return nil
	})
	if err != nil {
		return nil, err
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
	SessionID           uuid.UUID
	Sandbox, SandboxUID string
	// Idle is how long ago the session's last turn ended, or its running
	// turn began to wait for a person, or its sandbox's use ended, whichever
	// is latest.
	Idle time.Duration
}

// IdleSandboxes returns up to limit sessions whose sandboxes are recorded
// awake and that have no unfinished turn, the longest idle first. A session
// waiting only for a person is idle too, even with turns queued behind it.
// A pending answer, replay or stop still needs the sandbox.
// A sandbox that UseSandbox records in use is not idle until its use ends.
func (s *Store) IdleSandboxes(ctx context.Context, limit int) ([]IdleSandbox, error) {
	return s.idleSandboxes(ctx, limit, false, Person{})
}

// ReclaimableSandboxes also includes awake sandboxes whose signed-in
// sender is queued but has no placement reservation. With a sender, only
// that sender's idle waits can free one of their places.
func (s *Store) ReclaimableSandboxes(ctx context.Context, limit int, sender Person) ([]IdleSandbox, error) {
	return s.idleSandboxes(ctx, limit, true, sender)
}

func (s *Store) idleSandboxes(ctx context.Context, limit int, pressure bool, sender Person) ([]IdleSandbox, error) {
	rows, err := s.queries.IdleSandboxes(ctx, db.IdleSandboxesParams{Max: int32(limit), Pressure: pressure, Issuer: sender.Issuer, Subject: sender.Subject})
	if err != nil {
		return nil, err
	}
	idle := make([]IdleSandbox, len(rows))
	for i, row := range rows {
		idle[i] = IdleSandbox{SessionID: row.ID, Sandbox: row.Sandbox, SandboxUID: row.SandboxUid, Idle: seconds(row.Idle)}
	}
	return idle, nil
}

func sessionFrom(row db.Session) Session {
	session := Session{
		ID: row.ID, AgentID: row.AgentID, Title: row.Title, CreatedAt: row.CreatedAt, ActiveAt: row.ActiveAt, EndedAt: row.EndedAt,
		Usage: Usage{
			TotalTokens: row.TotalTokens, InputTokens: row.InputTokens, OutputTokens: row.OutputTokens,
			ThoughtTokens: row.ThoughtTokens, CachedReadTokens: row.CachedReadTokens, CachedWriteTokens: row.CachedWriteTokens,
		},
	}
	if row.EndReason != nil {
		session.EndReason = *row.EndReason
	}
	if row.Sandbox != nil {
		session.Sandbox = *row.Sandbox
		session.SandboxUID = *row.SandboxUid
		session.SandboxVersion = row.SandboxVersion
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
	if row.ForkedFrom != nil {
		session.ForkedFrom = *row.ForkedFrom
	}
	if row.Snapshot != nil {
		session.Snapshot, session.SnapshotUntil = *row.Snapshot, row.SnapshotUntil
	}
	session.Depth = int(row.Depth)
	if row.OwnerIssuer != nil && row.OwnerSubject != nil {
		session.Owner = Person{Issuer: *row.OwnerIssuer, Subject: *row.OwnerSubject}
	}
	return session
}

// UseSandbox reserves an actor for workspace use unless a suspension won.
func (s *Store) UseSandbox(ctx context.Context, sessionID uuid.UUID, uid string, used time.Duration) (bool, error) {
	token, err := s.ReserveWorkspace(ctx, Person{}, sessionID, uid, 0, used)
	return token != uuid.Nil, err
}

// BeginSandboxSleep returns a reservation expiring at the returned time,
// or zero if the actor is no longer idle.
func (s *Store) BeginSandboxSleep(ctx context.Context, sessionID uuid.UUID, uid string, lease time.Duration) (time.Time, error) {
	return s.beginSandboxSleep(ctx, sessionID, uid, lease, false)
}

// BeginReclaim checks the queue and placement reservation again under
// the same session lock that placement takes.
func (s *Store) BeginReclaim(ctx context.Context, sessionID uuid.UUID, uid string, lease time.Duration) (time.Time, error) {
	return s.beginSandboxSleep(ctx, sessionID, uid, lease, true)
}

func (s *Store) beginSandboxSleep(ctx context.Context, sessionID uuid.UUID, uid string, lease time.Duration, pressure bool) (time.Time, error) {
	// Read the queue in a new statement after locking the session. A
	// concurrent CreateTurn may commit while we wait for that lock.
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return time.Time{}, err
	}
	defer tx.Rollback(ctx)
	q := s.queries.WithTx(tx)
	if _, err := q.LockSession(ctx, sessionID); errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, nil
	} else if err != nil {
		return time.Time{}, err
	}
	until, err := q.BeginSandboxSleep(ctx, db.BeginSandboxSleepParams{ID: sessionID, Uid: uid, Seconds: lease.Seconds(), Pressure: pressure})
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return *until, tx.Commit(ctx)
}

// EndSandboxSleep releases this reservation and reports whether a queued
// turn may now be eligible for dispatch.
func (s *Store) EndSandboxSleep(ctx context.Context, sessionID uuid.UUID, uid string, until time.Time) (bool, error) {
	queued, err := s.queries.EndSandboxSleep(ctx, db.EndSandboxSleepParams{ID: sessionID, Uid: uid, Until: until})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return queued, err
}
