package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/driver"
)

func TestHarnessesAreThoseOfTheInstallation(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	var listed v1.Harnesses
	if status := s.request("GET", "/v1/harnesses", "", &listed); status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	if want := []v1.Harness{{Name: "codex"}, {Name: "opencode"}}; !reflect.DeepEqual(listed.Harnesses, want) {
		t.Errorf("harnesses = %+v, want %+v", listed.Harnesses, want)
	}
}

// What is registered is in a space: the one that the request names, or the
// default space. A list can ask for the resources of one space. A resource
// keeps its space.
func TestRegisteredResourcesAreInSpaces(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	var spaces v1.Spaces
	if status := s.request("GET", "/v1/spaces", "", &spaces); status != http.StatusOK || len(spaces.Spaces) != 1 || spaces.Spaces[0].Name != "default" {
		t.Fatalf("GET /v1/spaces: status %d, %+v, want the default space", status, spaces)
	}
	var created v1.Provider
	if status := s.request("POST", "/v1/providers", `{"name": "models", "url": "https://models.example.com/v1"}`, &created); status != http.StatusCreated || created.Space != "default" {
		t.Fatalf("a provider that names no space: status %d, %+v, want it in the default space", status, created)
	}
	server := s.create("/v1/mcp-servers", `{"space": "default", "name": "docs", "transport": "http", "url": "https://docs.example.com/mcp"}`)
	agent := s.create("/v1/agents", `{"space": "default", "name": "an agent", "harness": "opencode", "model": "a-model", "provider": "`+created.ID+`", "mcp_servers": ["`+server+`"]}`)
	var read v1.Agent
	if s.request("GET", "/v1/agents/"+agent, "", &read); read.Space != "default" {
		t.Errorf("agent = %+v, want it in the default space", read)
	}

	var listed v1.Providers
	if status := s.request("GET", "/v1/providers?space=default", "", &listed); status != http.StatusOK || len(listed.Providers) != 1 || listed.Providers[0].Space != "default" {
		t.Errorf("the providers of the default space: status %d, %+v", status, listed)
	}
	for _, refused := range []struct{ method, path, body string }{
		{"POST", "/v1/providers", `{"space": "nowhere", "name": "models", "url": "https://models.example.com/v1"}`},
		{"GET", "/v1/agents?space=nowhere", ""},
		{"GET", "/v1/spaces/nowhere/events", ""},
	} {
		var refusal v1.Error
		if status := s.request(refused.method, refused.path, refused.body, &refusal); status != http.StatusNotFound ||
			refusal != (v1.Error{Code: "not_found", Message: `no space named "nowhere" that you may use`}) {
			t.Errorf("%s %s: %d %+v, want 404 for no such space", refused.method, refused.path, status, refusal)
		}
	}
	if code := s.refused(http.StatusBadRequest, "PUT", "/v1/providers/"+created.ID,
		`{"space": "elsewhere", "name": "models", "url": "https://models.example.com/v1"}`); code != "invalid_request" {
		t.Errorf("PUT of a provider in another space: %s, want invalid_request", code)
	}
	var replaced v1.Provider
	if s.request("PUT", "/v1/providers/"+created.ID, `{"name": "renamed", "url": "https://models.example.com/v1"}`, &replaced); replaced.Space != "default" || replaced.Name != "renamed" {
		t.Errorf("a provider replaced without its space = %+v, want it in the default space", replaced)
	}
}

// A provider's secrets are stored sealed, and responses show only that they
// are stored. Its values in plain text are stored and shown as they are.
func TestProvidersKeepTheirSecretsToThemselves(t *testing.T) {
	t.Parallel()
	i := install(t)
	s := i.supervisor()
	id := s.create("/v1/providers", `{"name": "models", "url": "https://models.example.com/v1",
		"headers": [{"name": "X-Tenant", "value": "acme"}, {"name": "x-token", "secret": {"value": "t0k3n"}}],
		"api_key": {"secret": {"value": "sk-a-key"}}}`)

	var raw json.RawMessage
	if status := s.request("GET", "/v1/providers/"+id, "", &raw); status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	var read v1.Provider
	if err := json.Unmarshal(raw, &read); err != nil {
		t.Fatal(err)
	}
	stored := &v1.Secret{Stored: true}
	if read.Name != "models" || !reflect.DeepEqual(read.APIKey, &v1.Credential{Secret: stored}) || !reflect.DeepEqual(read.Headers, []v1.Header{
		{Name: "x-tenant", Credential: v1.Credential{Value: "acme"}}, {Name: "x-token", Credential: v1.Credential{Secret: stored}},
	}) {
		t.Errorf("provider = %s", raw)
	}
	if strings.Contains(string(raw), "sk-a-key") || strings.Contains(string(raw), "t0k3n") {
		t.Errorf("the provider shows its secrets: %s", raw)
	}
	kept, err := s.store.Provider(t.Context(), uuid.MustParse(id))
	if err != nil {
		t.Fatal(err)
	}
	if kept.APIKey.Plain != "" || strings.Contains(string(kept.APIKey.Sealed), "sk-a-key") {
		t.Errorf("the stored key = %+v, want it sealed", kept.APIKey)
	}
	if key, err := i.keys.Open(kept.APIKey.Sealed, kept.KeyPlace()); err != nil || key != "sk-a-key" {
		t.Errorf("the stored key opens as %q, %v", key, err)
	}
	if token, err := i.keys.Open(kept.Headers[1].Sealed, kept.HeaderPlace("x-token")); err != nil || token != "t0k3n" {
		t.Errorf("the stored header opens as %q, %v", token, err)
	}

	var plain v1.Provider
	s.request("GET", "/v1/providers/"+s.create("/v1/providers", `{"name": "local", "url": "https://local.example.com/v1",
		"api_key": {"value": "sk-plain"}}`), "", &plain)
	if !reflect.DeepEqual(plain.APIKey, &v1.Credential{Value: "sk-plain"}) {
		t.Errorf("a key in plain text = %+v, want it shown", plain.APIKey)
	}
}

// A provider that is replaced keeps its stored secrets while its URL stays
// the same, so that they go to no other endpoint. What a response shows can
// be sent back as it is.
func TestReplacedProvidersKeepTheirSecretsAtTheSameURL(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	id := s.create("/v1/providers", `{"name": "models", "url": "https://models.example.com/v1",
		"headers": [{"name": "x-tenant", "secret": {"value": "acme"}}], "api_key": {"secret": {"value": "sk-a-key"}}}`)
	path := "/v1/providers/" + id
	before, err := s.store.Provider(t.Context(), uuid.MustParse(id))
	if err != nil {
		t.Fatal(err)
	}

	var read v1.Provider
	s.request("GET", path, "", &read)
	read.Name = "renamed"
	if status := s.request("PUT", path, encode(t, read), nil); status != http.StatusOK {
		t.Fatalf("replace with what was read: status %d", status)
	}
	after, err := s.store.Provider(t.Context(), uuid.MustParse(id))
	if err != nil {
		t.Fatal(err)
	}
	if after.Name != "renamed" || !bytes.Equal(after.APIKey.Sealed, before.APIKey.Sealed) || !bytes.Equal(after.Headers[0].Sealed, before.Headers[0].Sealed) {
		t.Errorf("stored provider = %+v, want its secrets kept", after)
	}

	elsewhere := `"name": "models", "url": "https://elsewhere.example.com/v1"`
	s.refused(http.StatusBadRequest, "PUT", path, `{`+elsewhere+`, "api_key": {"secret": {"stored": true}}}`)
	s.refused(http.StatusBadRequest, "PUT", path, `{`+elsewhere+`, "headers": [{"name": "x-tenant", "secret": {"stored": true}}]}`)
	if status := s.request("PUT", path, `{`+elsewhere+`}`, nil); status != http.StatusOK {
		t.Fatalf("replace without the key: status %d", status)
	}
	if after, _ = s.store.Provider(t.Context(), uuid.MustParse(id)); !after.APIKey.IsZero() || len(after.Headers) != 0 {
		t.Errorf("stored provider = %+v, want no key and no headers", after)
	}
}

// A GET of a provider, an MCP server or an agent tells its version in ETag,
// which follows its updated_at. A PUT with the version in If-Match replaces
// the resource only if no one replaced it meanwhile, and one without a
// version, or with If-Match: *, replaces it whatever its version.
func TestReplacingWhatWasRead(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	provider := s.provider()
	server := s.create("/v1/mcp-servers", `{"name": "web", "transport": "stdio", "command": "uvx"}`)
	agent := s.agent()
	send := func(method, path, version, body string) (int, string, refusal) {
		t.Helper()
		request, err := http.NewRequest(method, s.api+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if body != "" {
			request.Header.Set("Content-Type", "application/json")
		}
		if version != "" {
			request.Header.Set("If-Match", version)
		}
		response, err := httpClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var answer struct {
			refusal
			UpdatedAt time.Time `json:"updated_at"`
		}
		if err := json.NewDecoder(response.Body).Decode(&answer); err != nil {
			t.Fatal(err)
		}
		if tag := response.Header.Get("ETag"); method == "GET" && tag != v1.ETag(answer.UpdatedAt) {
			t.Errorf("GET %s: ETag %q, want %q from its updated_at", path, tag, v1.ETag(answer.UpdatedAt))
		}
		return response.StatusCode, response.Header.Get("ETag"), answer.refusal
	}
	for path, body := range map[string]string{
		"/v1/providers/" + provider: `{"name": "renamed", "url": "https://models.example.com/v1"}`,
		"/v1/mcp-servers/" + server: `{"name": "renamed", "transport": "stdio", "command": "uvx"}`,
		"/v1/agents/" + agent:       `{"name": "renamed", "harness": "opencode", "model": "a-model", "provider": "` + provider + `"}`,
	} {
		status, read, _ := send("GET", path, "", "")
		if status != http.StatusOK || read == "" {
			t.Fatalf("GET %s: status %d, ETag %q", path, status, read)
		}
		if status, _, _ := send("PUT", path, read, body); status != http.StatusOK {
			t.Errorf("PUT %s with the version that was read: status %d", path, status)
		}
		if status, _, refused := send("PUT", path, read, body); status != http.StatusPreconditionFailed || refused.Code != "changed" {
			t.Errorf("PUT %s with the version before: %d %+v, want 412 changed", path, status, refused)
		}
		if _, now, _ := send("GET", path, "", ""); now == read {
			t.Errorf("GET %s after PUT: ETag %q, want a new one", path, now)
		}
		for _, version := range []string{"", "*"} {
			if status, _, _ := send("PUT", path, version, body); status != http.StatusOK {
				t.Errorf("PUT %s with If-Match %q: status %d", path, version, status)
			}
		}
	}
}

// An installation without an encryption key takes no secrets, and values in
// plain text.
func TestSecretsNeedAnEncryptionKey(t *testing.T) {
	t.Parallel()
	i := install(t)
	i.keys = nil
	s := i.supervisor()
	s.refused(http.StatusBadRequest, "POST", "/v1/providers", `{"name": "models", "url": "https://models.example.com/v1",
		"api_key": {"secret": {"value": "sk-a-key"}}}`)
	s.create("/v1/providers", `{"name": "models", "url": "https://models.example.com/v1", "api_key": {"value": "sk-a-key"}}`)
}

func TestInvalidProvidersAreRefused(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	for _, body := range []string{
		`{"url": "https://models.example.com"}`,
		`{"name": "models", "url": "ftp://models.example.com"}`,
		`{"name": "models", "url": "https://user:secret@models.example.com"}`,
		`{"name": "models", "url": "https://models.example.com/v1?key=secret"}`,
		`{"name": "models", "url": "https://10.0.0.1/v1"}`,
		// Sandboxes do not reach the local host unless the installation
		// names a host in its place.
		`{"name": "models", "url": "http://localhost:11434/v1"}`,
		`{"name": "models", "url": "https://models.example.com", "headers": [{"name": "authorization", "value": "Bearer sk"}]}`,
		`{"name": "models", "url": "https://models.example.com", "headers": [{"name": "host", "value": "elsewhere"}]}`,
		`{"name": "models", "url": "https://models.example.com", "headers": [{"name": "x-aviary-mcp", "value": "1"}]}`,
		`{"name": "models", "url": "https://models.example.com", "headers": [{"name": "x-a b", "value": "1"}]}`,
		`{"name": "models", "url": "https://models.example.com", "headers": [{"name": "x-a"}]}`,
		`{"name": "models", "url": "https://models.example.com", "headers": [{"name": "x-a", "value": "1"}, {"name": "X-A", "value": "2"}]}`,
		`{"name": "models", "url": "https://models.example.com", "api_key": {"value": "line\nbreak"}}`,
		`{"name": "models", "url": "https://models.example.com", "api_key": {"secret": {"value": "line\nbreak"}}}`,
		`{"name": "models", "url": "https://models.example.com", "api_key": "sk-a-key"}`,
		`{"name": "models", "url": "https://models.example.com", "api_key": {}}`,
		`{"name": "models", "url": "https://models.example.com", "api_key": {"value": "a", "secret": {"value": "b"}}}`,
		`{"name": "models", "url": "https://models.example.com", "api_key": {"secret": {}}}`,
		`{"name": "models", "url": "https://models.example.com", "api_key": {"secret": {"stored": true}}}`,
		`{"name": "models", "url": "https://models.example.com", "unknown": true}`,
		`not JSON`,
	} {
		if code := s.refused(http.StatusBadRequest, "POST", "/v1/providers", body); code != "invalid_request" {
			t.Errorf("%s: code %q", body, code)
		}
	}
	// Sandboxes reach only the hosts that the installation allows: here
	// those of https URLs at the default port.
	for _, refused := range []struct{ path, body string }{
		{"/v1/providers", `{"name": "models", "url": "http://models.example.com/v1"}`},
		{"/v1/providers", `{"name": "models", "url": "https://models.example.com:8443/v1"}`},
		{"/v1/providers/check", `{"name": "models", "url": "http://models.example.com/v1"}`},
		{"/v1/mcp-servers", `{"name": "web", "transport": "http", "url": "http://tools.example.com/mcp"}`},
	} {
		if code := s.refused(http.StatusBadRequest, "POST", refused.path, refused.body); code != "host_not_allowed" {
			t.Errorf("%s %s: code %q, want host_not_allowed", refused.path, refused.body, code)
		}
	}
	var headers []v1.Header
	for range 16 {
		headers = append(headers, v1.Header{Name: "x-" + uuid.NewString(), Credential: v1.Credential{Value: "1"}})
	}
	s.refused(http.StatusBadRequest, "POST", "/v1/providers", encode(t, map[string]any{
		"name": "models", "url": "https://models.example.com", "headers": headers,
	}))
}

// The API takes request bodies only as JSON that says so, which a page in a
// browser cannot send to another site without its leave.
func TestRequestBodiesMustBeJSON(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	request, err := http.NewRequest("POST", s.api+"/v1/providers", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"", "text/plain", "application/x-www-form-urlencoded"} {
		request.Body = http.NoBody
		request.Header.Set("Content-Type", kind)
		response, err := httpClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusUnsupportedMediaType {
			t.Errorf("Content-Type %q: status %d", kind, response.StatusCode)
		}
	}
}

func TestAProviderInUseIsNotDeleted(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent := s.agent()
	var read v1.Agent
	s.request("GET", "/v1/agents/"+agent, "", &read)
	if code := s.refused(http.StatusConflict, "DELETE", "/v1/providers/"+read.Provider, ""); code != "provider_in_use" {
		t.Errorf("code %q", code)
	}
	if status := s.request("DELETE", "/v1/agents/"+agent, "", nil); status != http.StatusNoContent {
		t.Fatalf("delete the agent: status %d", status)
	}
	if status := s.request("DELETE", "/v1/providers/"+read.Provider, "", nil); status != http.StatusNoContent {
		t.Fatalf("delete the provider: status %d", status)
	}
	s.refused(http.StatusNotFound, "GET", "/v1/providers/"+read.Provider, "")
	s.refused(http.StatusNotFound, "GET", "/v1/providers/not-an-id", "")
}

func TestMcpServers(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	web := s.create("/v1/mcp-servers", `{"name": "Web search", "transport": "http", "url": "https://mcp.example.com/mcp",
		"headers": [{"name": "authorization", "secret": {"value": "Bearer secret"}}, {"name": "x-region", "value": "eu"}]}`)
	files := s.create("/v1/mcp-servers", `{"name": "files", "transport": "stdio", "command": "npx",
		"args": ["-y", "@modelcontextprotocol/server-filesystem", "/home"], "env": {"LOG_LEVEL": "debug"}}`)

	var listed v1.McpServers
	s.request("GET", "/v1/mcp-servers", "", &listed)
	if len(listed.McpServers) != 2 {
		t.Fatalf("servers = %+v", listed.McpServers)
	}
	shown, stdio := listed.McpServers[0], listed.McpServers[1]
	if shown.ID != web || shown.Transport != "http" || !reflect.DeepEqual(shown.Headers, []v1.Header{
		{Name: "authorization", Credential: v1.Credential{Secret: &v1.Secret{Stored: true}}}, {Name: "x-region", Credential: v1.Credential{Value: "eu"}},
	}) {
		t.Errorf("http server = %+v", shown)
	}
	if stdio.ID != files || stdio.Command != "npx" || len(stdio.Args) != 3 || stdio.Env["LOG_LEVEL"] != "debug" {
		t.Errorf("stdio server = %+v", stdio)
	}

	// A stored secret is kept while the URL stays the same.
	if status := s.request("PUT", "/v1/mcp-servers/"+web, `{"name": "search", "transport": "http",
		"url": "https://mcp.example.com/mcp", "headers": [{"name": "authorization", "secret": {"stored": true}}]}`, nil); status != http.StatusOK {
		t.Fatalf("replace: status %d", status)
	}
	stored, err := s.store.McpServer(t.Context(), uuid.MustParse(web))
	if err != nil {
		t.Fatal(err)
	}
	if value, err := s.keys.Open(stored.Headers[0].Sealed, stored.HeaderPlace("authorization")); stored.Name != "search" || err != nil || value != "Bearer secret" {
		t.Errorf("stored server = %+v, whose header opens as %q, %v", stored, value, err)
	}

	for _, body := range []string{
		`{"name": "a", "url": "https://mcp.example.com"}`,
		`{"name": "a", "transport": "sse", "url": "https://mcp.example.com"}`,
		`{"name": "a", "transport": "http", "url": "https://mcp.example.com", "command": "npx"}`,
		`{"name": "a", "transport": "stdio"}`,
		`{"name": "a", "transport": "stdio", "command": "npx", "url": "https://mcp.example.com"}`,
		`{"name": "a", "transport": "stdio", "command": "npx", "env": {"1A": "b"}}`,
		`{"name": "a", "transport": "stdio", "command": "npx", "args": ["a\u0000b"]}`,
	} {
		s.refused(http.StatusBadRequest, "POST", "/v1/mcp-servers", body)
	}

	// An agent that uses a deleted server goes on without it.
	agent := s.agent(`"mcp_servers": ["` + web + `", "` + files + `"]`)
	if status := s.request("DELETE", "/v1/mcp-servers/"+web, "", nil); status != http.StatusNoContent {
		t.Fatalf("delete: status %d", status)
	}
	var read v1.Agent
	s.request("GET", "/v1/agents/"+agent, "", &read)
	if !slices.Equal(read.McpServers, []string{files}) {
		t.Errorf("servers of the agent = %v, want %v", read.McpServers, files)
	}
}

func TestAgents(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	provider := s.provider()
	server := s.create("/v1/mcp-servers", `{"name": "files", "transport": "stdio", "command": "uvx", "args": ["mcp-server-time"]}`)
	id := s.create("/v1/agents", `{"name": "Reviewer", "description": "Reviews changes", "harness": "codex",
		"instructions": "Be brief.", "provider": "`+provider+`", "model": "a-model", "mcp_servers": ["`+server+`"],
		"examples": ["Review this", "뭐가 바뀌었어?"], "look": "wren"}`)

	var read v1.Agent
	if status := s.request("GET", "/v1/agents/"+id, "", &read); status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	if read.Name != "Reviewer" || read.Description != "Reviews changes" || read.Harness != "codex" || read.Instructions != "Be brief." ||
		read.Provider != provider || read.Model != "a-model" || !slices.Equal(read.McpServers, []string{server}) ||
		!slices.Equal(read.McpServerNames, []string{"files"}) || !slices.Equal(read.Examples, []string{"Review this", "뭐가 바뀌었어?"}) ||
		read.Look != "wren" {
		t.Errorf("agent = %+v", read)
	}

	// The harness does not change.
	replaced := `"name": "Reviewer", "provider": "` + provider + `", "model": "b-model"`
	s.refused(http.StatusBadRequest, "PUT", "/v1/agents/"+id, `{`+replaced+`, "harness": "opencode"}`)
	var changed v1.Agent
	if status := s.request("PUT", "/v1/agents/"+id, `{`+replaced+`}`, &changed); status != http.StatusOK {
		t.Fatalf("replace: status %d", status)
	}
	if changed.Harness != "codex" || changed.Model != "b-model" || changed.Description != "" || len(changed.McpServers) != 0 ||
		len(changed.Examples) != 0 || changed.Look != "" {
		t.Errorf("replaced agent = %+v", changed)
	}

	model := `"name": "a", "model": "a-model", "provider": "` + provider + `"`
	for _, body := range []string{
		`{` + model + `}`,
		`{` + model + `, "harness": "claude-code"}`,
		`{"name": "a", "harness": "opencode", "model": "a-model", "provider": "` + uuid.NewString() + `"}`,
		`{"name": "a", "harness": "opencode", "model": "a-model", "provider": "a provider"}`,
		`{"name": "a", "harness": "opencode", "provider": "` + provider + `"}`,
		`{` + model + `, "harness": "opencode", "mcp_servers": ["` + uuid.NewString() + `"]}`,
		`{` + model + `, "harness": "opencode", "mcp_servers": ["` + server + `", "` + server + `"]}`,
		`{` + model + `, "harness": "opencode", "examples": ["1", "2", "3", "4", "5", "6", "7"]}`,
		`{` + model + `, "harness": "opencode", "examples": ["Review this", " "]}`,
		`{` + model + `, "harness": "opencode", "examples": ["` + strings.Repeat("é", 501) + `"]}`,
		`{` + model + `, "harness": "opencode", "examples": ["a\u0000b"]}`,
		`{` + model + `, "harness": "opencode", "look": "` + strings.Repeat("é", 33) + `"}`,
		`{` + model + `, "harness": "opencode", "look": "\u0000"}`,
	} {
		s.refused(http.StatusBadRequest, "POST", "/v1/agents", body)
	}
	s.create("/v1/agents", `{`+model+`, "harness": "opencode", "examples": ["1", "2", "3", "4", "5", "`+strings.Repeat("é", 500)+`"],
		"look": "`+strings.Repeat("é", 32)+`"}`)

	var listed v1.Agents
	s.request("GET", "/v1/agents", "", &listed)
	if len(listed.Agents) != 2 || listed.Agents[0].ID != id || len(listed.Agents[1].Examples) != 6 {
		t.Errorf("agents = %+v", listed.Agents)
	}
	if status := s.request("DELETE", "/v1/agents/"+id, "", nil); status != http.StatusNoContent {
		t.Fatalf("delete: status %d", status)
	}
	s.refused(http.StatusNotFound, "GET", "/v1/agents/"+id, "")
	s.refused(http.StatusNotFound, "PUT", "/v1/agents/"+id, `{`+replaced+`}`)
	s.request("GET", "/v1/agents", "", &listed)
	if len(listed.Agents) != 1 || listed.Agents[0].ID == id {
		t.Errorf("agents after the deletion = %+v", listed.Agents)
	}
}

// A provider at localhost reaches the host that the installation names in its
// place, at any port, whatever hosts the installation allows.
func TestALocalProviderIsAllowedAtAnyPort(t *testing.T) {
	t.Parallel()
	s := install(t, func(c *driver.Config) { c.Localhost = "host.example.com" }).supervisor()
	if status := s.request("POST", "/v1/providers", `{"name": "local", "url": "http://localhost:47831/v1"}`, nil); status != http.StatusCreated {
		t.Errorf("POST of a provider at localhost:47831: status %d, want 201", status)
	}
}
