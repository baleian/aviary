package store_test

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

func TestAgents(t *testing.T) {
	t.Parallel()
	st := open(t)
	provider := st.provider()
	// The agent's servers are returned in the order of the servers, however
	// the agent names them.
	var servers []uuid.UUID
	for _, name := range []string{"one", "two"} {
		server, err := st.CreateMcpServer(ctx, store.McpServer{Name: name, Transport: store.TransportStdio, Command: name})
		if err != nil {
			t.Fatal(err)
		}
		servers = append(servers, server.ID)
	}
	created, err := st.CreateAgent(ctx, store.Agent{
		Name: "Reviewer", Description: "Reviews changes", Harness: "codex", Instructions: "Be brief.",
		Provider: provider.ID, Model: "a-model", McpServers: []uuid.UUID{servers[1], servers[0]}, A2UI: true,
		Look: "wren", Examples: []string{"Review this", "Say hello"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.ID == uuid.Nil || created.Harness != "codex" || !slices.Equal(created.McpServers, servers) || created.DeletedAt != nil {
		t.Errorf("created = %+v", created)
	}
	kept, err := st.Agent(ctx, created.ID)
	if err != nil || kept.Name != "Reviewer" || kept.Description != "Reviews changes" || kept.Instructions != "Be brief." ||
		kept.Provider != provider.ID || kept.Model != "a-model" || !slices.Equal(kept.McpServers, servers) || !kept.A2UI ||
		kept.Look != "wren" || !slices.Equal(kept.Examples, []string{"Review this", "Say hello"}) {
		t.Errorf("Agent = %+v, %v", kept, err)
	}

	// Two agents may have the same name.
	twin, err := st.CreateAgent(ctx, store.Agent{Name: "Reviewer", Harness: "opencode", Provider: provider.ID, Model: "a-model"})
	if err != nil {
		t.Fatal(err)
	}
	if listed, err := st.Agents(ctx, uuid.Nil); err != nil || len(listed) != 2 || listed[0].ID != created.ID || listed[1].ID != twin.ID ||
		!slices.Equal(listed[0].McpServers, servers) || listed[1].McpServers != nil || !listed[0].A2UI || listed[1].A2UI ||
		len(listed[0].Examples) != 2 || len(listed[1].Examples) != 0 || listed[1].Look != "" {
		t.Errorf("Agents = %+v, %v, want the two in creation order with their servers", listed, err)
	}

	if _, err := st.CreateAgent(ctx, store.Agent{Name: "x", Harness: "codex", Provider: uuid.New(), Model: "m"}); !errors.Is(err, store.ErrNoProvider) {
		t.Errorf("CreateAgent with an unknown provider: %v, want ErrNoProvider", err)
	}
	if _, err := st.CreateAgent(ctx, store.Agent{
		Name: "x", Harness: "codex", Provider: provider.ID, Model: "m", McpServers: []uuid.UUID{uuid.New()},
	}); !errors.Is(err, store.ErrNoMcpServer) {
		t.Errorf("CreateAgent with an unknown MCP server: %v, want ErrNoMcpServer", err)
	}
	if listed, err := st.Agents(ctx, uuid.Nil); err != nil || len(listed) != 2 {
		t.Errorf("Agents after refused creations = %d agents, %v, want 2", len(listed), err)
	}
	if _, err := st.Agent(ctx, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Agent of none: %v, want ErrNotFound", err)
	}
}

func TestReplaceAgent(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent := st.agentOf("codex")
	other := st.provider()
	server, err := st.CreateMcpServer(ctx, store.McpServer{Name: "one", Transport: store.TransportStdio, Command: "one"})
	if err != nil {
		t.Fatal(err)
	}
	replaced, err := st.ReplaceAgent(ctx, store.Agent{
		ID: agent.ID, Name: "Renamed", Description: "new", Harness: "opencode", Instructions: "new",
		Provider: other.ID, Model: "another-model", McpServers: []uuid.UUID{server.ID}, A2UI: true,
		Look: "robin", Examples: []string{"Say goodbye"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// The harness of an agent does not change.
	if replaced.Name != "Renamed" || replaced.Harness != "codex" || replaced.Provider != other.ID ||
		replaced.Model != "another-model" || !slices.Equal(replaced.McpServers, []uuid.UUID{server.ID}) ||
		!slices.Equal(replaced.McpServerNames, []string{"one"}) || !replaced.A2UI || replaced.UpdatedAt.Before(agent.UpdatedAt) ||
		replaced.Look != "robin" || !slices.Equal(replaced.Examples, []string{"Say goodbye"}) {
		t.Errorf("replaced = %+v", replaced)
	}
	// A refused replacement changes nothing.
	wrong := replaced
	wrong.Name, wrong.McpServers = "Wrong", []uuid.UUID{uuid.New()}
	if _, err := st.ReplaceAgent(ctx, wrong); !errors.Is(err, store.ErrNoMcpServer) {
		t.Errorf("ReplaceAgent with an unknown MCP server: %v, want ErrNoMcpServer", err)
	}
	wrong = replaced
	wrong.Provider = uuid.New()
	if _, err := st.ReplaceAgent(ctx, wrong); !errors.Is(err, store.ErrNoProvider) {
		t.Errorf("ReplaceAgent with an unknown provider: %v, want ErrNoProvider", err)
	}
	// A replacement of the agent as it was before it was last replaced is
	// refused.
	stale := agent
	stale.Name = "Stale"
	if _, err := st.ReplaceAgent(ctx, stale); !errors.Is(err, store.ErrChanged) {
		t.Errorf("ReplaceAgent of the agent as created: %v, want ErrChanged", err)
	}
	// It needs no second connection to tell why.
	short, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := storetest.Open(t, st.database+"?pool_max_conns=1").ReplaceAgent(short, stale); !errors.Is(err, store.ErrChanged) {
		t.Errorf("on one connection: %v, want ErrChanged", err)
	}
	if kept, err := st.Agent(ctx, agent.ID); err != nil || kept.Name != "Renamed" || !slices.Equal(kept.McpServers, []uuid.UUID{server.ID}) {
		t.Errorf("Agent after refused replacements = %+v, %v", kept, err)
	}

	if _, err := st.ReplaceAgent(ctx, store.Agent{ID: uuid.New(), Name: "x", Provider: other.ID, Model: "m"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("ReplaceAgent of none: %v, want ErrNotFound", err)
	}
	if _, _, err := st.DeleteAgent(ctx, agent.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ReplaceAgent(ctx, replaced); !errors.Is(err, store.ErrAgentDeleted) {
		t.Errorf("ReplaceAgent of a deleted agent: %v, want ErrAgentDeleted", err)
	}
}

func TestOpenSessions(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent, idle := st.agentOf("codex"), st.agentOf("codex")
	var sessions []uuid.UUID
	for range 3 {
		session, turn, _, err := st.CreateSession(ctx, agent.ID, uuid.New(), nil, 0, nil, store.Person{}, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.CancelTurn(ctx, turn.ID, store.Person{}, ""); err != nil {
			t.Fatal(err)
		}
		sessions = append(sessions, session.ID)
	}
	if _, err := st.EndSession(ctx, sessions[0], ""); err != nil {
		t.Fatal(err)
	}
	if open, err := st.OpenSessions(ctx, []uuid.UUID{agent.ID, idle.ID}); err != nil || !maps.Equal(open, map[uuid.UUID]int{agent.ID: 2}) {
		t.Errorf("OpenSessions = %v, %v, want 2 of the agent, and none of the other", open, err)
	}
}

func TestDeleteAgent(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent := st.agentOf("opencode")
	session, turn, _, err := st.CreateSession(ctx, agent.ID, uuid.New(), nil, 0, nil, store.Person{}, "")
	if err != nil {
		t.Fatal(err)
	}
	st.sandbox(session.ID, "one", store.SandboxAsleep)
	if _, _, err := st.DeleteAgent(ctx, agent.ID); !errors.Is(err, store.ErrSessionBusy) {
		t.Errorf("DeleteAgent with an unfinished turn: %v, want ErrSessionBusy", err)
	}
	if _, _, err := st.CancelTurn(ctx, turn.ID, store.Person{}, ""); err != nil {
		t.Fatal(err)
	}
	already, err := st.EndSession(ctx, st.another().sessionOf(agent.ID), "")
	if err != nil {
		t.Fatal(err)
	}

	deleted, ended, err := st.DeleteAgent(ctx, agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if deleted.DeletedAt == nil || deleted.Provider != uuid.Nil {
		t.Errorf("deleted = %+v, want a deletion time and no provider", deleted)
	}
	// Only the session that had not ended is ended, and returned with its
	// sandbox.
	if len(ended) != 1 || ended[0].ID != session.ID || ended[0].Sandbox != "one" ||
		ended[0].EndReason != store.EndAgentDeleted || ended[0].EndedAt == nil {
		t.Errorf("ended = %+v, want the open session with its sandbox", ended)
	}
	if kept, err := st.Session(ctx, already.ID); err != nil || kept.EndReason != "" {
		t.Errorf("the session that a caller ended = %+v, %v, want no end reason", kept, err)
	}
	if listed, err := st.Agents(ctx, uuid.Nil); err != nil || len(listed) != 0 {
		t.Errorf("Agents = %+v, %v, want none", listed, err)
	}
	if kept, err := st.Agent(ctx, agent.ID); err != nil || kept.DeletedAt == nil {
		t.Errorf("Agent of a deleted agent = %+v, %v", kept, err)
	}
	if _, _, _, err := st.CreateSession(ctx, agent.ID, uuid.New(), nil, 0, nil, store.Person{}, ""); !errors.Is(err, store.ErrAgentDeleted) {
		t.Errorf("CreateSession of a deleted agent: %v, want ErrAgentDeleted", err)
	}

	again, ended, err := st.DeleteAgent(ctx, agent.ID)
	if err != nil || !again.DeletedAt.Equal(*deleted.DeletedAt) || len(ended) != 0 {
		t.Errorf("second DeleteAgent = %+v, %+v, %v, want the agent unchanged and no sessions", again, ended, err)
	}
	if _, _, err := st.DeleteAgent(ctx, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("DeleteAgent of none: %v, want ErrNotFound", err)
	}
}

// While an agent is deleted, each message to it is either refused or keeps
// the agent: no unfinished turn is left with a deleted agent.
func TestConcurrentDeleteAgent(t *testing.T) {
	t.Parallel()
	st := open(t)
	for range 10 {
		agent := st.agentOf("opencode")
		open := st.sessionOf(agent.ID)
		supervisors := st.supervisors(3)
		var deleted atomic.Bool
		var accepted atomic.Int32
		atOnce(3, func(i int) {
			var err error
			switch i {
			case 0:
				_, _, err = supervisors[i].DeleteAgent(ctx, agent.ID)
				deleted.Store(err == nil)
				if errors.Is(err, store.ErrSessionBusy) {
					err = nil
				}
			case 1:
				_, _, _, err = supervisors[i].CreateSession(ctx, agent.ID, uuid.New(), nil, 0, nil, store.Person{}, "")
			case 2:
				_, _, err = supervisors[i].CreateTurn(ctx, uuid.New(), open, nil, store.Person{}, "", 0)
			}
			switch {
			case err == nil && i > 0:
				accepted.Add(1)
			case errors.Is(err, store.ErrAgentDeleted), errors.Is(err, store.ErrSessionEnded):
			case err != nil:
				t.Error(err)
			}
		})
		if deleted.Load() && accepted.Load() > 0 {
			t.Fatalf("the agent was deleted although %d messages were accepted", accepted.Load())
		}
	}
}
