package store

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"aviary/supervisor/internal/store/internal/db"
)

// agentServer is the foreign key of an agent's MCP server, as the schema
// names it.
const agentServer = "agent_mcp_servers_mcp_server_id_fkey"

// CreateAgent creates the agent. It returns ErrNoProvider if the provider of
// its model does not exist, and ErrNoMcpServer if one of its MCP servers
// does not.
func (s *Store) CreateAgent(ctx context.Context, agent Agent) (Agent, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return Agent{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Agent{}, err
	}
	defer tx.Rollback(ctx)
	queries := s.queries.WithTx(tx)
	row, err := queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: id, SpaceID: spaceOr(agent.Space), Name: agent.Name, Description: agent.Description, Harness: agent.Harness,
		Instructions: agent.Instructions, ProviderID: agent.Provider, Model: agent.Model, A2UI: agent.A2UI,
	})
	if err != nil {
		return Agent{}, missing(err)
	}
	created, err := setServers(ctx, queries, agentFrom(row), agent.McpServers)
	if err != nil {
		return Agent{}, err
	}
	return created, tx.Commit(ctx)
}

// Agent returns the agent, also if it is deleted.
func (s *Store) Agent(ctx context.Context, id uuid.UUID) (Agent, error) {
	row, err := s.queries.GetAgent(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Agent{}, ErrNotFound
	}
	if err != nil {
		return Agent{}, err
	}
	servers, err := agentServers(ctx, s.queries, id)
	if err != nil {
		return Agent{}, err
	}
	return withServers(agentFrom(row), servers[id]), nil
}

// Agents returns the agents that are not deleted, in creation order.
func (s *Store) Agents(ctx context.Context, space uuid.UUID) ([]Agent, error) {
	rows, err := s.queries.ListAgents(ctx, optionalID(space))
	if err != nil {
		return nil, err
	}
	agents := make([]Agent, len(rows))
	ids := make([]uuid.UUID, len(rows))
	for i, row := range rows {
		agents[i], ids[i] = agentFrom(row), row.ID
	}
	servers, err := agentServers(ctx, s.queries, ids...)
	if err != nil {
		return nil, err
	}
	for i := range agents {
		agents[i] = withServers(agents[i], servers[agents[i].ID])
	}
	return agents, nil
}

// OpenSessions returns the number of the sessions of each of the agents that
// have not ended, keyed by agent ID. An agent without such sessions is not
// in the map.
func (s *Store) OpenSessions(ctx context.Context, agentIDs []uuid.UUID) (map[uuid.UUID]int, error) {
	rows, err := s.queries.CountOpenSessions(ctx, agentIDs)
	if err != nil {
		return nil, err
	}
	open := make(map[uuid.UUID]int, len(rows))
	for _, row := range rows {
		open[row.AgentID] = int(row.Sessions)
	}
	return open, nil
}

// AgentUsage returns the sum of the token usage of the agent's sessions.
func (s *Store) AgentUsage(ctx context.Context, agentID uuid.UUID) (Usage, error) {
	row, err := s.queries.GetAgentUsage(ctx, agentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Usage{}, nil
	}
	return Usage{
		TotalTokens: row.TotalTokens, InputTokens: row.InputTokens, OutputTokens: row.OutputTokens,
		ThoughtTokens: row.ThoughtTokens, CachedReadTokens: row.CachedReadTokens, CachedWriteTokens: row.CachedWriteTokens,
	}, err
}

// ReplaceAgent replaces the name, description, instructions, model, MCP
// servers and A2UI setting of the agent with the same ID. If agent.UpdatedAt is not zero, it
// replaces the agent only if it was last updated then. It returns
// ErrNotFound if there is no such agent, ErrAgentDeleted if it is deleted,
// ErrChanged if it was updated at another time, ErrNoProvider if the
// provider of its model does not exist, and ErrNoMcpServer if one of its MCP
// servers does not.
func (s *Store) ReplaceAgent(ctx context.Context, agent Agent) (Agent, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Agent{}, err
	}
	defer tx.Rollback(ctx)
	queries := s.queries.WithTx(tx)
	row, err := queries.ReplaceAgent(ctx, db.ReplaceAgentParams{
		ID: agent.ID, Name: agent.Name, Description: agent.Description, Instructions: agent.Instructions,
		ProviderID: agent.Provider, Model: agent.Model, A2UI: agent.A2UI, IfUpdatedAt: optionalTime(agent.UpdatedAt),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		had, err := s.Agent(ctx, agent.ID)
		switch {
		case err != nil:
			return Agent{}, err
		case had.DeletedAt != nil:
			return Agent{}, ErrAgentDeleted
		}
		return Agent{}, ErrChanged
	}
	if err != nil {
		return Agent{}, missing(err)
	}
	replaced, err := setServers(ctx, queries, agentFrom(row), agent.McpServers)
	if err != nil {
		return Agent{}, err
	}
	return replaced, tx.Commit(ctx)
}

// DeleteAgent marks the agent as deleted and ends its sessions that have not
// ended, with the reason EndAgentDeleted. The snapshots kept of its sessions
// expire at once. It returns the agent and the sessions that it ended,
// including their sandboxes. An agent that is
// already deleted is returned unchanged, without sessions. DeleteAgent
// returns ErrNotFound if there is no such agent, and ErrSessionBusy if a turn
// of one of its sessions has not ended.
func (s *Store) DeleteAgent(ctx context.Context, id uuid.UUID) (Agent, []Session, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Agent{}, nil, err
	}
	defer tx.Rollback(ctx)
	queries := s.queries.WithTx(tx)
	// Lock the agent, then its sessions, before checking their turns: a
	// concurrent session or message either is there by then, or finds the
	// agent deleted and the session ended.
	row, err := queries.LockAgent(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Agent{}, nil, ErrNotFound
	}
	if err != nil {
		return Agent{}, nil, err
	}
	servers, err := agentServers(ctx, queries, id)
	if err != nil {
		return Agent{}, nil, err
	}
	if row.DeletedAt != nil {
		return withServers(agentFrom(row), servers[id]), nil, nil
	}
	if _, err := queries.LockAgentSessions(ctx, id); err != nil {
		return Agent{}, nil, err
	}
	busy, err := queries.IsAgentBusy(ctx, id)
	if err != nil {
		return Agent{}, nil, err
	}
	if busy {
		return Agent{}, nil, ErrSessionBusy
	}
	rows, err := queries.EndAgentSessions(ctx, id)
	if err != nil {
		return Agent{}, nil, err
	}
	if row, err = queries.DeleteAgent(ctx, id); err != nil {
		return Agent{}, nil, err
	}
	if err := queries.ExpireAgentSnapshots(ctx, id); err != nil {
		return Agent{}, nil, err
	}
	ended := make([]Session, len(rows))
	for i, row := range rows {
		ended[i] = sessionFrom(row)
	}
	return withServers(agentFrom(row), servers[id]), ended, tx.Commit(ctx)
}

// missing returns ErrNoProvider or ErrNoMcpServer for the error of a
// statement that names a provider or an MCP server that does not exist, and
// any other error as it is.
func missing(err error) error {
	switch {
	case violates(err, agentsProvider):
		return ErrNoProvider
	case violates(err, agentServer):
		return ErrNoMcpServer
	}
	return err
}

// setServers makes servers the agent's MCP servers, and returns the agent
// with them in the order of the servers.
func setServers(ctx context.Context, queries *db.Queries, agent Agent, servers []uuid.UUID) (Agent, error) {
	if err := queries.ClearAgentMcpServers(ctx, agent.ID); err != nil {
		return Agent{}, err
	}
	for _, server := range servers {
		err := queries.AddAgentMcpServer(ctx, db.AddAgentMcpServerParams{AgentID: agent.ID, McpServerID: server})
		if err != nil {
			return Agent{}, missing(err)
		}
	}
	kept, err := agentServers(ctx, queries, agent.ID)
	return withServers(agent, kept[agent.ID]), err
}

// agentServers returns the MCP servers of the agents, keyed by agent ID, in
// the order of the servers.
func agentServers(ctx context.Context, queries *db.Queries, agentIDs ...uuid.UUID) (map[uuid.UUID][]McpServerName, error) {
	rows, err := queries.ListAgentMcpServers(ctx, agentIDs)
	if err != nil {
		return nil, err
	}
	servers := map[uuid.UUID][]McpServerName{}
	for _, row := range rows {
		servers[row.AgentID] = append(servers[row.AgentID], McpServerName{ID: row.McpServerID, Name: row.Name})
	}
	return servers, nil
}

// withServers returns the agent with the MCP servers.
func withServers(agent Agent, servers []McpServerName) Agent {
	agent.McpServers, agent.McpServerNames = nil, nil
	for _, server := range servers {
		agent.McpServers = append(agent.McpServers, server.ID)
		agent.McpServerNames = append(agent.McpServerNames, server.Name)
	}
	return agent
}

func agentFrom(row db.Agent) Agent {
	agent := Agent{
		ID: row.ID, Space: row.SpaceID, Name: row.Name, Description: row.Description, Harness: row.Harness,
		Instructions: row.Instructions, Model: row.Model, A2UI: row.A2UI,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, DeletedAt: row.DeletedAt,
	}
	if row.ProviderID != nil {
		agent.Provider = *row.ProviderID
	}
	return agent
}
