package credentials

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"aviary/supervisor/internal/sandbox"
)

func TestURIs(t *testing.T) {
	id := uuid.New()
	api, model := sandbox.Host{TLS: true, Name: "api.example.com", Port: 443}, sandbox.Host{Name: "model.example.com", Port: 8000}
	const at, plain = "https:api.example.com:443", "http:model.example.com:8000"
	for uri, want := range map[string]asked{
		ProviderKey(id, api):                        {kind: providers, id: id, endpoint: at},
		ProviderKey(id, model):                      {kind: providers, id: id, endpoint: plain},
		ProviderHeader(id, api, "X-Team"):           {kind: providers, id: id, endpoint: at, header: "x-team"},
		ProviderHeader(id, api, "X_Team.v2~a"):      {kind: providers, id: id, endpoint: at, header: "x_team.v2~a"},
		McpServerHeader(id, model, "authorization"): {kind: mcpServers, id: id, endpoint: plain, header: "authorization"},
	} {
		if got, err := parse(uri); err != nil || got != want {
			t.Errorf("parse(%q) = %+v, %v; want %+v", uri, got, err, want)
		}
	}
	for _, wrong := range []string{
		"https://aviary.io/default/providers/{id}/https:api.example.com:443/key",
		"ate-secret://other.example.com/default/providers/{id}/https:api.example.com:443/key",
		"ate-secret://aviary.io/tenant/providers/{id}/https:api.example.com:443/key",
		"ate-secret://aviary.io/default/providers/not-an-id/https:api.example.com:443/key",
		"ate-secret://aviary.io/default/providers/{id}/key",
		"ate-secret://aviary.io/default/providers/{id}//key",
		"ate-secret://aviary.io/default/providers/{id}/https:api.example.com:443",
		"ate-secret://aviary.io/default/providers/{id}/https:api.example.com:443/headers/",
		"ate-secret://aviary.io/default/providers/{id}/https:api.example.com:443/key/more",
		"ate-secret://aviary.io/default/providers/{id}/https:api.example.com:443/headers/x-a/b",
		"ate-secret://aviary.io/default/providers/{id}/headers/x-team",
		"ate-secret://aviary.io/default/mcp-servers/{id}/https:api.example.com:443/key",
		"ate-secret://aviary.io/default/agents/{id}/https:api.example.com:443/headers/x-team",
	} {
		uri := strings.ReplaceAll(wrong, "{id}", id.String())
		if got, err := parse(uri); err == nil {
			t.Errorf("parse(%q) = %+v, want an error", uri, got)
		}
	}
}

func TestSessionOfAnActor(t *testing.T) {
	s := New(nil, "aviary", "")
	id := uuid.New()
	if got, known := s.session("spiffe://substrate-actor.local/actor/aviary/session-" + id.String()); !known || got != id {
		t.Errorf("session of the sandbox = %s, %t; want %s", got, known, id)
	}
	for _, wrong := range []string{
		"spiffe://substrate-actor.local/actor/other/session-" + id.String(),
		"spiffe://cluster.local/actor/aviary/session-" + id.String(),
		"spiffe://substrate-actor.local/actor/aviary/" + id.String(),
		"spiffe://substrate-actor.local/actor/aviary/session-x",
		"https://substrate-actor.local/actor/aviary/session-" + id.String(),
		"",
	} {
		if got, known := s.session(wrong); known {
			t.Errorf("session of %q = %s, want none", wrong, got)
		}
	}
}

// A secret's URI names the endpoint of its provider or server as the
// sandboxes reach it: its scheme, host and port.
func TestEndpointOfAURL(t *testing.T) {
	s := New(nil, "aviary", "host.example.com")
	for address, named := range map[string]string{
		"https://api.example.com/v1":       "https:api.example.com:443",
		"https://API.example.com:443/v2/":  "https:api.example.com:443",
		"http://model.example.com:8000/v1": "http:model.example.com:8000",
		"http://localhost:11434/v1":        "http:host.example.com:11434",
		"https://[::1]/v1":                 "https:host.example.com:443",
	} {
		if !s.at(address, named) {
			t.Errorf("at(%q, %q) = false, want true", address, named)
		}
	}
	for address, named := range map[string]string{
		"http://api.example.com/v1":        "https:api.example.com:443",
		"http://api.example.com:443/v1":    "https:api.example.com:443",
		"https://api.example.com:8443/v1":  "https:api.example.com:443",
		"https://other.example.com/v1":     "https:api.example.com:443",
		"http://model.example.com:8000/v1": "http:host.example.com:8000",
		"http://10.0.0.5:8000/v1":          "http:10.0.0.5:8000",
		"not a URL":                        "https:api.example.com:443",
	} {
		if s.at(address, named) {
			t.Errorf("at(%q, %q) = true, want false", address, named)
		}
	}
	// Without a host in its place, sandboxes do not reach the local host.
	if New(nil, "aviary", "").at("http://localhost:11434/v1", "http:localhost:11434") {
		t.Error("at a local host = true without a host in its place")
	}
}
