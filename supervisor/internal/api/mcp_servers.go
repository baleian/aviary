package api

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/store"
)

// maxServerHeaders limits the headers of an MCP server.
const maxServerHeaders = 20

// envName matches the names of environment variables.
var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func serverShown(server store.McpServer) v1.McpServer {
	return v1.McpServer{
		ID: server.ID.String(), Name: server.Name, Transport: server.Transport, URL: server.URL,
		Headers: headersShown(server.Headers), Command: server.Command, Args: server.Args, Env: server.Env,
		CreatedAt: server.CreatedAt, UpdatedAt: server.UpdatedAt,
	}
}

// readServer decodes and validates a request to create an MCP server, or to
// replace the server had. A server over HTTP keeps the values of its headers
// while its URL stays the same, so that they go to no other endpoint.
func (a *api) readServer(w http.ResponseWriter, r *http.Request, had *store.McpServer) (store.McpServer, error) {
	var request v1.McpServer
	if err := decode(w, r, &request); err != nil {
		return store.McpServer{}, err
	}
	if strings.TrimSpace(request.Name) == "" {
		return store.McpServer{}, invalid("name is required")
	}
	read := store.McpServer{Name: request.Name, Transport: request.Transport}
	if had != nil {
		read.ID = had.ID
	} else {
		had = &store.McpServer{}
	}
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
		if read.Headers, err = headersOf(request.Headers, maxServerHeaders, true, had.Headers, keeps); err != nil {
			return store.McpServer{}, err
		}
		read.URL = request.URL
	case v1.TransportStdio:
		if request.URL != "" || len(request.Headers) > 0 {
			return store.McpServer{}, invalid("url and headers are for a server over http")
		}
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
	respond(w, http.StatusCreated, serverShown(created))
	return nil
}

func (a *api) listMcpServers(w http.ResponseWriter, r *http.Request) error {
	servers, err := a.store.McpServers(r.Context())
	if err != nil {
		return err
	}
	listed := v1.McpServers{McpServers: []v1.McpServer{}}
	for _, server := range servers {
		listed.McpServers = append(listed.McpServers, serverShown(server))
	}
	respond(w, http.StatusOK, listed)
	return nil
}

func (a *api) mcpServer(r *http.Request) (store.McpServer, error) {
	id, err := pathID(r, "server")
	if err != nil {
		return store.McpServer{}, err
	}
	return a.store.McpServer(r.Context(), id)
}

func (a *api) getMcpServer(w http.ResponseWriter, r *http.Request) error {
	server, err := a.mcpServer(r)
	if err != nil {
		return err
	}
	respond(w, http.StatusOK, serverShown(server))
	return nil
}

func (a *api) replaceMcpServer(w http.ResponseWriter, r *http.Request) error {
	had, err := a.mcpServer(r)
	if err != nil {
		return err
	}
	read, err := a.readServer(w, r, &had)
	if err != nil {
		return err
	}
	replaced, err := a.store.ReplaceMcpServer(r.Context(), read)
	if err != nil {
		return err
	}
	respond(w, http.StatusOK, serverShown(replaced))
	return nil
}

// deleteMcpServer deletes the MCP server. The agents that use it go on
// without it.
func (a *api) deleteMcpServer(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "server")
	if err != nil {
		return err
	}
	if err := a.store.DeleteMcpServer(r.Context(), id); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
