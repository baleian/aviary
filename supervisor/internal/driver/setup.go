package driver

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"aviary/supervisor/internal/gateway"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

// setup is what the turn's harness is given, and what its sandbox may
// reach.
type setup struct {
	environment map[string]string
	servers     []sandbox.McpServer
	egress      sandbox.Egress
}

// setUp returns what the turn's harness is given: the agent's model at its
// provider's URL, and the MCP servers on in the turn's session, with
// placeholders in place of the provider's key and of the values of headers. The sandbox may reach the
// installation's hosts, the provider and the servers, and the egress gateway
// puts the key and the values into their requests.
//
// The gateway puts the provider's key and headers into every request to its
// host that has their headers. Servers can share a host, and a path, with
// each other and with the provider, so a server with headers is given
// gateway.ServerHeader with its ID, and the gateway asks the Supervisor for
// the server's headers for each request that names it.
func (d *Driver) setUp(ctx context.Context, turn store.FollowedTurn) (setup, error) {
	agent, err := d.store.Agent(ctx, turn.AgentID)
	if err != nil {
		return setup{}, fmt.Errorf("get the turn's agent: %w", err)
	}
	provider, err := d.store.Provider(ctx, agent.Provider)
	if err != nil {
		return setup{}, fmt.Errorf("get the model provider of the turn's agent: %w", err)
	}
	address, err := sandbox.Reached(provider.URL, d.config.Localhost)
	if err != nil {
		return setup{}, fmt.Errorf("the model provider's URL: %w", err)
	}
	host, err := sandbox.HostOf(address)
	if err != nil {
		return setup{}, err
	}
	set := setup{egress: sandbox.Egress{Hosts: slices.Clone(d.config.Hosts)}}
	headers := map[string]string{}
	// The gateway puts the provider's key, or the token of the turn's sender,
	// into the requests' authorization header.
	if !provider.APIKey.IsZero() || provider.Auth == store.AuthUserToken {
		set.egress.Secrets = append(set.egress.Secrets, sandbox.Secret{
			Host: host, Header: "authorization", Prefix: "Bearer ", URI: gateway.ProviderKey(provider.ID, host),
		})
	}
	for _, header := range provider.Headers {
		headers[header.Name] = gateway.Placeholder
		set.egress.Secrets = append(set.egress.Secrets, sandbox.Secret{
			Host: host, Header: header.Name, URI: gateway.ProviderHeader(provider.ID, host, header.Name),
		})
	}
	if len(set.egress.Secrets) == 0 {
		set.egress.Hosts = append(set.egress.Hosts, host)
	}
	if d.config.SandboxAPI != "" {
		api, err := sandbox.HostOf(d.config.SandboxAPI)
		if err != nil {
			return setup{}, fmt.Errorf("the URL at which sandboxes reach the API: %w", err)
		}
		set.egress.Secrets = append(set.egress.Secrets, sandbox.Secret{
			Host: api, Header: "authorization", Prefix: "Bearer ", Audience: d.config.SandboxAPI,
		})
	}
	encoded, err := json.Marshal(headers)
	if err != nil {
		return setup{}, err
	}
	set.environment = map[string]string{
		"AVIARY_LLM_BASE_URL": strings.TrimSuffix(address, "/"),
		"AVIARY_LLM_MODEL":    turn.Model,
		// The egress gateway puts the provider's key, if it has one, in its
		// place.
		"AVIARY_LLM_API_KEY": gateway.Placeholder,
		"AVIARY_LLM_HEADERS": string(encoded),
	}
	if d.config.SandboxAPI != "" {
		// The agents at this address take the placeholder as a bearer token,
		// which the egress gateway replaces with the sandbox's token.
		set.environment["AVIARY_A2A_URL"] = strings.TrimSuffix(d.config.SandboxAPI, "/") + "/a2a/agents"
		set.environment["AVIARY_A2A_TOKEN"] = gateway.Placeholder
	}
	on, err := d.store.SessionMcpServers(ctx, []uuid.UUID{turn.SessionID})
	if err != nil {
		return setup{}, fmt.Errorf("get the MCP servers of the turn's session: %w", err)
	}
	// Names come from all of the space's servers, so that a server's tools
	// keep their names whichever servers a session turns on.
	spaceServers, err := d.store.McpServers(ctx, agent.Space)
	if err != nil {
		return setup{}, fmt.Errorf("get the MCP servers of the agent's space: %w", err)
	}
	names := serverNames(spaceServers)
	of := make(map[uuid.UUID]int, len(spaceServers))
	for i, server := range spaceServers {
		of[server.ID] = i
	}
	for _, name := range on[turn.SessionID] {
		i, found := of[name.ID]
		if !found {
			continue
		}
		server := spaceServers[i]
		given := sandbox.McpServer{ID: server.ID, Name: names[i], Transport: server.Transport}
		if server.Transport == store.TransportStdio {
			given.Command, given.Args, given.Env = server.Command, server.Args, server.Env
			set.servers = append(set.servers, given)
			continue
		}
		address, err := sandbox.Reached(server.URL, d.config.Localhost)
		if err != nil {
			slog.WarnContext(ctx, "MCP server left out of a turn", "server", server.ID, "error", err)
			continue
		}
		host, err := sandbox.HostOf(address)
		if err != nil {
			slog.WarnContext(ctx, "MCP server left out of a turn", "server", server.ID, "error", err)
			continue
		}
		given.URL = address
		names := make([]string, 0, len(server.Headers)+1)
		for _, header := range server.Headers {
			names = append(names, header.Name)
		}
		if server.Auth == store.AuthUserToken {
			names = append(names, "authorization")
		}
		if len(names) == 0 {
			set.egress.Hosts = append(set.egress.Hosts, host)
		} else {
			// The gateway reads the requests to a server with headers, and
			// puts their values in.
			set.egress.Read = append(set.egress.Read, host)
			for _, name := range names {
				given.Headers = append(given.Headers, sandbox.McpHeader{Name: name, Value: gateway.Placeholder})
			}
			given.Headers = append(given.Headers, sandbox.McpHeader{Name: gateway.ServerHeader, Value: server.ID.String()})
		}
		set.servers = append(set.servers, given)
	}
	return set, nil
}

// maxServerName is the most characters of the name that a harness is given
// for an MCP server, before a number that tells it from another.
const maxServerName = 32

// serverNames returns the name that a harness is given for each of the
// servers, which also names the server's tools to the agent's model: the
// server's own name in lowercase letters, digits and hyphens. Servers whose
// names come out the same are numbered, and one whose name has none of these
// characters is named after its ID.
func serverNames(servers []store.McpServer) []string {
	names := make([]string, len(servers))
	for i, server := range servers {
		var name strings.Builder
		for _, char := range strings.ToLower(server.Name) {
			switch {
			case char >= 'a' && char <= 'z', char >= '0' && char <= '9':
				name.WriteRune(char)
			case name.Len() > 0 && !strings.HasSuffix(name.String(), "-"):
				name.WriteByte('-')
			}
			if name.Len() == maxServerName {
				break
			}
		}
		base := strings.TrimSuffix(name.String(), "-")
		if base == "" {
			base = "mcp-" + server.ID.String()[:8]
		}
		names[i] = base
		for n := 2; slices.Contains(names[:i], names[i]); n++ {
			names[i] = base + "-" + strconv.Itoa(n)
		}
	}
	return names
}
