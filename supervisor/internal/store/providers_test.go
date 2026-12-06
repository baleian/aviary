package store_test

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/google/uuid"

	"aviary/supervisor/internal/store"
)

func TestProviders(t *testing.T) {
	t.Parallel()
	st := open(t)
	created, err := st.CreateProvider(ctx, store.Provider{
		Name: "Example", URL: "https://api.example.com/v1", APIKey: store.Credential{Plain: "sk-1"},
		Headers: []store.Header{{Name: "x-team", Credential: store.Credential{Plain: "birds"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.ID == uuid.Nil || created.CreatedAt.IsZero() || !created.UpdatedAt.Equal(created.CreatedAt) {
		t.Errorf("created = %+v, want an ID and equal times", created)
	}
	if kept, err := st.Provider(ctx, created.ID); err != nil || !reflect.DeepEqual(kept, created) {
		t.Errorf("Provider = %+v, %v, want %+v", kept, err, created)
	}

	bare, err := st.CreateProvider(ctx, store.Provider{Name: "Local", URL: "http://localhost:11434/v1"})
	if err != nil {
		t.Fatal(err)
	}
	if !bare.APIKey.IsZero() || bare.Headers != nil {
		t.Errorf("a provider without a key or headers = %+v", bare)
	}
	listed, err := st.Providers(ctx, uuid.Nil)
	if err != nil || len(listed) != 2 || listed[0].ID != created.ID || listed[1].ID != bare.ID {
		t.Errorf("Providers = %+v, %v, want the two in creation order", listed, err)
	}

	replaced, err := st.ReplaceProvider(ctx, store.Provider{ID: created.ID, Name: "Renamed", URL: "https://other.example.com/v1"})
	if err != nil {
		t.Fatal(err)
	}
	if replaced.Name != "Renamed" || !replaced.APIKey.IsZero() || replaced.Headers != nil ||
		!replaced.CreatedAt.Equal(created.CreatedAt) || replaced.UpdatedAt.Before(created.UpdatedAt) {
		t.Errorf("replaced = %+v, want the new name and URL, and neither key nor headers", replaced)
	}
	if _, err := st.ReplaceProvider(ctx, store.Provider{ID: uuid.New(), Name: "x", URL: "https://x.example.com"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("ReplaceProvider of none: %v, want ErrNotFound", err)
	}
	// A replacement of the provider as it was last updated takes, and one of
	// it as it was before does not.
	stale := created
	stale.Name = "Stale"
	if _, err := st.ReplaceProvider(ctx, stale); !errors.Is(err, store.ErrChanged) {
		t.Errorf("ReplaceProvider of the provider as created: %v, want ErrChanged", err)
	}
	current := replaced
	current.Name = "Current"
	if again, err := st.ReplaceProvider(ctx, current); err != nil || again.Name != "Current" || !again.UpdatedAt.After(replaced.UpdatedAt) {
		t.Errorf("ReplaceProvider of the provider as replaced = %+v, %v", again, err)
	}
	if _, err := st.Provider(ctx, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Provider of none: %v, want ErrNotFound", err)
	}
}

// A provider is deleted only once no agent uses it. A deleted agent uses
// none.
func TestDeleteProvider(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent := st.agentOf("opencode")
	if err := st.DeleteProvider(ctx, agent.Provider); !errors.Is(err, store.ErrInUse) {
		t.Errorf("DeleteProvider of a provider in use: %v, want ErrInUse", err)
	}
	if _, _, err := st.DeleteAgent(ctx, agent.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteProvider(ctx, agent.Provider); err != nil {
		t.Errorf("DeleteProvider once its agent is deleted: %v", err)
	}
	if err := st.DeleteProvider(ctx, agent.Provider); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("DeleteProvider of none: %v, want ErrNotFound", err)
	}
}

func TestMcpServers(t *testing.T) {
	t.Parallel()
	st := open(t)
	remote, err := st.CreateMcpServer(ctx, store.McpServer{
		Name: "Docs", Transport: store.TransportHTTP, URL: "https://mcp.example.com/mcp",
		Headers: []store.Header{{Name: "authorization", Credential: store.Credential{Plain: "Bearer t"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	local, err := st.CreateMcpServer(ctx, store.McpServer{
		Name: "Files", Transport: store.TransportStdio, Command: "npx",
		Args: []string{"-y", "@example/files"}, Env: map[string]string{"ROOT": "/home/workspace"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if kept, err := st.McpServer(ctx, remote.ID); err != nil || !reflect.DeepEqual(kept, remote) || kept.Command != "" {
		t.Errorf("McpServer = %+v, %v, want %+v", kept, err, remote)
	}
	if kept, err := st.McpServer(ctx, local.ID); err != nil || !reflect.DeepEqual(kept, local) || kept.URL != "" {
		t.Errorf("McpServer = %+v, %v, want %+v", kept, err, local)
	}
	if listed, err := st.McpServers(ctx, uuid.Nil); err != nil || len(listed) != 2 || listed[0].ID != remote.ID {
		t.Errorf("McpServers = %+v, %v, want the two in creation order", listed, err)
	}

	// Replacing a server can change its transport, which leaves nothing of
	// the other.
	replaced, err := st.ReplaceMcpServer(ctx, store.McpServer{ID: remote.ID, Name: "Docs", Transport: store.TransportStdio, Command: "uvx"})
	if err != nil {
		t.Fatal(err)
	}
	if replaced.URL != "" || replaced.Headers != nil || replaced.Command != "uvx" || replaced.Args != nil || replaced.Env != nil {
		t.Errorf("replaced = %+v, want only the command", replaced)
	}
	if _, err := st.ReplaceMcpServer(ctx, store.McpServer{ID: uuid.New(), Transport: store.TransportStdio, Command: "x"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("ReplaceMcpServer of none: %v, want ErrNotFound", err)
	}
	if _, err := st.ReplaceMcpServer(ctx, remote); !errors.Is(err, store.ErrChanged) {
		t.Errorf("ReplaceMcpServer of the server as created: %v, want ErrChanged", err)
	}
	if _, err := st.ReplaceMcpServer(ctx, replaced); err != nil {
		t.Errorf("ReplaceMcpServer of the server as replaced: %v", err)
	}
	if _, err := st.McpServer(ctx, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("McpServer of none: %v, want ErrNotFound", err)
	}
}

// Deleting an MCP server takes it from the agents that use it.
func TestDeleteMcpServer(t *testing.T) {
	t.Parallel()
	st := open(t)
	var servers []uuid.UUID
	for _, name := range []string{"one", "two"} {
		server, err := st.CreateMcpServer(ctx, store.McpServer{Name: name, Transport: store.TransportHTTP, URL: "https://" + name + ".example.com"})
		if err != nil {
			t.Fatal(err)
		}
		servers = append(servers, server.ID)
	}
	agent, err := st.CreateAgent(ctx, store.Agent{
		Name: "an agent", Harness: "opencode", Provider: st.provider().ID, Model: "a-model", McpServers: servers,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteMcpServer(ctx, servers[0]); err != nil {
		t.Fatal(err)
	}
	if kept, err := st.Agent(ctx, agent.ID); err != nil || !slices.Equal(kept.McpServers, servers[1:]) {
		t.Errorf("the agent's servers = %v, %v, want only the one that is left", kept.McpServers, err)
	}
	if err := st.DeleteMcpServer(ctx, servers[0]); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("DeleteMcpServer of none: %v, want ErrNotFound", err)
	}
}
