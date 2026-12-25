package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/store"
)

var (
	errNoProvider  = invalid("provider must be the ID of a model provider")
	errNoMcpServer = invalid("mcp_servers must be IDs of MCP servers")
	// errAgentBusy refuses to delete an agent while one of its sessions has a
	// turn that has not ended.
	errAgentBusy = refusal(http.StatusConflict, "session_busy", "a session of the agent has an unfinished turn")
)

// The most that an agent has of what clients show of it: examples, the
// characters of one, and the bytes of its look.
const (
	maxExamples = 6
	maxExample  = 500
	maxLook     = 64
)

// agentShown returns the agent as a response shows it, in the space with the
// name.
func agentShown(agent store.Agent, space string) v1.Agent {
	shown := v1.Agent{
		ID: agent.ID.String(), Space: space, Name: agent.Name, Description: agent.Description, Harness: agent.Harness,
		Instructions: agent.Instructions, Provider: agent.Provider.String(), Model: agent.Model,
		McpServerNames: agent.McpServerNames, A2UI: agent.A2UI, Examples: agent.Examples, Look: agent.Look,
		CreatedAt: agent.CreatedAt, UpdatedAt: agent.UpdatedAt,
	}
	for _, server := range agent.McpServers {
		shown.McpServers = append(shown.McpServers, server.String())
	}
	return shown
}

// readAgent decodes and validates a request to create an agent, or to
// replace the agent had, whose harness does not change.
func (a *api) readAgent(w http.ResponseWriter, r *http.Request, had *store.Agent) (store.Agent, error) {
	var request v1.Agent
	if err := decode(w, r, &request); err != nil {
		return store.Agent{}, err
	}
	read := store.Agent{
		Name: request.Name, Description: request.Description, Harness: request.Harness,
		Instructions: request.Instructions, Model: request.Model, A2UI: request.A2UI, Examples: request.Examples, Look: request.Look,
	}
	switch {
	case strings.TrimSpace(request.Name) == "":
		return store.Agent{}, invalid("name is required")
	case had != nil && request.Harness != "" && request.Harness != had.Harness:
		return store.Agent{}, invalid("harness cannot change: create another agent")
	case had != nil:
		read.ID, read.Harness, read.Space = had.ID, had.Harness, had.Space
	case len(a.driver.Harnesses()) == 0:
		return store.Agent{}, invalid("the installation has no harness for agents: its chart values name none")
	case !a.driver.HasHarness(request.Harness):
		return store.Agent{}, invalid(fmt.Sprintf("harness must be one of %s", strings.Join(a.driver.Harnesses(), ", ")))
	}
	if strings.TrimSpace(request.Model) == "" {
		return store.Agent{}, invalid("model is required")
	}
	if len(request.Look) > maxLook || strings.ContainsRune(request.Look, 0) {
		return store.Agent{}, invalid(fmt.Sprintf("look must have at most %d bytes, without a NUL character", maxLook))
	}
	if len(request.Examples) > maxExamples {
		return store.Agent{}, invalid(fmt.Sprintf("an agent has at most %d examples", maxExamples))
	}
	for i, example := range request.Examples {
		if strings.TrimSpace(example) == "" || utf8.RuneCountInString(example) > maxExample || strings.ContainsRune(example, 0) {
			return store.Agent{}, invalid(fmt.Sprintf("examples[%d] must be a text of at most %d characters, without a NUL character", i, maxExample))
		}
	}
	var err error
	if read.Space, err = a.spaceOf(r.Context(), request.Space, read.Space); err != nil {
		return store.Agent{}, err
	}
	if read.Provider, err = providerID(request.Provider); err != nil {
		return store.Agent{}, err
	}
	for _, given := range request.McpServers {
		id, err := uuid.Parse(given)
		if err != nil {
			return store.Agent{}, errNoMcpServer
		}
		if slices.Contains(read.McpServers, id) {
			return store.Agent{}, invalid("mcp_servers must not name a server twice")
		}
		read.McpServers = append(read.McpServers, id)
	}
	return read, nil
}

// registered returns the error for a request that names a provider or an MCP
// server that does not exist.
func registered(err error) error {
	switch {
	case errors.Is(err, store.ErrNoProvider):
		return errNoProvider
	case errors.Is(err, store.ErrNoMcpServer):
		return errNoMcpServer
	}
	return err
}

func (a *api) createAgent(w http.ResponseWriter, r *http.Request) error {
	read, err := a.readAgent(w, r, nil)
	if err != nil {
		return err
	}
	if err := a.inSpace(r.Context(), read); err != nil {
		return err
	}
	created, err := a.store.CreateAgent(r.Context(), read)
	if err != nil {
		return registered(err)
	}
	space, err := a.spaceName(r.Context(), created.Space)
	if err != nil {
		return err
	}
	respond(w, http.StatusCreated, agentShown(created, space))
	return nil
}

// inSpace checks that the agent's provider and MCP servers are in the
// agent's space.
func (a *api) inSpace(ctx context.Context, agent store.Agent) error {
	provider, err := a.store.Provider(ctx, agent.Provider)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return errNoProvider
	case err != nil:
		return err
	case provider.Space != agent.Space:
		return invalid("provider must be in the agent's space")
	}
	for _, id := range agent.McpServers {
		server, err := a.store.McpServer(ctx, id)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return errNoMcpServer
		case err != nil:
			return err
		case server.Space != agent.Space:
			return invalid("mcp_servers must be in the agent's space")
		}
	}
	return nil
}

// listAgents lists the agents of the spaces in which the caller is a member
// or an editor, each with the number of its sessions that have not ended.
func (a *api) listAgents(w http.ResponseWriter, r *http.Request) error {
	space, err := a.listedSpace(r, memberRole)
	if err != nil {
		return err
	}
	agents, err := a.store.Agents(r.Context(), space)
	if err != nil {
		return err
	}
	names, err := a.spaceNames(r.Context())
	if err != nil {
		return err
	}
	seen, err := a.spacesWith(r.Context(), memberRole)
	if err != nil {
		return err
	}
	agents = slices.DeleteFunc(agents, func(agent store.Agent) bool { return !seen(agent.Space) })
	ids := make([]uuid.UUID, len(agents))
	for i, agent := range agents {
		ids[i] = agent.ID
	}
	open, err := a.store.OpenSessions(r.Context(), ids)
	if err != nil {
		return err
	}
	listed := v1.Agents{Agents: make([]v1.Agent, len(agents))}
	for i, agent := range agents {
		listed.Agents[i] = agentShown(agent, names[agent.Space])
		listed.Agents[i].OpenSessions = open[agent.ID]
	}
	respond(w, http.StatusOK, listed)
	return nil
}

// agent returns the agent that the path names, if the caller has the role in
// its space. A deleted agent is not found.
func (a *api) agent(r *http.Request, need role) (store.Agent, error) {
	id, err := pathID(r, "agent")
	if err != nil {
		return store.Agent{}, err
	}
	agent, err := a.store.Agent(r.Context(), id)
	if err != nil {
		return store.Agent{}, err
	}
	if agent.DeletedAt != nil {
		return store.Agent{}, errNotFound
	}
	return agent, a.mayIn(r.Context(), agent.Space, need)
}

// getAgent returns the agent, with the number of its sessions that have not
// ended, and the sum of their token usage.
func (a *api) getAgent(w http.ResponseWriter, r *http.Request) error {
	agent, err := a.agent(r, memberRole)
	if err != nil {
		return err
	}
	space, err := a.spaceName(r.Context(), agent.Space)
	if err != nil {
		return err
	}
	open, err := a.store.OpenSessions(r.Context(), []uuid.UUID{agent.ID})
	if err != nil {
		return err
	}
	usage, err := a.store.AgentUsage(r.Context(), agent.ID)
	if err != nil {
		return err
	}
	shown := agentShown(agent, space)
	shown.OpenSessions, shown.Usage = open[agent.ID], v1.Usage(usage)
	w.Header().Set("ETag", v1.ETag(agent.UpdatedAt))
	respond(w, http.StatusOK, shown)
	return nil
}

func (a *api) replaceAgent(w http.ResponseWriter, r *http.Request) error {
	had, err := a.agent(r, editorRole)
	if err != nil {
		return err
	}
	unchanged, err := ifMatch(r, had.UpdatedAt)
	if err != nil {
		return err
	}
	read, err := a.readAgent(w, r, &had)
	if err != nil {
		return err
	}
	if err := a.inSpace(r.Context(), read); err != nil {
		return err
	}
	read.UpdatedAt = unchanged
	replaced, err := a.store.ReplaceAgent(r.Context(), read)
	if errors.Is(err, store.ErrAgentDeleted) {
		return errNotFound
	}
	if err != nil {
		return registered(err)
	}
	space, err := a.spaceName(r.Context(), replaced.Space)
	if err != nil {
		return err
	}
	respond(w, http.StatusOK, agentShown(replaced, space))
	return nil
}

// deleteAgent deletes the agent, which ends its sessions and deletes their
// sandboxes.
func (a *api) deleteAgent(w http.ResponseWriter, r *http.Request) error {
	agent, err := a.agent(r, editorRole)
	if err != nil {
		return err
	}
	_, err = a.driver.DeleteAgent(r.Context(), agent.ID)
	if errors.Is(err, store.ErrSessionBusy) {
		return errAgentBusy
	}
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
