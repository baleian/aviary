package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/events"
	"aviary/supervisor/store"
)

// announcing is a Store that announces every session changed through it,
// directly, through its turns, or through the MCP servers of its next turns,
// so that the Supervisors can send the session to the clients that watch it.
// Two changes are not announced because another follows at once: dispatching
// a turn, which is then followed, and recording how its harness finished,
// after which the turn ends.
type announcing struct {
	store.Store
	events *events.Streams
}

// changed announces the session. If that fails, clients see the change when
// they read the session again.
func (a announcing) changed(ctx context.Context, sessionID uuid.UUID) {
	if err := a.events.AnnounceChange(ctx, sessionID); err != nil {
		slog.ErrorContext(ctx, "announce session change", "session", sessionID, "error", err)
	}
}

// turnChanged announces the turn's session.
func (a announcing) turnChanged(ctx context.Context, turnID uuid.UUID) {
	turn, err := a.Turn(ctx, turnID)
	if err != nil {
		slog.ErrorContext(ctx, "read changed turn", "turn", turnID, "error", err)
		return
	}
	a.changed(ctx, turn.SessionID)
}

// serversChanged makes the change, and announces the agents' sessions that
// have not ended and whose MCP servers it changed.
func (a announcing) serversChanged(ctx context.Context, agentIDs []uuid.UUID, change func() error) error {
	sessions, err := a.OpenSessions(ctx, agentIDs)
	if err != nil {
		return err
	}
	before, err := a.SessionMcpServers(ctx, sessions)
	if err != nil {
		return err
	}
	if err := change(); err != nil {
		return err
	}
	after, err := a.SessionMcpServers(ctx, sessions)
	if err != nil {
		slog.ErrorContext(ctx, "read the MCP servers of changed sessions", "error", err)
		return nil
	}
	for _, session := range sessions {
		if !slices.Equal(before[session], after[session]) {
			a.changed(ctx, session)
		}
	}
	return nil
}

func (a announcing) ReplaceAgent(ctx context.Context, agent store.Agent) (store.Agent, error) {
	var replaced store.Agent
	err := a.serversChanged(ctx, []uuid.UUID{agent.ID}, func() (err error) {
		replaced, err = a.Store.ReplaceAgent(ctx, agent)
		return err
	})
	return replaced, err
}

func (a announcing) DeleteAgent(ctx context.Context, id uuid.UUID) (store.Agent, []store.Session, error) {
	agent, ended, err := a.Store.DeleteAgent(ctx, id)
	for _, session := range ended {
		a.changed(ctx, session.ID)
	}
	return agent, ended, err
}

func (a announcing) DeleteMcpServer(ctx context.Context, id uuid.UUID) error {
	server, err := a.McpServer(ctx, id)
	if err != nil {
		return err
	}
	// A session of any of the project's agents can have turned the server on.
	agents, err := a.Agents(ctx, server.ProjectID)
	if err != nil {
		return err
	}
	agentIDs := make([]uuid.UUID, len(agents))
	for i, agent := range agents {
		agentIDs[i] = agent.ID
	}
	return a.serversChanged(ctx, agentIDs, func() error { return a.Store.DeleteMcpServer(ctx, id) })
}

func (a announcing) CreateSession(ctx context.Context, agentID, by uuid.UUID, title string, mcp map[uuid.UUID]bool) (store.Session, error) {
	session, err := a.Store.CreateSession(ctx, agentID, by, title, mcp)
	if err == nil {
		a.changed(ctx, session.ID)
	}
	return session, err
}

func (a announcing) SetSessionMcpServer(ctx context.Context, sessionID, serverID uuid.UUID, enabled bool) (store.Session, error) {
	session, err := a.Store.SetSessionMcpServer(ctx, sessionID, serverID, enabled)
	if err == nil {
		a.changed(ctx, sessionID)
	}
	return session, err
}

func (a announcing) ResetSessionMcpServers(ctx context.Context, sessionID uuid.UUID) (store.Session, error) {
	session, err := a.Store.ResetSessionMcpServers(ctx, sessionID)
	if err == nil {
		a.changed(ctx, sessionID)
	}
	return session, err
}

func (a announcing) SetSessionTitle(ctx context.Context, id uuid.UUID, title string) (store.Session, error) {
	session, err := a.Store.SetSessionTitle(ctx, id, title)
	if err == nil {
		a.changed(ctx, id)
	}
	return session, err
}

func (a announcing) SetSandbox(ctx context.Context, sessionID uuid.UUID, from, to string) (bool, error) {
	set, err := a.Store.SetSandbox(ctx, sessionID, from, to)
	if set {
		a.changed(ctx, sessionID)
	}
	return set, err
}

func (a announcing) SetSandboxState(ctx context.Context, sessionID uuid.UUID, sandbox, state string) error {
	err := a.Store.SetSandboxState(ctx, sessionID, sandbox, state)
	if err == nil {
		a.changed(ctx, sessionID)
	}
	return err
}

func (a announcing) EndSession(ctx context.Context, id uuid.UUID, reason string) (store.Session, error) {
	session, err := a.Store.EndSession(ctx, id, reason)
	if err == nil {
		a.changed(ctx, id)
	}
	return session, err
}

func (a announcing) CreateTurn(ctx context.Context, sessionID, by uuid.UUID, text string, attachments []uuid.UUID, action json.RawMessage, maxWaiting int) (store.Turn, int, error) {
	turn, waiting, err := a.Store.CreateTurn(ctx, sessionID, by, text, attachments, action, maxWaiting)
	if err == nil {
		a.changed(ctx, sessionID)
	}
	return turn, waiting, err
}

func (a announcing) CancelTurn(ctx context.Context, id uuid.UUID) (store.Turn, bool, error) {
	turn, unended, err := a.Store.CancelTurn(ctx, id)
	if unended {
		a.changed(ctx, turn.SessionID)
	}
	return turn, unended, err
}

func (a announcing) ExpireTurns(ctx context.Context, wait time.Duration) ([]store.Turn, error) {
	turns, err := a.Store.ExpireTurns(ctx, wait)
	for _, turn := range turns {
		a.changed(ctx, turn.SessionID)
	}
	return turns, err
}

func (a announcing) FollowTurn(ctx context.Context, turnID uuid.UUID) (store.FollowedTurn, error) {
	turn, err := a.Store.FollowTurn(ctx, turnID)
	if err == nil {
		a.changed(ctx, turn.SessionID)
	}
	return turn, err
}

func (a announcing) StartTurn(ctx context.Context, turnID uuid.UUID) (time.Duration, bool, error) {
	startup, first, err := a.Store.StartTurn(ctx, turnID)
	if first {
		a.turnChanged(ctx, turnID)
	}
	return startup, first, err
}

func (a announcing) EndTurn(ctx context.Context, turnID uuid.UUID, succeeded bool, failure store.Failure,
	items func(context.Context) ([]json.RawMessage, error)) (store.Turn, bool, error) {
	turn, ended, err := a.Store.EndTurn(ctx, turnID, succeeded, failure, items)
	if ended {
		a.changed(ctx, turn.SessionID)
	}
	return turn, ended, err
}

func (a announcing) AddApproval(ctx context.Context, turnID uuid.UUID, id, kind string, request json.RawMessage) error {
	err := a.Store.AddApproval(ctx, turnID, id, kind, request)
	if err == nil {
		a.turnChanged(ctx, turnID)
	}
	return err
}

func (a announcing) ResolveApproval(ctx context.Context, turnID uuid.UUID, id, outcome string) (store.Approval, time.Duration, bool, error) {
	asked, waited, first, err := a.Store.ResolveApproval(ctx, turnID, id, outcome)
	if first {
		a.turnChanged(ctx, turnID)
	}
	return asked, waited, first, err
}

func (a announcing) AnswerSurface(ctx context.Context, turnID uuid.UUID, surface string, answer json.RawMessage, by uuid.UUID) (string, bool, error) {
	id, answered, err := a.Store.AnswerSurface(ctx, turnID, surface, answer, by)
	if answered {
		a.turnChanged(ctx, turnID)
	}
	return id, answered, err
}

func (a announcing) AnswerApproval(ctx context.Context, turnID uuid.UUID, id, optionID string, by uuid.UUID) (bool, error) {
	answered, err := a.Store.AnswerApproval(ctx, turnID, id, optionID, by)
	if answered {
		a.turnChanged(ctx, turnID)
	}
	return answered, err
}
