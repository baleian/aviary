package store

import (
	"context"
	_ "embed"
	"errors"
	"math"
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

// Listing asks for a page of sessions.
type Listing struct {
	// Owner, if not zero, lists only the owner's sessions.
	Owner Person
	// Ended, if not nil, lists only the sessions that have ended, or only
	// those that have not.
	Ended *bool
	// Called, if not nil, lists only the sessions that agents opened, or only
	// those that none did, also once the session that opened one is deleted.
	Called *bool
	// Search matches the title, the agent's or owner's name or an ID suffix.
	Search string
	// Statuses, if given, lists open sessions in any of these states.
	Statuses []string
	// Ownerless restricts a status listing to sessions opened without sign-in.
	Ownerless bool
	// Order is NewestFirst unless set.
	Order Order
	// Before is the ID of the last session of the page before, and BeforeAt
	// the time or BeforeTokens the tokens by which Order placed it, if either:
	// the page lists the sessions after it. Zero values list the first page.
	Before       uuid.UUID
	BeforeAt     time.Time
	BeforeTokens int64
	Limit        int
}

// Order is the order of a list of sessions.
type Order int

const (
	// NewestFirst goes by ID, which increases with creation time.
	NewestFirst Order = iota
	// LatestActiveFirst goes by ActiveAt.
	LatestActiveFirst
	// LongestInactiveFirst goes by ActiveAt too, the other way around.
	LongestInactiveFirst
	// LongestWaitingFirst goes by WaitingSince, and lists only the sessions
	// that wait for an answer.
	LongestWaitingFirst
	// MostTokensFirst goes by the total tokens of Usage less those that the
	// model read again from its cache.
	MostTokensFirst
)

// endOfTime comes after every time that a session was active.
var endOfTime = time.Date(9999, time.December, 31, 0, 0, 0, 0, time.UTC)

// Sessions returns a page of the sessions of the agents, as listing asks.
func (s *Store) Sessions(ctx context.Context, agents []uuid.UUID, listing Listing) ([]Session, error) {
	longest := listing.Order == LongestWaitingFirst
	if (longest || len(listing.Statuses) > 0) && listing.Ended != nil && *listing.Ended {
		return []Session{}, nil
	}
	switch listing.Order {
	case LongestWaitingFirst:
		return s.waitingSessions(ctx, agents, listing)
	case MostTokensFirst, LongestInactiveFirst:
		return s.sortedSessions(ctx, agents, listing)
	}
	active := listing.Order == LatestActiveFirst
	before := listing.Before
	if before == uuid.Nil {
		before = uuid.Max
	}
	activeBefore := listing.BeforeAt
	if active && activeBefore.IsZero() {
		activeBefore, before = endOfTime, uuid.Max
	}
	count := int32(listing.Limit)
	issuer, subject := listing.Owner.nullable()
	var rows []db.Session
	var err error
	switch owned := !listing.Owner.IsZero(); {
	case listing.Search != "" && len(listing.Statuses) == 0:
		// Keep matching names and titles even for a complete UUID. Other
		// formats accepted by uuid.Parse are not suffixes of a session ID.
		var fullID *uuid.UUID
		if id, err := uuid.Parse(listing.Search); err == nil && strings.EqualFold(id.String(), listing.Search) {
			fullID = &id
		}
		rows, err = s.queries.FindSessions(ctx, db.FindSessionsParams{
			AgentIds: agents, OwnerSubject: subject, OwnerIssuer: issuer, Ended: listing.Ended, Called: listing.Called,
			Search: listing.Search, FullID: fullID,
			Active: active, ActiveBefore: activeBefore, Before: before, Count: count,
		})
	case len(listing.Statuses) > 0:
		rows, err = s.queries.ListSessionsByStatus(ctx, db.ListSessionsByStatusParams{
			AgentIds: agents, OwnerSubject: subject, OwnerIssuer: issuer, Called: listing.Called,
			Statuses: listing.Statuses, Ownerless: listing.Ownerless, Search: listing.Search,
			Active: active, ActiveBefore: activeBefore, Before: before, Count: count,
		})
	case listing.Ended != nil && !*listing.Ended && active:
		rows, err = s.queries.ListOpenActiveSessions(ctx, db.ListOpenActiveSessionsParams{
			AgentIds: agents, OwnerSubject: subject, OwnerIssuer: issuer, Called: listing.Called,
			ActiveBefore: activeBefore, Before: before, Count: count,
		})
	case listing.Ended != nil && !*listing.Ended:
		rows, err = s.queries.ListOpenSessions(ctx, db.ListOpenSessionsParams{
			AgentIds: agents, OwnerSubject: subject, OwnerIssuer: issuer, Called: listing.Called, Before: before, Count: count,
		})
	case listing.Ended != nil && active && owned:
		rows, err = s.queries.ListOwnedEndedActiveSessions(ctx, db.ListOwnedEndedActiveSessionsParams{
			AgentIds: agents, OwnerSubject: subject, OwnerIssuer: issuer, Called: listing.Called,
			ActiveBefore: activeBefore, Before: before, Count: count,
		})
	case listing.Ended != nil && active:
		rows, err = s.queries.ListEndedActiveSessions(ctx, db.ListEndedActiveSessionsParams{
			AgentIds: agents, Called: listing.Called, ActiveBefore: activeBefore, Before: before, Count: count,
		})
	case listing.Ended != nil && owned:
		rows, err = s.queries.ListOwnedEndedSessions(ctx, db.ListOwnedEndedSessionsParams{
			AgentIds: agents, OwnerSubject: subject, OwnerIssuer: issuer, Called: listing.Called, Before: before, Count: count,
		})
	case listing.Ended != nil:
		rows, err = s.queries.ListEndedSessions(ctx, db.ListEndedSessionsParams{AgentIds: agents, Called: listing.Called, Before: before, Count: count})
	case active && owned:
		rows, err = s.queries.ListOwnedActiveSessions(ctx, db.ListOwnedActiveSessionsParams{
			AgentIds: agents, OwnerSubject: subject, OwnerIssuer: issuer, Called: listing.Called,
			ActiveBefore: activeBefore, Before: before, Count: count,
		})
	case active:
		rows, err = s.queries.ListActiveSessions(ctx, db.ListActiveSessionsParams{
			AgentIds: agents, Called: listing.Called, ActiveBefore: activeBefore, Before: before, Count: count,
		})
	case owned:
		rows, err = s.queries.ListOwnedSessions(ctx, db.ListOwnedSessionsParams{
			AgentIds: agents, OwnerSubject: subject, OwnerIssuer: issuer, Called: listing.Called, Before: before, Count: count,
		})
	default:
		rows, err = s.queries.ListSessions(ctx, db.ListSessionsParams{AgentIds: agents, Called: listing.Called, Before: before, Count: count})
	}
	if err != nil {
		return nil, err
	}
	return sessionsFrom(rows), nil
}

func (s *Store) waitingSessions(ctx context.Context, agents []uuid.UUID, listing Listing) ([]Session, error) {
	issuer, subject := listing.Owner.nullable()
	rows, err := s.queries.ListWaitingSessions(ctx, db.ListWaitingSessionsParams{
		AgentIds: agents, OwnerSubject: subject, OwnerIssuer: issuer, Called: listing.Called, Ownerless: listing.Ownerless, Search: listing.Search,
		WaitingAfter: listing.BeforeAt, After: listing.Before, Count: int32(listing.Limit),
	})
	if err != nil {
		return nil, err
	}
	sessions := make([]Session, len(rows))
	for i, row := range rows {
		sessions[i] = sessionFrom(row.Session)
		sessions[i].WaitingSince = row.WaitingSince
	}
	return sessions, nil
}

func (s *Store) sortedSessions(ctx context.Context, agents []uuid.UUID, listing Listing) ([]Session, error) {
	issuer, subject := listing.Owner.nullable()
	byTokens := listing.Order == MostTokensFirst
	tokens, cursor := listing.BeforeTokens, listing.Before
	if byTokens && cursor == uuid.Nil {
		tokens, cursor = math.MaxInt64, uuid.Max
	}
	rows, err := s.queries.ListSortedSessions(ctx, db.ListSortedSessionsParams{
		AgentIds: agents, OwnerSubject: subject, OwnerIssuer: issuer, Called: listing.Called,
		Open: listing.Ended == nil || !*listing.Ended, Ended: len(listing.Statuses) == 0 && (listing.Ended == nil || *listing.Ended),
		Statuses: listing.Statuses, Ownerless: listing.Ownerless, Search: listing.Search,
		ByTokens: byTokens, TokensBefore: tokens, ActiveAfter: listing.BeforeAt, CursorID: cursor, Count: int32(listing.Limit),
	})
	if err != nil {
		return nil, err
	}
	return sessionsFrom(rows), nil
}

// SpaceSessions returns those of the sessions that are of agents of the
// space, deleted ones too, newest first.
func (s *Store) SpaceSessions(ctx context.Context, space uuid.UUID, ids []uuid.UUID) ([]Session, error) {
	rows, err := s.queries.SpaceSessions(ctx, db.SpaceSessionsParams{Ids: ids, SpaceID: space})
	if err != nil {
		return nil, err
	}
	return sessionsFrom(rows), nil
}

// StatsScope restricts the counts to the selected agents and, with Mine,
// the caller's sessions. With Since, they include what was asked from then
// until Until, or until now. Starts, of which Since is the first, divide that.
type StatsScope struct {
	Caller       Person
	Mine         bool
	Since, Until *time.Time
	Starts       []time.Time
}

// RecentSession is the part of a session shown in an agent's history strip.
type RecentSession db.RecentSessionsRow

func (s *Store) RecentSessions(ctx context.Context, agents []uuid.UUID, scope StatsScope, perAgent int) ([]RecentSession, error) {
	rows, err := s.queries.RecentSessions(ctx, db.RecentSessionsParams{
		AgentIds: agents, Mine: scope.Mine,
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

// Stats are the counts of a scope at one point in time, with a bucket for
// each of its Starts.
type Stats struct {
	ObservedAt time.Time
	Agents     []AgentStats
	Buckets    []RequestStats
}

// AgentStats holds the counts for one agent, including zeros.
type AgentStats struct {
	db.SessionStatsRow
	Asked RequestStats
}

// RequestStats sums up requests and what they and the follow-ups of the same
// time took. Used reports that any of them told it.
type RequestStats db.RequestStatsRow

func (s *Store) SessionStats(ctx context.Context, agents []uuid.UUID, scope StatsScope) (Stats, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return Stats{}, err
	}
	defer tx.Rollback(ctx)
	q := s.queries.WithTx(tx)
	rows, err := q.SessionStats(ctx, db.SessionStatsParams{
		AgentIds: agents, Mine: scope.Mine,
		Issuer: scope.Caller.Issuer, Subject: scope.Caller.Subject,
		Since: scope.Since, Until: scope.Until,
	})
	if err != nil {
		return Stats{}, err
	}
	stats := Stats{Agents: make([]AgentStats, len(rows)), Buckets: make([]RequestStats, len(scope.Starts))}
	nth := make(map[uuid.UUID]int, len(rows))
	for i, row := range rows {
		stats.ObservedAt, stats.Agents[i].SessionStatsRow, nth[row.AgentID] = row.ObservedAt, row, i
	}
	if scope.Since == nil || len(rows) == 0 {
		return stats, tx.Commit(ctx)
	}
	// One plan for all values would read every request of the period to find
	// one person's. Compiling the query takes longer than it saves.
	if _, err := tx.Exec(ctx, "set local plan_cache_mode = force_custom_plan; set local jit = off"); err != nil {
		return Stats{}, err
	}
	until := stats.ObservedAt
	if scope.Until != nil {
		until = *scope.Until
	}
	asked, err := q.RequestStats(ctx, db.RequestStatsParams{
		AgentIds: agents, Mine: scope.Mine,
		Issuer: scope.Caller.Issuer, Subject: scope.Caller.Subject,
		Since: *scope.Since, Until: until, Starts: scope.Starts,
	})
	if err != nil {
		return Stats{}, err
	}
	for _, row := range asked {
		if i, ok := nth[row.AgentID]; ok {
			stats.Agents[i].Asked = RequestStats(row)
		} else if row.Bucket > 0 {
			stats.Buckets[row.Bucket-1] = RequestStats(row)
		}
	}
	return stats, tx.Commit(ctx)
}

// SetSessionTitle replaces the session's title. It does nothing if there is
// no such session.
func (s *Store) SetSessionTitle(ctx context.Context, id uuid.UUID, title string) error {
	return s.queries.SetSessionTitle(ctx, db.SetSessionTitleParams{ID: id, Title: title})
}

// EndSession ends the session for the reason, which is empty if a caller
// ends it, and returns it with its sandbox. A session that has already ended
// is returned unchanged. EndSession returns ErrNotFound if there is no such
// session, and ErrSessionBusy if it has an unfinished turn that is not
// quarantined.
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
// had been inactive since the given time.
func (s *Store) SessionInactiveBefore(ctx context.Context, id uuid.UUID, seq int, since time.Time) (bool, error) {
	return s.queries.SessionInactiveBefore(ctx, db.SessionInactiveBeforeParams{SessionID: id, Seq: int32(seq), Since: since})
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
		queries.DetachSessions, queries.DeleteSessionFiles, queries.DeleteSessionItems,
		queries.DeleteSessionMessages, queries.DeleteSessionTurns, queries.DeleteSession,
	} {
		if err := remove(ctx, id); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// SessionCleanup identifies a file or sandbox to remove.
type SessionCleanup = db.SessionCleanup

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

// SandboxSession holds only the fields used by sandbox maintenance.
type SandboxSession struct {
	ID         uuid.UUID
	ActiveAt   time.Time
	EndedAt    *time.Time
	UID, State string
	Version    int64
}

// Session supplies the recorded fields for a sandbox that needs attention.
func (r SandboxSession) Session(name string) Session {
	return Session{
		ID: r.ID, ActiveAt: r.ActiveAt, EndedAt: r.EndedAt,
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
	var id pgtype.UUID
	_, err = pgx.ForEachRow(rows, []any{
		&id, &r.ActiveAt, &r.EndedAt,
		&name, &r.UID, &r.Version, &r.State,
	}, func() error {
		r.ID = id.Bytes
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

func sessionsFrom(rows []db.Session) []Session {
	sessions := make([]Session, len(rows))
	for i, row := range rows {
		sessions[i] = sessionFrom(row)
	}
	return sessions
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
	session.Depth = int(row.Depth)
	session.Owner = storedPerson(row.OwnerIssuer, row.OwnerSubject)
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

type SessionHead struct {
	ID    uuid.UUID
	State string
}

// EndSandboxSleep returns the oldest unfinished turn if it released this reservation.
func (s *Store) EndSandboxSleep(ctx context.Context, sessionID uuid.UUID, uid string, until time.Time) (SessionHead, error) {
	row, err := s.queries.EndSandboxSleep(ctx, db.EndSandboxSleepParams{ID: sessionID, Uid: uid, Until: until})
	if errors.Is(err, pgx.ErrNoRows) {
		return SessionHead{}, nil
	}
	return SessionHead(row), err
}
