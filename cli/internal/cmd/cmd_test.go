package cmd

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	v1 "aviary/api/v1"
	"aviary/cli/internal/client"
	"aviary/cli/internal/client/idptest"
)

// TestMain keeps the commands from the token file of whoever runs the tests.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "aviary-cmd-test-")
	if err != nil {
		panic(err)
	}
	os.Setenv("HOME", home)
	status := m.Run()
	os.RemoveAll(home)
	os.Exit(status)
}

// registry is a fake API that keeps what it is sent, the queries of the
// lists that it is asked for, and the If-Match of the last replacement.
type registry struct {
	mu      sync.Mutex
	sent    map[string]json.RawMessage
	asked   map[string]string
	matched string
}

func (r *registry) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if request.Method == http.MethodGet {
		r.mu.Lock()
		if r.asked != nil {
			r.asked[request.URL.Path] = request.URL.RawQuery
		}
		r.mu.Unlock()
	}
	switch request.Method + " " + request.URL.Path {
	case "GET /v1/spaces":
		json.NewEncoder(w).Encode(v1.Spaces{Spaces: []v1.Space{{Name: "default"}, {Name: "team-a"}}})
	case "GET /v1/providers":
		json.NewEncoder(w).Encode(v1.Providers{Providers: []v1.Provider{
			{ID: "01a2-1111", Name: "models", URL: "https://models.example.com/v1", APIKey: &v1.Credential{Secret: &v1.Secret{Stored: true}}},
		}})
	case "GET /v1/mcp-servers":
		json.NewEncoder(w).Encode(v1.McpServers{McpServers: []v1.McpServer{
			{ID: "01a2-2222", Name: "files", Transport: "stdio", Command: "npx"},
			{ID: "01a2-3333", Name: "search", Transport: "http", URL: "https://mcp.example.com/mcp"},
		}})
	case "GET /v1/agents":
		json.NewEncoder(w).Encode(v1.Agents{Agents: []v1.Agent{{ID: "01a2-4444", Name: "reviewer"}}})
	case "GET /v1/agents/01a2-4444":
		json.NewEncoder(w).Encode(v1.Agent{
			ID: "01a2-4444", Name: "reviewer", Harness: "opencode", Provider: "01a2-1111", Model: "a-model", UpdatedAt: time.UnixMicro(1733480000123456),
		})
	case "PUT /v1/agents/01a2-4444":
		body, _ := io.ReadAll(request.Body)
		r.mu.Lock()
		r.sent[request.URL.Path], r.matched = body, request.Header.Get("If-Match")
		r.mu.Unlock()
		w.Write(body)
	case "GET /v1/agents/01a2-4444/sessions", "GET /v1/spaces/team-a/sessions":
		json.NewEncoder(w).Encode(v1.Sessions{Sessions: []v1.Session{
			{ID: "s1", Owner: &v1.Sender{Issuer: "https://idp.example.com", Subject: "ada", Name: "Ada"}},
		}})
	case "GET /v1/sessions/s1":
		json.NewEncoder(w).Encode(v1.Session{ID: "s1", ActiveAt: time.UnixMicro(1733480000123456).UTC()})
	case "POST /v1/sessions/s1/fork":
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(v1.Session{ID: "s2", Title: "Release notes", ForkedFrom: "s1"})
	case "POST /v1/providers", "POST /v1/agents", "POST /v1/mcp-servers":
		body, _ := io.ReadAll(request.Body)
		r.mu.Lock()
		r.sent[request.URL.Path] = body
		r.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		w.Write(body)
	case "PUT /v1/sessions/s1":
		body, _ := io.ReadAll(request.Body)
		r.mu.Lock()
		r.sent[request.URL.Path] = body
		r.mu.Unlock()
		var session v1.Session
		json.Unmarshal(body, &session)
		session.ID = "s1"
		json.NewEncoder(w).Encode(session)
	default:
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"code": "not_found", "message": "no such resource"}`))
	}
}

// body returns what the API was last sent at the path.
func (r *registry) body(path string) json.RawMessage {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sent[path]
}

// run runs the command with the arguments against the API, and returns its
// output.
func run(t *testing.T, api string, args ...string) (string, error) {
	t.Helper()
	command := root()
	var out bytes.Buffer
	command.SetOut(&out)
	command.SetErr(&out)
	command.SetArgs(append([]string{"--server", api}, args...))
	err := command.Execute()
	return out.String(), err
}

func TestRegistering(t *testing.T) {
	fake := &registry{sent: map[string]json.RawMessage{}}
	server := httptest.NewServer(fake)
	defer server.Close()
	directory := t.TempDir()
	key, token := filepath.Join(directory, "key"), filepath.Join(directory, "token")
	os.WriteFile(key, []byte("sk-a-key\n"), 0o600)
	os.WriteFile(token, []byte("Bearer secret\n"), 0o600)

	if _, err := run(t, server.URL, "providers", "create", "--name", "models", "--url", "https://models.example.com/v1",
		"--api-key-file", key, "--header-file", "X-Token="+token, "--header", "X-Tenant=acme"); err != nil {
		t.Fatal(err)
	}
	var provider v1.Provider
	json.Unmarshal(fake.body("/v1/providers"), &provider)
	if !reflect.DeepEqual(provider.APIKey, &v1.Credential{Secret: &v1.Secret{Value: "sk-a-key"}}) || !reflect.DeepEqual(provider.Headers, []v1.Header{
		{Name: "x-tenant", Credential: v1.Credential{Value: "acme"}}, {Name: "x-token", Credential: v1.Credential{Secret: &v1.Secret{Value: "Bearer secret"}}},
	}) {
		t.Errorf("provider sent = %s, want the key and x-token as secrets and x-tenant in plain text", fake.body("/v1/providers"))
	}

	// The provider and the MCP servers are named by their names or the
	// beginnings of their IDs.
	out, err := run(t, server.URL, "agents", "create", "--name", "a", "--harness", "opencode", "--provider", "models",
		"--model", "a-model", "--mcp", "files", "--mcp", "01a2-33", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var agent v1.Agent
	json.Unmarshal(fake.body("/v1/agents"), &agent)
	if agent.Provider != "01a2-1111" || strings.Join(agent.McpServers, ",") != "01a2-2222,01a2-3333" || !strings.Contains(out, `"model": "a-model"`) {
		t.Errorf("agent sent = %s, output %s", fake.body("/v1/agents"), out)
	}

	file := filepath.Join(directory, "server.yaml")
	os.WriteFile(file, []byte("name: time\ntransport: stdio\ncommand: uvx\nargs: [mcp-server-time]\n"), 0o600)
	if _, err := run(t, server.URL, "mcp", "create", "-f", file); err != nil {
		t.Fatal(err)
	}
	if sent := string(fake.body("/v1/mcp-servers")); !strings.Contains(sent, `"args":["mcp-server-time"]`) {
		t.Errorf("server sent = %s", sent)
	}
	os.WriteFile(file, []byte("name: time\nport: 1\n"), 0o600)
	if _, err := run(t, server.URL, "mcp", "create", "-f", file); err == nil {
		t.Error("a file with a field that a server does not have was taken")
	}

	if _, err := run(t, server.URL, "providers", "create", "--name", "stored", "--url", "https://models.example.com/v1",
		"--api-key-ref", "openai", "--header-ref", "X-Team=team"); err != nil {
		t.Fatal(err)
	}
	var stored v1.Provider
	json.Unmarshal(fake.body("/v1/providers"), &stored)
	if !reflect.DeepEqual(stored.APIKey, &v1.Credential{Secret: &v1.Secret{Key: "openai"}}) ||
		!reflect.DeepEqual(stored.Headers, []v1.Header{{Name: "x-team", Credential: v1.Credential{Secret: &v1.Secret{Key: "team"}}}}) {
		t.Errorf("provider sent = %s, want the key and x-team named in the secret store", fake.body("/v1/providers"))
	}
	if _, err := run(t, server.URL, "providers", "create", "--name", "stored", "--url", "https://models.example.com/v1",
		"--api-key-ref", "openai", "--api-key-file", key); err == nil {
		t.Error("a key given both from a file and in the secret store was taken")
	}

	if _, err := run(t, server.URL, "providers", "create", "--name", "gateway", "--url", "https://gateway.example.com/v1", "--user-token"); err != nil {
		t.Fatal(err)
	}
	var gateway v1.Provider
	json.Unmarshal(fake.body("/v1/providers"), &gateway)
	if gateway.Auth != v1.AuthUserToken || gateway.APIKey != nil {
		t.Errorf("provider sent = %s, want one of the user's token", fake.body("/v1/providers"))
	}

	if _, err := run(t, server.URL, "agents", "create", "--provider", "nobody"); err == nil || !strings.Contains(err.Error(), `no model provider is "nobody"`) {
		t.Errorf("an agent of a provider that does not exist: %v", err)
	}
	if _, err := run(t, server.URL, "providers", "list", "-o", "xml"); err == nil {
		t.Error("an output format that does not exist was taken")
	}
}

// sessions update gives a session the title of --title, which it needs.
func TestTitlingASession(t *testing.T) {
	fake := &registry{sent: map[string]json.RawMessage{}}
	server := httptest.NewServer(fake)
	defer server.Close()
	title := func() string {
		var session v1.Session
		json.Unmarshal(fake.body("/v1/sessions/s1"), &session)
		return session.Title
	}
	out, err := run(t, server.URL, "sessions", "update", "s1", "--title", "Release notes")
	if err != nil || title() != "Release notes" || !strings.Contains(out, "Release notes") {
		t.Errorf("sessions update --title: %q, %v, sent the title %q", out, err, title())
	}
	if _, err := run(t, server.URL, "sessions", "update", "s1"); err == nil || !strings.Contains(err.Error(), "--title") {
		t.Errorf("sessions update without --title: %v", err)
	}
}

// update reads the resource, and replaces it with what its flags change only
// if no one replaced it meanwhile.
func TestUpdatingWhatWasRead(t *testing.T) {
	fake := &registry{sent: map[string]json.RawMessage{}}
	server := httptest.NewServer(fake)
	defer server.Close()
	if _, err := run(t, server.URL, "agents", "update", "reviewer", "--name", "renamed"); err != nil {
		t.Fatal(err)
	}
	sent := fake.body("/v1/agents/01a2-4444")
	var agent v1.Agent
	json.Unmarshal(sent, &agent)
	fake.mu.Lock()
	matched := fake.matched
	fake.mu.Unlock()
	if agent.Name != "renamed" || agent.Model != "a-model" || matched != `"1733480000123456"` {
		t.Errorf("agent sent = %s with If-Match %q, want the agent as read, renamed, with its version", sent, matched)
	}
}

// sessions fork shows the session that goes on from the one that it names.
func TestForkingASession(t *testing.T) {
	server := httptest.NewServer(&registry{sent: map[string]json.RawMessage{}})
	defer server.Close()
	out, err := run(t, server.URL, "sessions", "fork", "s1")
	if err != nil || !strings.Contains(out, "s2") || !strings.Contains(out, "Release notes") {
		t.Errorf("sessions fork: %q, %v; want the fork", out, err)
	}
	if _, err := run(t, server.URL, "sessions", "fork", "s9"); err == nil {
		t.Error("sessions fork of no session succeeded")
	}
}

// sessions list shows whose each session is, lists only the caller's own
// with --mine, those that were active last first with --order active, and
// those of the space's agents without an agent.
func TestListingSessions(t *testing.T) {
	fake := &registry{sent: map[string]json.RawMessage{}, asked: map[string]string{}}
	server := httptest.NewServer(fake)
	defer server.Close()
	t.Setenv("AVIARY_SPACE", "")
	query := func(path string) string {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return fake.asked[path]
	}
	const agent = "/v1/agents/01a2-4444/sessions"
	if out, err := run(t, server.URL, "sessions", "list", "reviewer"); err != nil || query(agent) != "limit=20" || !strings.Contains(out, "Ada") {
		t.Errorf("sessions list: %q, %v, asked for %q", out, err, query(agent))
	}
	if _, err := run(t, server.URL, "sessions", "list", "reviewer", "--mine"); err != nil || query(agent) != "limit=20&mine=true" {
		t.Errorf("sessions list --mine: %v, asked for %q", err, query(agent))
	}
	// The page after a session by activity begins where it was active last.
	if _, err := run(t, server.URL, "sessions", "list", "reviewer", "--order", "active", "--before", "s1"); err != nil ||
		query(agent) != "before=2024-12-06T10%3A13%3A20.123456Z%2Cs1&limit=20&order=active" {
		t.Errorf("sessions list --order active --before: %v, asked for %q", err, query(agent))
	}
	if _, err := run(t, server.URL, "sessions", "list", "--space", "team-a", "--order", "active"); err != nil ||
		query("/v1/spaces/team-a/sessions") != "limit=20&order=active" {
		t.Errorf("sessions list --space: %v, asked for %q", err, query("/v1/spaces/team-a/sessions"))
	}
	if _, err := run(t, server.URL, "sessions", "list"); err == nil || !strings.Contains(err.Error(), "--space") {
		t.Errorf("sessions list without an agent or a space: %v", err)
	}
}

// --space or $AVIARY_SPACE names the space that commands list and create in.
// Without either, they list from every space and create in the default one.
func TestTheSpace(t *testing.T) {
	fake := &registry{sent: map[string]json.RawMessage{}, asked: map[string]string{}}
	server := httptest.NewServer(fake)
	defer server.Close()
	t.Setenv("AVIARY_SPACE", "")
	query := func() string {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return fake.asked["/v1/providers"]
	}
	created := func() string {
		var provider v1.Provider
		json.Unmarshal(fake.body("/v1/providers"), &provider)
		return provider.Space
	}
	create := []string{"providers", "create", "--name", "models", "--url", "https://models.example.com/v1"}

	if _, err := run(t, server.URL, "providers", "list"); err != nil || query() != "" {
		t.Errorf("a list without a space asked for %q, %v, want every space", query(), err)
	}
	if _, err := run(t, server.URL, create...); err != nil || created() != "" {
		t.Errorf("a provider created without a space named %q, %v, want none", created(), err)
	}
	if _, err := run(t, server.URL, "--space", "team-a", "providers", "list"); err != nil || query() != "space=team-a" {
		t.Errorf("a list with --space asked for %q, %v", query(), err)
	}
	if _, err := run(t, server.URL, append([]string{"--space", "team-a"}, create...)...); err != nil || created() != "team-a" {
		t.Errorf("a provider created with --space named %q, %v", created(), err)
	}
	t.Setenv("AVIARY_SPACE", "team-b")
	if _, err := run(t, server.URL, "providers", "list"); err != nil || query() != "space=team-b" {
		t.Errorf("a list with $AVIARY_SPACE asked for %q, %v", query(), err)
	}
	out, err := run(t, server.URL, "spaces", "list")
	if err != nil || !strings.Contains(out, "team-a") {
		t.Errorf("spaces list: %q, %v", out, err)
	}
}

// With --token-file or $AVIARY_TOKEN_FILE, each request carries the token in
// the file, read anew for each.
func TestSigningIn(t *testing.T) {
	var mu sync.Mutex
	var sent []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		mu.Lock()
		sent = append(sent, request.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v1.Me{
			Kind: "person", Issuer: "https://idp.example.com", Subject: "alice", Roles: map[string]string{"team-b": "member", "team-a": "editor"},
		})
	}))
	defer server.Close()
	last := func() string {
		mu.Lock()
		defer mu.Unlock()
		return sent[len(sent)-1]
	}
	t.Setenv("AVIARY_TOKEN_FILE", "")
	file := filepath.Join(t.TempDir(), "token")

	if out, err := run(t, server.URL, "whoami"); err != nil || last() != "" || !strings.Contains(out, "alice") || !strings.Contains(out, "team-a=editor,team-b=member") {
		t.Errorf("whoami without a token file: %q, %v, sent %q", out, err, last())
	}
	os.WriteFile(file, []byte("first\n"), 0o600)
	if _, err := run(t, server.URL, "--token-file", file, "whoami"); err != nil || last() != "Bearer first" {
		t.Errorf("whoami with --token-file: %v, sent %q", err, last())
	}
	os.WriteFile(file, []byte("second"), 0o600)
	t.Setenv("AVIARY_TOKEN_FILE", file)
	if _, err := run(t, server.URL, "whoami", "-o", "json"); err != nil || last() != "Bearer second" {
		t.Errorf("whoami with $AVIARY_TOKEN_FILE: %v, sent %q", err, last())
	}
	if _, err := run(t, server.URL, "--token-file", file+".missing", "whoami"); err == nil {
		t.Error("a token file that does not exist was taken")
	}
}

// login signs in to the identity provider that the API names, and keeps the
// token in the default token file, which the other commands send, and
// logout deletes it.
func TestLoggingIn(t *testing.T) {
	provider := idptest.New(t, true)
	named := true
	var mu sync.Mutex
	var sent []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, request.Header.Get("Authorization"))
		switch request.URL.Path {
		case "/v1/auth":
			told := v1.Auth{Issuers: []string{provider.URL}}
			if named {
				told.CLI = &v1.AuthClient{Issuer: provider.URL, ClientID: idptest.ClientID}
			}
			json.NewEncoder(w).Encode(told)
		case "/v1/me":
			json.NewEncoder(w).Encode(v1.Me{Kind: "person", Issuer: provider.URL, Subject: "ada", Name: "Ada"})
		}
	}))
	defer server.Close()
	last := func() string {
		mu.Lock()
		defer mu.Unlock()
		return sent[len(sent)-1]
	}
	t.Setenv("AVIARY_TOKEN_FILE", "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	file := filepath.Join(home, ".config", "aviary", "token")

	out, err := run(t, server.URL, "login")
	if err != nil || !strings.Contains(out, "WDJB-MJHT") || !strings.Contains(out, "Signed in as Ada.") {
		t.Fatalf("login: %q, %v", out, err)
	}
	if kept, err := os.ReadFile(file); err != nil || strings.TrimSpace(string(kept)) != provider.Token() {
		t.Errorf("the token file has %q, %v, want the provider's token", kept, err)
	}
	if _, err := run(t, server.URL, "whoami"); err != nil || last() != "Bearer "+provider.Token() {
		t.Errorf("whoami after login: %v, sent %q", err, last())
	}
	if _, err := run(t, server.URL, "logout"); err != nil {
		t.Fatal(err)
	}
	for _, each := range []string{file, client.RefreshFile(file)} {
		if _, err := os.Stat(each); !os.IsNotExist(err) {
			t.Errorf("%s is left after logout: %v", each, err)
		}
	}
	if _, err := run(t, server.URL, "whoami"); err != nil || last() != "" {
		t.Errorf("whoami after logout: %v, sent %q", err, last())
	}
	mu.Lock()
	named = false
	mu.Unlock()
	if out, err := run(t, server.URL, "login"); err == nil || !strings.Contains(err.Error(), "auth.cli") {
		t.Errorf("login where the installation names no client: %q, %v", out, err)
	}
}
