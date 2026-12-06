package tui

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	v1 "aviary/api/v1"
	"aviary/cli/internal/client"
)

// api is a fake of the API: it answers each request with the response that
// it has for the request's method and path, and records what it was sent.
type api struct {
	mu        sync.Mutex
	responses map[string]any
	sent      map[string]string
}

// refusal is a response that refuses a request.
type refusal struct {
	status int
	v1.Error
}

func serve(t *testing.T, responses map[string]any) (*api, *client.Client) {
	t.Helper()
	fake := &api{responses: responses, sent: map[string]string{}}
	server := httptest.NewServer(http.HandlerFunc(fake.serve))
	t.Cleanup(server.Close)
	return fake, client.New(server.URL, server.Client())
}

func (f *api) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	route := r.Method + " " + r.URL.Path
	if r.Body != nil {
		body, _ := io.ReadAll(r.Body)
		f.sent[route] = string(body)
	}
	response, found := f.responses[route]
	if !found && r.URL.RawQuery != "" {
		response, found = f.responses[route+"?"+r.URL.RawQuery]
	}
	w.Header().Set("Content-Type", "application/json")
	switch response := response.(type) {
	case refusal:
		w.WriteHeader(response.status)
		_ = json.NewEncoder(w).Encode(response.Error)
		return
	case nil:
		if !found {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(v1.Error{Code: "not_found", Message: "no " + route})
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	_ = json.NewEncoder(w).Encode(response)
}

// set replaces the response to a request.
func (f *api) set(route string, response any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.responses[route] = response
}

// body returns what the last request to the route sent.
func (f *api) body(route string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sent[route]
}

// open returns the UI over the API, as Run starts it, once it has loaded.
func open(t *testing.T, api *client.Client, space string) *app {
	t.Helper()
	e := &env{ctx: context.Background(), api: api, config: Config{API: api, Space: space}}
	first := []screen{newHome(e)}
	if space != "" {
		first = append(first, newSpaceNamed(e, space))
	}
	a := newApp(e, first...)
	a.width, a.height = 120, 40
	settle(t, a, a.Init())
	return a
}

// press sends the keys to the UI, and settles what they start.
func press(t *testing.T, a *app, keys ...string) {
	t.Helper()
	for _, k := range keys {
		_, cmd := a.Update(pressOf(k))
		settle(t, a, cmd)
	}
}

// pressOf returns the key press of a key's name, such as "enter" or "a".
func pressOf(name string) tea.KeyPressMsg {
	codes := map[string]rune{"enter": tea.KeyEnter, "esc": tea.KeyEscape, "up": tea.KeyUp, "down": tea.KeyDown, "tab": tea.KeyTab, "backspace": tea.KeyBackspace, "space": tea.KeySpace}
	if code, found := codes[name]; found {
		return tea.KeyPressMsg{Code: code}
	}
	if strings.HasPrefix(name, "ctrl+") {
		return tea.KeyPressMsg{Code: rune(name[len("ctrl+")]), Mod: tea.ModCtrl}
	}
	r := []rune(name)[0]
	return tea.KeyPressMsg{Code: r, Text: name}
}

// settle runs the command and what follows from it, as the program would,
// until nothing is left. It does not run commands that wait for time.
func settle(t *testing.T, a *app, cmd tea.Cmd) {
	t.Helper()
	queue := []tea.Cmd{cmd}
	for steps := 0; len(queue) > 0; steps++ {
		if steps > 1000 {
			t.Fatal("the UI does not settle")
		}
		next := queue[0]
		queue = queue[1:]
		if next == nil {
			continue
		}
		switch msg := next().(type) {
		case nil:
		case tea.BatchMsg:
			queue = append(queue, msg...)
		case tea.QuitMsg:
			return
		default:
			_, more := a.Update(msg)
			queue = append(queue, more)
		}
	}
}

// screenOf returns what the UI shows, without its styles.
func screenOf(a *app) string {
	return ansi.Strip(a.View().Content)
}

// shows fails the test unless the UI shows each of the texts.
func shows(t *testing.T, a *app, texts ...string) {
	t.Helper()
	shown := screenOf(a)
	for _, text := range texts {
		if !strings.Contains(shown, text) {
			t.Errorf("the screen does not show %q:\n%s", text, shown)
			return
		}
	}
}

var (
	team = v1.Space{Name: "team-a", Role: "editor", SecretProvider: &v1.SecretProvider{Vault: &v1.VaultSecret{
		Address: "https://vault.example.com", Mount: "secret", Path: "team-a/aviary",
	}}}
	models = v1.Provider{ID: "p1", Space: "team-a", Name: "models", URL: "https://models.example.com/v1",
		APIKey:  &v1.Credential{Secret: &v1.Secret{Key: "openai"}},
		Headers: []v1.Header{{Name: "x-team", Credential: v1.Credential{Value: "a"}}}}
	docs     = v1.McpServer{ID: "m1", Space: "team-a", Name: "docs", Transport: v1.TransportHTTP, URL: "https://docs.example.com/mcp"}
	reviewer = v1.Agent{ID: "a1", Space: "team-a", Name: "reviewer", Harness: "opencode", Provider: "p1", Model: "big",
		McpServers: []string{"m1"}, Instructions: "Review the change.\nBe brief."}
)

// installation returns the responses of an installation with the space
// team-a, as an editor of it sees them.
func installation() map[string]any {
	return map[string]any{
		"GET /v1/me":                          v1.Me{Kind: "person", Issuer: "https://idp.example.com", Subject: "ada", Roles: map[string]string{"team-a": "editor"}},
		"GET /v1/spaces":                      v1.Spaces{Spaces: []v1.Space{{Name: "default", Role: "member"}, team}},
		"GET /v1/agents?space=team-a":         v1.Agents{Agents: []v1.Agent{reviewer}},
		"GET /v1/providers?space=team-a":      v1.Providers{Providers: []v1.Provider{models}},
		"GET /v1/mcp-servers?space=team-a":    v1.McpServers{McpServers: []v1.McpServer{docs}},
		"GET /v1/agents?space=default":        v1.Agents{},
		"GET /v1/providers?space=default":     v1.Providers{},
		"GET /v1/mcp-servers?space=default":   v1.McpServers{},
		"GET /v1/harnesses":                   v1.Harnesses{Harnesses: []v1.Harness{{Name: "codex"}, {Name: "opencode"}}},
		"GET /v1/agents/a1/sessions?limit=50": v1.Sessions{},
	}
}

// The first screen tells who calls the API and lists the spaces that they
// see. A space shows what it holds, and opens a view of each.
func TestGoingThroughASpace(t *testing.T) {
	_, api := serve(t, installation())
	a := open(t, api, "")
	shows(t, a, "█████╗", "Signed in as ada", "default", "member", "team-a", "editor", "◆ secret store")

	press(t, a, "down", "enter")
	shows(t, a, "team-a", "your role: editor", "Agents", "1", "reviewer", "Model providers", "models",
		"MCP servers", "docs", "Secret store", "https://vault.example.com  secret/team-a/aviary")

	press(t, a, "p")
	shows(t, a, "Model providers", "models", "https://models.example.com/v1", "key openai of the secret store", "x-team: a")
	press(t, a, "esc", "m")
	shows(t, a, "docs", "http", "https://docs.example.com/mcp")
	press(t, a, "esc", "a")
	shows(t, a, "reviewer", "opencode", "big", "models", "Review the change. …")
	press(t, a, "esc", "s")
	shows(t, a, "Vault or OpenBao", "https://vault.example.com", "team-a/aviary", "openai", "key of the provider models")
}

// --space opens the space at once, and a space that the caller does not see
// says so.
func TestOpeningASpaceByName(t *testing.T) {
	_, api := serve(t, installation())
	a := open(t, api, "team-a")
	shows(t, a, "team-a", "your role: editor", "reviewer")
	if len(a.stack) != 2 {
		t.Errorf("screens = %d, want the spaces and team-a", len(a.stack))
	}
	press(t, a, "esc")
	shows(t, a, "Signed in as ada", "team-a")

	a = open(t, api, "team-b")
	shows(t, a, `you see no space named "team-b"`)
}

// A member of a space sees its agents, but not its providers, and is told
// why.
func TestAMemberSeesAgents(t *testing.T) {
	responses := installation()
	forbidden := refusal{http.StatusForbidden, v1.Error{Code: "forbidden", Message: "the caller may not do this"}}
	responses["GET /v1/providers?space=default"] = forbidden
	responses["GET /v1/mcp-servers?space=default"] = forbidden
	helper := reviewer
	helper.Space = "default"
	responses["GET /v1/agents?space=default"] = v1.Agents{Agents: []v1.Agent{helper}}
	_, api := serve(t, responses)
	a := open(t, api, "default")
	shows(t, a, "your role: member", "Agents            1    reviewer", "Model providers   -", "MCP servers       -",
		"Only the space's editors see and change its model providers and MCP servers.")
	press(t, a, "a")
	shows(t, a, "opencode", "big", "MCP servers   1")
	if strings.Contains(screenOf(a), "big of") || strings.Contains(screenOf(a), "Refused") {
		t.Errorf("the agent names a provider that the member does not see:\n%s", screenOf(a))
	}
	press(t, a, "esc", "p")
	shows(t, a, "Only the space's editors see its model providers and MCP servers.")
}

// A caller without a token is told how to sign in.
func TestSigningInIsRequired(t *testing.T) {
	_, api := serve(t, map[string]any{
		"GET /v1/me": refusal{http.StatusUnauthorized, v1.Error{Code: "unauthenticated", Message: "the request has no token"}},
	})
	a := open(t, api, "")
	shows(t, a, "Sign-in required: the request has no token. Pass a token with --token-file or $AVIARY_TOKEN_FILE.")
}
