package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

// The database tells each change that a transaction commits, through any
// Store: what changed, by its kind, its ID and its space. A change to a
// session's turns or MCP servers is the session's, and one to an agent's MCP
// servers is the agent's. After its connection breaks, a watcher tells that
// it may have missed changes, and goes on.
func TestWatchChanges(t *testing.T) {
	t.Parallel()
	st := open(t)
	watching, stop := context.WithCancel(ctx)
	defer stop()
	changes := make(chan store.Change, 1000)
	lost := make(chan struct{}, 10)
	go st.another().WatchChanges(watching, func(c store.Change) { changes <- c }, func() { lost <- struct{}{} })
	// The watcher tells only what follows its start.
	for deadline := time.Now().Add(5 * time.Second); ; {
		st.provider()
		select {
		case <-changes:
		case <-time.After(100 * time.Millisecond):
			if time.Now().After(deadline) {
				t.Fatal("the watcher tells no change")
			}
			continue
		}
		break
	}
	told := func(want store.Change) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case got := <-changes:
				if got == want {
					return
				}
			case <-deadline:
				t.Fatalf("the change %+v is not told", want)
			}
		}
	}
	provider := st.provider()
	told(store.Change{Kind: store.KindProvider, ID: provider.ID, Space: provider.Space})
	server, err := st.CreateMcpServer(ctx, store.McpServer{Name: "tools", Transport: store.TransportStdio, Command: "uvx"})
	if err != nil {
		t.Fatal(err)
	}
	told(store.Change{Kind: store.KindMcpServer, ID: server.ID, Space: server.Space})
	agent := st.agentOf("codex")
	told(store.Change{Kind: store.KindAgent, ID: agent.ID, Space: agent.Space})
	agent.McpServers = []uuid.UUID{server.ID}
	if _, err := st.ReplaceAgent(ctx, agent); err != nil {
		t.Fatal(err)
	}
	told(store.Change{Kind: store.KindAgent, ID: agent.ID})
	session := st.sessionOf(agent.ID)
	told(store.Change{Kind: store.KindSession, ID: session})
	if err := st.SetSessionMcpServer(ctx, session, server.ID, false); err != nil {
		t.Fatal(err)
	}
	told(store.Change{Kind: store.KindSession, ID: session})
	if err := st.DeleteMcpServer(ctx, server.ID); err != nil {
		t.Fatal(err)
	}
	told(store.Change{Kind: store.KindMcpServer, ID: server.ID, Space: server.Space})

	storetest.Exec(t, st.database, `select pg_terminate_backend(pid) from pg_stat_activity
		where datname = current_database() and query = 'listen aviary_changes'`)
	select {
	case <-lost:
	case <-time.After(10 * time.Second):
		t.Fatal("the watcher does not tell that it may have missed changes")
	}
	provider = st.provider()
	told(store.Change{Kind: store.KindProvider, ID: provider.ID, Space: provider.Space})
}
