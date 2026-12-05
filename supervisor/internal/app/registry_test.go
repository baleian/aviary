package app

import (
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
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
		{"PUT", "/v1/providers/" + created.ID, `{"space": "elsewhere", "name": "models", "url": "https://models.example.com/v1"}`},
	} {
		if code := s.refused(http.StatusBadRequest, refused.method, refused.path, refused.body); code != "invalid_request" {
			t.Errorf("%s %s: %s, want invalid_request", refused.method, refused.path, code)
		}
	}
	var replaced v1.Provider
	if s.request("PUT", "/v1/providers/"+created.ID, `{"name": "renamed", "url": "https://models.example.com/v1"}`, &replaced); replaced.Space != "default" || replaced.Name != "renamed" {
		t.Errorf("a provider replaced without its space = %+v, want it in the default space", replaced)
	}
}

// A provider's key and the values of its headers are written, never read.
func TestProvidersKeepTheirSecretsToThemselves(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	id := s.create("/v1/providers", `{"name": "models", "url": "https://models.example.com/v1",
		"headers": [{"name": "X-Tenant", "value": "acme"}], "api_key": "sk-a-key"}`)

	var read v1.Provider
	if status := s.request("GET", "/v1/providers/"+id, "", &read); status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	if read.Name != "models" || read.URL != "https://models.example.com/v1" || !read.HasAPIKey || read.APIKey != nil ||
		!reflect.DeepEqual(read.Headers, []v1.Header{{Name: "x-tenant"}}) {
		t.Errorf("provider = %+v", read)
	}
	stored, err := s.store.Provider(t.Context(), uuid.MustParse(id))
	if err != nil {
		t.Fatal(err)
	}
	if stored.APIKey != "sk-a-key" || stored.Headers[0].Value != "acme" {
		t.Errorf("stored provider = %+v", stored)
	}

	var listed v1.Providers
	s.request("GET", "/v1/providers", "", &listed)
	if len(listed.Providers) != 1 || listed.Providers[0].ID != id || listed.Providers[0].APIKey != nil {
		t.Errorf("providers = %+v", listed.Providers)
	}
}

// A provider that is replaced keeps its key and the values of its headers
// while its URL stays the same, so that they go to no other endpoint.
func TestReplacedProvidersKeepTheirSecretsAtTheSameURL(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	id := s.create("/v1/providers", `{"name": "models", "url": "https://models.example.com/v1",
		"headers": [{"name": "x-tenant", "value": "acme"}], "api_key": "sk-a-key"}`)
	path := "/v1/providers/" + id

	if status := s.request("PUT", path, `{"name": "renamed", "url": "https://models.example.com/v1",
		"headers": [{"name": "x-tenant"}]}`, nil); status != http.StatusOK {
		t.Fatalf("replace with the same URL: status %d", status)
	}
	stored, err := s.store.Provider(t.Context(), uuid.MustParse(id))
	if err != nil {
		t.Fatal(err)
	}
	if stored.Name != "renamed" || stored.APIKey != "sk-a-key" || stored.Headers[0].Value != "acme" {
		t.Errorf("stored provider = %+v", stored)
	}

	elsewhere := `"name": "models", "url": "https://elsewhere.example.com/v1"`
	s.refused(http.StatusBadRequest, "PUT", path, `{`+elsewhere+`, "headers": [{"name": "x-tenant", "value": "acme"}]}`)
	s.refused(http.StatusBadRequest, "PUT", path, `{`+elsewhere+`, "headers": [{"name": "x-tenant"}], "api_key": "sk-b"}`)
	if status := s.request("PUT", path, `{`+elsewhere+`, "api_key": ""}`, nil); status != http.StatusOK {
		t.Fatalf("replace without the key: status %d", status)
	}
	if stored, _ = s.store.Provider(t.Context(), uuid.MustParse(id)); stored.APIKey != "" || len(stored.Headers) != 0 {
		t.Errorf("stored provider = %+v", stored)
	}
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
		`{"name": "models", "url": "https://models.example.com", "api_key": "line\nbreak"}`,
		`{"name": "models", "url": "https://models.example.com", "unknown": true}`,
		`not JSON`,
	} {
		if code := s.refused(http.StatusBadRequest, "POST", "/v1/providers", body); code != "invalid_request" {
			t.Errorf("%s: code %q", body, code)
		}
	}
	var headers []v1.Header
	for range 16 {
		headers = append(headers, v1.Header{Name: "x-" + uuid.NewString(), Value: "1"})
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
		"headers": [{"name": "authorization", "value": "Bearer secret"}]}`)
	files := s.create("/v1/mcp-servers", `{"name": "files", "transport": "stdio", "command": "npx",
		"args": ["-y", "@modelcontextprotocol/server-filesystem", "/home"], "env": {"LOG_LEVEL": "debug"}}`)

	var listed v1.McpServers
	s.request("GET", "/v1/mcp-servers", "", &listed)
	if len(listed.McpServers) != 2 {
		t.Fatalf("servers = %+v", listed.McpServers)
	}
	shown, stdio := listed.McpServers[0], listed.McpServers[1]
	if shown.ID != web || shown.Transport != "http" || !reflect.DeepEqual(shown.Headers, []v1.Header{{Name: "authorization"}}) {
		t.Errorf("http server = %+v", shown)
	}
	if stdio.ID != files || stdio.Command != "npx" || len(stdio.Args) != 3 || stdio.Env["LOG_LEVEL"] != "debug" {
		t.Errorf("stdio server = %+v", stdio)
	}

	// The value of a header is kept while the URL stays the same.
	if status := s.request("PUT", "/v1/mcp-servers/"+web, `{"name": "search", "transport": "http",
		"url": "https://mcp.example.com/mcp", "headers": [{"name": "authorization"}]}`, nil); status != http.StatusOK {
		t.Fatalf("replace: status %d", status)
	}
	stored, err := s.store.McpServer(t.Context(), uuid.MustParse(web))
	if err != nil {
		t.Fatal(err)
	}
	if stored.Name != "search" || stored.Headers[0].Value != "Bearer secret" {
		t.Errorf("stored server = %+v", stored)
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
		"instructions": "Be brief.", "provider": "`+provider+`", "model": "a-model", "mcp_servers": ["`+server+`"]}`)

	var read v1.Agent
	if status := s.request("GET", "/v1/agents/"+id, "", &read); status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	if read.Name != "Reviewer" || read.Description != "Reviews changes" || read.Harness != "codex" || read.Instructions != "Be brief." ||
		read.Provider != provider || read.Model != "a-model" || !slices.Equal(read.McpServers, []string{server}) {
		t.Errorf("agent = %+v", read)
	}

	// The harness does not change.
	replaced := `"name": "Reviewer", "provider": "` + provider + `", "model": "b-model"`
	s.refused(http.StatusBadRequest, "PUT", "/v1/agents/"+id, `{`+replaced+`, "harness": "opencode"}`)
	var changed v1.Agent
	if status := s.request("PUT", "/v1/agents/"+id, `{`+replaced+`}`, &changed); status != http.StatusOK {
		t.Fatalf("replace: status %d", status)
	}
	if changed.Harness != "codex" || changed.Model != "b-model" || changed.Description != "" || len(changed.McpServers) != 0 {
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
	} {
		s.refused(http.StatusBadRequest, "POST", "/v1/agents", body)
	}

	var listed v1.Agents
	s.request("GET", "/v1/agents", "", &listed)
	if len(listed.Agents) != 1 || listed.Agents[0].ID != id {
		t.Errorf("agents = %+v", listed.Agents)
	}
	if status := s.request("DELETE", "/v1/agents/"+id, "", nil); status != http.StatusNoContent {
		t.Fatalf("delete: status %d", status)
	}
	s.refused(http.StatusNotFound, "GET", "/v1/agents/"+id, "")
	s.refused(http.StatusNotFound, "PUT", "/v1/agents/"+id, `{`+replaced+`}`)
	s.request("GET", "/v1/agents", "", &listed)
	if len(listed.Agents) != 0 {
		t.Errorf("agents after the deletion = %+v", listed.Agents)
	}
}
