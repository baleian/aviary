package store

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/google/uuid"
)

// The kinds of what a Change changed.
const (
	KindSpace     = "space"
	KindAgent     = "agent"
	KindProvider  = "provider"
	KindMcpServer = "mcp_server"
	KindSession   = "session"
	KindWork      = "work"
	KindApproval  = "approval"
)

// changesChannel is where the database triggers announce changes.
const changesChannel = "aviary_changes"

// Change is what a transaction changed: a space, an agent, a provider, an
// MCP server, a session, or background work or an approval request of a
// session, by its ID. A change to an agent's MCP servers is the agent's, and
// a change to a turn's status or a session's MCP servers is the session's.
// Space is the space of what changed, and uuid.Nil for the MCP servers of an
// agent and for a session, unless the session is gone. Session is set for
// work and approval requests.
type Change struct {
	Kind    string    `json:"kind"`
	ID      uuid.UUID `json:"id"`
	Space   uuid.UUID `json:"space"`
	Session uuid.UUID `json:"session"`
}

// WatchChanges calls changed for each change that a transaction commits,
// through this Store or another, until ctx is done. It calls listening each
// time it begins to listen, before it tells the changes that follow: at
// first, and again after its connection to the database broke, when changes
// were missed meanwhile.
func (s *Store) WatchChanges(ctx context.Context, changed func(Change), listening func()) {
	for {
		err := s.watch(ctx, changed, listening)
		if ctx.Err() != nil {
			return
		}
		slog.WarnContext(ctx, "watch the changes in the database", "error", err)
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
			return
		}
	}
}

// watch listens for the changes on a connection of its own, calls listening
// once it listens, and calls changed for each change until the connection
// fails or ctx is done.
func (s *Store) watch(ctx context.Context, changed func(Change), listening func()) error {
	acquired, err := s.pool.connections.Acquire(ctx)
	if err != nil {
		return err
	}
	// The connection waits for notices for as long as it lasts, so it leaves
	// the pool.
	conn := acquired.Hijack()
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, "listen "+changesChannel); err != nil {
		return err
	}
	listening()
	for {
		notice, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		var change Change
		if err := json.Unmarshal([]byte(notice.Payload), &change); err != nil {
			slog.ErrorContext(ctx, "read a change in the database", "notice", notice.Payload, "error", err)
			continue
		}
		changed(change)
	}
}
