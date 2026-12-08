package api

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/store"
)

// maxServerHeaders limits the headers of an MCP server.
const maxServerHeaders = 20

// envName matches the names of environment variables.
var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// serverShown returns the MCP server as a response shows it, in the space
// with the name.
func serverShown(server store.McpServer, space string) v1.McpServer {
	return v1.McpServer{
		ID: server.ID.String(), Space: space, Name: server.Name, Transport: server.Transport, URL: server.URL,
		Headers: headersShown(server.Headers), Auth: authShown(server.Auth), Command: server.Command, Args: server.Args,
		Env: server.Env, CreatedAt: server.CreatedAt, UpdatedAt: server.UpdatedAt,
	}
}

// readServer decodes and validates a request to create an MCP server, or to
// replace the server had.
func (a *api) readServer(w http.ResponseWriter, r *http.Request, had *store.McpServer) (store.McpServer, error) {
	var request v1.McpServer
	if err := decode(w, r, &request); err != nil {
		return store.McpServer{}, err
	}
	return a.serverOf(r.Context(), request, had)
}

// serverOf validates an MCP server that a request gives, to create, or to
// replace the server had. A server over HTTP keeps the stored secrets of its
// headers only while its URL stays the same, so that they go to no other
// endpoint.
func (a *api) serverOf(ctx context.Context, request v1.McpServer, had *store.McpServer) (store.McpServer, error) {
	if strings.TrimSpace(request.Name) == "" {
		return store.McpServer{}, invalid("name is required")
	}
	read := store.McpServer{Name: request.Name, Transport: request.Transport}
	if had != nil {
		read.ID, read.Space = had.ID, had.Space
	} else {
		// The places of the server's sealed values name its ID.
		id, err := uuid.NewV7()
		if err != nil {
			return store.McpServer{}, err
		}
		read.ID, had = id, &store.McpServer{}
	}
	space, err := a.spaceOf(ctx, request.Space, read.Space)
	if err != nil {
		return store.McpServer{}, err
	}
	read.Space = space
	switch request.Transport {
	case v1.TransportHTTP:
		if request.Command != "" || len(request.Args) > 0 || len(request.Env) > 0 {
			return store.McpServer{}, invalid("command, args and env are for a server over stdio")
		}
		if err := a.endpoint(request.URL, "set credentials in headers"); err != nil {
			return store.McpServer{}, err
		}
		keeps := had.Transport == store.TransportHTTP && had.URL == request.URL
		var err error
		name, err := a.spaceName(ctx, read.Space)
		if err != nil {
			return store.McpServer{}, err
		}
		if read.Headers, err = a.headersOf(ctx, request.Headers, maxServerHeaders, true, had.Headers, keeps, read.HeaderPlace, name); err != nil {
			return store.McpServer{}, err
		}
		read.URL = request.URL
		switch request.Auth {
		case "":
			read.Auth = store.AuthFixed
		case v1.AuthUserToken:
			if slices.ContainsFunc(read.Headers, func(header store.Header) bool { return header.Name == "authorization" }) {
				return store.McpServer{}, invalid("headers must not have authorization: the requests carry the user's token")
			}
			if err := a.userTokens(request.URL); err != nil {
				return store.McpServer{}, err
			}
			read.Auth = store.AuthUserToken
		default:
			return store.McpServer{}, invalid("auth must be user_token, or left out")
		}
	case v1.TransportStdio:
		if request.URL != "" || len(request.Headers) > 0 || request.Auth != "" {
			return store.McpServer{}, invalid("url, headers and auth are for a server over http")
		}
		read.Auth = store.AuthFixed
		if err := command(request.Command, request.Args, request.Env); err != nil {
			return store.McpServer{}, err
		}
		read.Command, read.Args, read.Env = request.Command, request.Args, request.Env
	default:
		return store.McpServer{}, invalid("transport must be http or stdio")
	}
	return read, nil
}

// command validates the command of a server over stdio, which the harness
// runs in the sandbox.
func command(name string, args []string, env map[string]string) error {
	switch {
	case strings.TrimSpace(name) == "":
		return invalid("command is required")
	case strings.ContainsRune(name, 0):
		return invalid("command must not contain a NUL character")
	}
	for i, arg := range args {
		if strings.ContainsRune(arg, 0) {
			return invalid(fmt.Sprintf("args[%d] must not contain a NUL character", i))
		}
	}
	for variable, value := range env {
		switch {
		case !envName.MatchString(variable):
			return invalid("env must name variables with letters, digits and underscores, not beginning with a digit: " + variable)
		case strings.ContainsRune(value, 0):
			return invalid("env." + variable + " must not contain a NUL character")
		}
	}
	return nil
}

func (a *api) createMcpServer(w http.ResponseWriter, r *http.Request) error {
	read, err := a.readServer(w, r, nil)
	if err != nil {
		return err
	}
	created, err := a.store.CreateMcpServer(r.Context(), read)
	if err != nil {
		return err
	}
	space, err := a.spaceName(r.Context(), created.Space)
	if err != nil {
		return err
	}
	respond(w, http.StatusCreated, serverShown(created, space))
	return nil
}

// listMcpServers lists the MCP servers of the spaces in which the caller is
// a member or an editor.
func (a *api) listMcpServers(w http.ResponseWriter, r *http.Request) error {
	space, err := a.listedSpace(r, memberRole)
	if err != nil {
		return err
	}
	servers, err := a.store.McpServers(r.Context(), space)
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
	listed := v1.McpServers{McpServers: []v1.McpServer{}}
	for _, server := range servers {
		if seen(server.Space) {
			listed.McpServers = append(listed.McpServers, serverShown(server, names[server.Space]))
		}
	}
	respond(w, http.StatusOK, listed)
	return nil
}

// mcpServer returns the MCP server that the path names, if the caller has
// the role in its space.
func (a *api) mcpServer(r *http.Request, need role) (store.McpServer, error) {
	id, err := pathID(r, "server")
	if err != nil {
		return store.McpServer{}, err
	}
	server, err := a.store.McpServer(r.Context(), id)
	if err != nil {
		return store.McpServer{}, err
	}
	return server, a.mayIn(r.Context(), server.Space, need)
}

func (a *api) getMcpServer(w http.ResponseWriter, r *http.Request) error {
	server, err := a.mcpServer(r, memberRole)
	if err != nil {
		return err
	}
	space, err := a.spaceName(r.Context(), server.Space)
	if err != nil {
		return err
	}
	w.Header().Set("ETag", v1.ETag(server.UpdatedAt))
	respond(w, http.StatusOK, serverShown(server, space))
	return nil
}

func (a *api) replaceMcpServer(w http.ResponseWriter, r *http.Request) error {
	had, err := a.mcpServer(r, editorRole)
	if err != nil {
		return err
	}
	unchanged, err := ifMatch(r, had.UpdatedAt)
	if err != nil {
		return err
	}
	read, err := a.readServer(w, r, &had)
	if err != nil {
		return err
	}
	read.UpdatedAt = unchanged
	replaced, err := a.store.ReplaceMcpServer(r.Context(), read)
	if err != nil {
		return err
	}
	space, err := a.spaceName(r.Context(), replaced.Space)
	if err != nil {
		return err
	}
	respond(w, http.StatusOK, serverShown(replaced, space))
	return nil
}

// deleteMcpServer deletes the MCP server. The agents that use it go on
// without it.
func (a *api) deleteMcpServer(w http.ResponseWriter, r *http.Request) error {
	server, err := a.mcpServer(r, editorRole)
	if err != nil {
		return err
	}
	if err := a.store.DeleteMcpServer(r.Context(), server.ID); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
