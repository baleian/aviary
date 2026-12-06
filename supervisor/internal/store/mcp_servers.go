package store

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"aviary/supervisor/internal/store/internal/db"
)

// CreateMcpServer creates the server, with its ID if it has one, as
// CreateProvider does.
func (s *Store) CreateMcpServer(ctx context.Context, server McpServer) (McpServer, error) {
	id, err := idOf(server.ID)
	if err != nil {
		return McpServer{}, err
	}
	columns, err := columnsOf(server)
	if err != nil {
		return McpServer{}, err
	}
	row, err := s.queries.CreateMcpServer(ctx, db.CreateMcpServerParams{
		ID: id, SpaceID: spaceOr(server.Space), Name: server.Name, Transport: server.Transport, Url: columns.url,
		Headers: columns.headers, Command: columns.command, Args: columns.args, Env: columns.env, Auth: authOr(server.Auth),
	})
	if err != nil {
		return McpServer{}, err
	}
	return mcpServerFrom(row)
}

func (s *Store) McpServer(ctx context.Context, id uuid.UUID) (McpServer, error) {
	row, err := s.queries.GetMcpServer(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return McpServer{}, ErrNotFound
	}
	if err != nil {
		return McpServer{}, err
	}
	return mcpServerFrom(row)
}

// McpServers returns the MCP servers in creation order.
// McpServers returns the MCP servers of the space, or of every space if space
// is uuid.Nil, in creation order.
func (s *Store) McpServers(ctx context.Context, space uuid.UUID) ([]McpServer, error) {
	rows, err := s.queries.ListMcpServers(ctx, optionalID(space))
	if err != nil {
		return nil, err
	}
	servers := make([]McpServer, len(rows))
	for i, row := range rows {
		if servers[i], err = mcpServerFrom(row); err != nil {
			return nil, err
		}
	}
	return servers, nil
}

// ReplaceMcpServer replaces everything but the ID of the MCP server with the
// same ID. If server.UpdatedAt is not zero, it replaces the server only if it
// was last updated then. It returns ErrNotFound if there is no such server,
// and ErrChanged if it was updated at another time.
func (s *Store) ReplaceMcpServer(ctx context.Context, server McpServer) (McpServer, error) {
	columns, err := columnsOf(server)
	if err != nil {
		return McpServer{}, err
	}
	row, err := s.queries.ReplaceMcpServer(ctx, db.ReplaceMcpServerParams{
		ID: server.ID, Name: server.Name, Transport: server.Transport, Url: columns.url, Headers: columns.headers,
		Command: columns.command, Args: columns.args, Env: columns.env, Auth: authOr(server.Auth),
		IfUpdatedAt: optionalTime(server.UpdatedAt),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		if _, err := s.McpServer(ctx, server.ID); err != nil {
			return McpServer{}, err
		}
		return McpServer{}, ErrChanged
	}
	if err != nil {
		return McpServer{}, err
	}
	return mcpServerFrom(row)
}

// DeleteMcpServer deletes the MCP server, and takes it from the agents that
// use it. It returns ErrNotFound if there is no such server.
func (s *Store) DeleteMcpServer(ctx context.Context, id uuid.UUID) error {
	deleted, err := s.queries.DeleteMcpServer(ctx, id)
	if err != nil {
		return err
	}
	if deleted == 0 {
		return ErrNotFound
	}
	return nil
}

// mcpServerColumns are the column values of an MCP server that depend on its
// transport.
type mcpServerColumns struct {
	url, command       *string
	headers, args, env []byte
}

// columnsOf returns the columns of the server's transport, and null for
// those of the other.
func columnsOf(server McpServer) (mcpServerColumns, error) {
	var columns mcpServerColumns
	var err error
	if server.Transport == TransportStdio {
		columns.command = &server.Command
		if len(server.Args) > 0 {
			if columns.args, err = json.Marshal(server.Args); err != nil {
				return columns, err
			}
		}
		if len(server.Env) > 0 {
			columns.env, err = json.Marshal(server.Env)
		}
		return columns, err
	}
	columns.url = &server.URL
	columns.headers, err = headersIn(server.Headers)
	return columns, err
}

func mcpServerFrom(row db.McpServer) (McpServer, error) {
	server := McpServer{
		ID: row.ID, Space: row.SpaceID, Name: row.Name, Transport: row.Transport, Auth: row.Auth,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
	if row.Url != nil {
		server.URL = *row.Url
	}
	if row.Command != nil {
		server.Command = *row.Command
	}
	var err error
	if server.Headers, err = headersFrom(row.Headers); err != nil {
		return McpServer{}, err
	}
	if row.Args != nil {
		if err := json.Unmarshal(row.Args, &server.Args); err != nil {
			return McpServer{}, err
		}
	}
	if row.Env != nil {
		if err := json.Unmarshal(row.Env, &server.Env); err != nil {
			return McpServer{}, err
		}
	}
	return server, nil
}
