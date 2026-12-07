package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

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

// sse is a response of server-sent events, which ends after them.
type sse string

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
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
		f.sent[route] = string(body)
	}
	response, found := f.responses[route]
	if !found && r.URL.RawQuery != "" {
		response, found = f.responses[route+"?"+r.URL.RawQuery]
	}
	w.Header().Set("Content-Type", "application/json")
	switch response := response.(type) {
	case func(body string) any:
		_ = json.NewEncoder(w).Encode(response(string(body)))
		return
	case sse:
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(response))
		return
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

// called reports whether a request was sent to the route.
func (f *api) called(route string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, sent := f.sent[route]
	return sent
}

// open returns the UI over the API, as Run starts it, once it has loaded,
// which talks to the agent if it is given one.
func open(t *testing.T, api *client.Client, space string, agent ...Remote) *app {
	t.Helper()
	config := Config{API: api, Space: space}
	if len(agent) > 0 {
		config.Talk = func(context.Context, string) (Remote, error) { return agent[0], nil }
	}
	e := &env{ctx: context.Background(), api: api, config: config}
	first := []screen{newHome(e)}
	if space != "" {
		first = append(first, newSpaceNamed(e, space))
	}
	a := newApp(e, first...)
	settle(t, a, a.Init())
	_, cmd := a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	settle(t, a, cmd)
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
	if name == "shift+enter" {
		return tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift}
	}
	r := []rune(name)[0]
	return tea.KeyPressMsg{Code: r, Text: name}
}

// typing types the text into the UI, a key at a time.
func typing(t *testing.T, a *app, text string) {
	t.Helper()
	for _, r := range text {
		_, cmd := a.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		settle(t, a, cmd)
	}
}

// settle runs the command and what follows from it, as the program would,
// until nothing is left. It does not run commands that wait for time.
func settle(t *testing.T, a *app, cmd tea.Cmd) {
	t.Helper()
	queue := []tea.Cmd{cmd}
	var seen []string
	for steps := 0; len(queue) > 0; steps++ {
		if steps > 1000 {
			t.Fatalf("the UI does not settle: %v", seen[len(seen)-10:])
		}
		next := queue[0]
		queue = queue[1:]
		if next == nil {
			continue
		}
		// A command that waits, such as a cursor's blink, is left out.
		if name := runtime.FuncForPC(reflect.ValueOf(next).Pointer()).Name(); strings.Contains(name, "Tick") || strings.Contains(strings.ToLower(name), "blink") {
			continue
		}
		done := make(chan tea.Msg, 1)
		go func() { done <- next() }()
		var got tea.Msg
		select {
		case got = <-done:
		case <-time.After(100 * time.Millisecond):
			continue
		}
		seen = append(seen, fmt.Sprintf("%T", got))
		// tea.Sequence's message runs its commands in order.
		if v := reflect.ValueOf(got); v.Kind() == reflect.Slice && v.Type().Elem() == reflect.TypeFor[tea.Cmd]() {
			var cmds []tea.Cmd
			for i := range v.Len() {
				cmds = append(cmds, v.Index(i).Interface().(tea.Cmd))
			}
			queue = append(cmds, queue...)
			continue
		}
		switch msg := got.(type) {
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
	docs = v1.McpServer{ID: "m1", Space: "team-a", Name: "docs", Transport: v1.TransportHTTP, URL: "https://docs.example.com/mcp",
		Headers: []v1.Header{{Name: "authorization", Credential: v1.Credential{Secret: &v1.Secret{Stored: true}}}}}
	reviewer = v1.Agent{ID: "a1", Space: "team-a", Name: "reviewer", Harness: "opencode", Provider: "p1", Model: "big",
		McpServers: []string{"m1"}, Instructions: "Review the change.\nBe brief."}
)

// ada is the caller of the installation, as the owner of a session names it.
var ada = &v1.Sender{Issuer: "https://idp.example.com", Subject: "ada", Name: "ada"}

// installation returns the responses of an installation with the space
// team-a, as an editor of it sees them.
func installation() map[string]any {
	return map[string]any{
		"GET /v1/me":                                       v1.Me{Kind: "person", Issuer: "https://idp.example.com", Subject: "ada", Roles: map[string]string{"team-a": "editor"}},
		"GET /v1/spaces":                                   v1.Spaces{Spaces: []v1.Space{{Name: "default", Role: "member"}, team}},
		"GET /v1/agents?space=team-a":                      v1.Agents{Agents: []v1.Agent{reviewer}},
		"GET /v1/providers?space=team-a":                   v1.Providers{Providers: []v1.Provider{models}},
		"POST /v1/providers/check":                         v1.Check{Reached: true, Status: 200, Models: []string{"big", "small"}},
		"POST /v1/mcp-servers/check":                       v1.Check{Reached: true, Status: 200, Tools: []string{"search"}},
		"GET /v1/mcp-servers?space=team-a":                 v1.McpServers{McpServers: []v1.McpServer{docs}},
		"GET /v1/agents?space=default":                     v1.Agents{},
		"GET /v1/providers?space=default":                  v1.Providers{},
		"GET /v1/mcp-servers?space=default":                v1.McpServers{},
		"GET /v1/harnesses":                                v1.Harnesses{Harnesses: []v1.Harness{{Name: "codex"}, {Name: "opencode"}}},
		"GET /v1/agents/a1/sessions?limit=50&order=active": v1.Sessions{},
		"GET /a2a/agents/a1/.well-known/agent-card.json": map[string]any{
			"supportedInterfaces": []map[string]string{{"url": "https://aviary.example.com/a2a/agents/a1"}},
		},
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
	shows(t, a, "reviewer", "opencode", "big", "models", "Review the change.", "Be brief.",
		"A2A address", "https://aviary.example.com/a2a/agents/a1")
	press(t, a, "esc", "s")
	shows(t, a, "Vault or OpenBao", "https://vault.example.com", "team-a/aviary", "openai", "key of the provider models")
}

// An agent's A2A address is the one that its card names. A client that
// forwarded a port reaches the API at an address that no one else reaches:
// its card names that, and the address is the API's path alone.
func TestAgentAddressThroughAForwardedPort(t *testing.T) {
	fake, api := serve(t, installation())
	fake.set("GET /a2a/agents/a1/.well-known/agent-card.json", map[string]any{
		"supportedInterfaces": []map[string]string{{"url": api.Address() + "/a2a/agents/a1"}},
	})
	api.Forwarded = true
	a := open(t, api, "team-a")
	press(t, a, "a")
	shows(t, a, "A2A address", "/a2a/agents/a1")
	if strings.Contains(screenOf(a), api.Address()) {
		t.Errorf("the screen names the forwarded address %s:\n%s", api.Address(), screenOf(a))
	}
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
	shows(t, a, "Sign-in required: the request has no token. Run aviary login, or pass a token with --token-file or $AVIARY_TOKEN_FILE.")
}

// An editor registers a model provider, changes it and deletes it, and the
// API's refusal says why.
func TestRegisteringAProvider(t *testing.T) {
	fake, api := serve(t, installation())
	fake.set("POST /v1/providers", v1.Provider{ID: "p2", Name: "openai"})
	fake.set("PUT /v1/providers/p1", models)
	fake.set("DELETE /v1/providers/p1", nil)
	a := open(t, api, "team-a")
	press(t, a, "p", "n")
	shows(t, a, "New model provider", "Name", "URL")
	typing(t, a, "openai")
	press(t, a, "enter")
	typing(t, a, "https://api.openai.com/v1")
	// The second option keeps the key as a secret.
	press(t, a, "enter", "down", "down", "enter")
	typing(t, a, "sk-123")
	press(t, a, "enter")
	// The headers come in a list, a header at a time.
	shows(t, a, "Headers", "None.", "a add a header")
	press(t, a, "a")
	typing(t, a, "X-Team")
	press(t, a, "enter", "enter")
	typing(t, a, "a")
	press(t, a, "enter")
	shows(t, a, "x-team", "plain text")
	press(t, a, "enter")
	// The provider is checked before it is saved.
	shows(t, a, "✓ Reached: it lists 2 models.", "save it")
	press(t, a, "enter")
	var sent v1.Provider
	if err := json.Unmarshal([]byte(fake.body("POST /v1/providers")), &sent); err != nil {
		t.Fatalf("the request = %q: %v", fake.body("POST /v1/providers"), err)
	}
	if sent.Space != "team-a" || sent.Name != "openai" || sent.URL != "https://api.openai.com/v1" || sent.APIKey == nil ||
		sent.APIKey.Secret == nil || sent.APIKey.Secret.Value != "sk-123" || len(sent.Headers) != 1 || sent.Headers[0].Value != "a" {
		t.Errorf("the provider sent = %+v", sent)
	}
	shows(t, a, "Registered the model provider openai.", "Model providers")

	// The form of a provider has what it has: here, a key of the store. One
	// that is not reached is saved after the person says so, or the person
	// goes back to the form.
	fake.set("POST /v1/providers/check", v1.Check{Reason: "the provider refused the connection"})
	press(t, a, "e")
	shows(t, a, "Change models", "https://models.example.com/v1")
	press(t, a, "enter", "enter", "enter", "enter", "enter")
	shows(t, a, "✗ Not reached: the provider refused the connection.", "save it anyway")
	var checked v1.Provider
	if err := json.Unmarshal([]byte(fake.body("POST /v1/providers/check")), &checked); err != nil || checked.ID != "p1" {
		t.Errorf("the provider checked = %+v, %v, want it with its ID, for the values that it keeps", checked, err)
	}
	press(t, a, "esc")
	shows(t, a, "Change models")
	press(t, a, "enter", "enter", "enter", "enter", "enter", "enter")
	if err := json.Unmarshal([]byte(fake.body("PUT /v1/providers/p1")), &sent); err != nil || sent.APIKey == nil ||
		sent.APIKey.Secret == nil || sent.APIKey.Secret.Key != "openai" || sent.Headers[0].Name != "x-team" {
		t.Errorf("the provider sent unchanged = %+v, %v", sent, err)
	}

	// An agent uses the provider: the UI says so and does not ask.
	press(t, a, "d")
	shows(t, a, "The agent reviewer uses it: change it first.")
	fake.set("GET /v1/agents?space=team-a", v1.Agents{})
	press(t, a, "r", "d")
	shows(t, a, "Delete the model provider \"models\"? y deletes it, any other key keeps it.")
	press(t, a, "y")
	shows(t, a, "Deleted the model provider \"models\".")

	fake.set("DELETE /v1/providers/p1", refusal{http.StatusConflict, v1.Error{Code: "provider_in_use", Message: "agents use the provider: reviewer"}})
	press(t, a, "d", "y")
	shows(t, a, "agents use the provider: reviewer")
}

// A member of a space is told that only editors register what it holds.
func TestAMemberDoesNotRegister(t *testing.T) {
	_, api := serve(t, installation())
	a := open(t, api, "default")
	press(t, a, "a", "n")
	shows(t, a, "Refused: only the space's editors register and change its agents.")
}

// An MCP server over stdio is registered with its command, its arguments,
// a line each, and its environment.
func TestRegisteringAServer(t *testing.T) {
	fake, api := serve(t, installation())
	fake.set("POST /v1/mcp-servers", v1.McpServer{ID: "m2", Name: "local"})
	a := open(t, api, "team-a")
	press(t, a, "m", "n")
	typing(t, a, "local")
	press(t, a, "enter", "down", "enter")
	typing(t, a, "uvx")
	press(t, a, "enter")
	typing(t, a, "--with")
	press(t, a, "ctrl+j")
	typing(t, a, "probe")
	press(t, a, "enter")
	typing(t, a, "WORD=plum")
	press(t, a, "enter")
	var sent v1.McpServer
	if err := json.Unmarshal([]byte(fake.body("POST /v1/mcp-servers")), &sent); err != nil || sent.Transport != v1.TransportStdio ||
		sent.Command != "uvx" || strings.Join(sent.Args, " ") != "--with probe" || sent.Env["WORD"] != "plum" {
		t.Errorf("the server sent = %+v, %v", sent, err)
	}
}

// The shortcuts take a letter in either case, as with caps lock.
func TestShortcutsTakeCapitals(t *testing.T) {
	_, api := serve(t, installation())
	a := open(t, api, "team-a")
	press(t, a, "P")
	shows(t, a, "Model providers", "models")
	press(t, a, "N")
	shows(t, a, "New model provider")
}

// A new line in a field of many lines is shift+enter where the terminal tells
// it from enter, as the hints then say, and ctrl+j in every terminal.
func TestNewLines(t *testing.T) {
	fake, api := serve(t, installation())
	fake.set("POST /v1/agents", v1.Agent{ID: "a2", Name: "writer"})
	a := open(t, api, "team-a")
	press(t, a, "a", "n")
	shows(t, a, "ctrl+j new line")
	press(t, a, "esc")
	_, cmd := a.Update(tea.KeyboardEnhancementsMsg{Flags: 1})
	settle(t, a, cmd)
	press(t, a, "n")
	shows(t, a, "shift+enter new line")
	typing(t, a, "writer")
	press(t, a, "enter", "enter", "enter", "enter", "enter", "space", "enter")
	shows(t, a, "Instructions", "shift+enter starts a new line")
	typing(t, a, "Write.")
	press(t, a, "shift+enter")
	typing(t, a, "Be brief.")
	press(t, a, "ctrl+j")
	typing(t, a, "Cite.")
	press(t, a, "enter")
	var sent v1.Agent
	if err := json.Unmarshal([]byte(fake.body("POST /v1/agents")), &sent); err != nil || sent.Instructions != "Write.\nBe brief.\nCite." {
		t.Errorf("the agent sent = %+v, %v", sent, err)
	}
}

// An MCP server at a URL is checked before it is saved, and the form says
// how many tools it lists.
func TestRegisteringAServerAtAURL(t *testing.T) {
	fake, api := serve(t, installation())
	fake.set("POST /v1/mcp-servers", v1.McpServer{ID: "m2", Name: "web"})
	a := open(t, api, "team-a")
	press(t, a, "m", "n")
	typing(t, a, "web")
	press(t, a, "enter", "enter")
	typing(t, a, "https://mcp.example.com/mcp")
	press(t, a, "enter", "enter", "enter")
	shows(t, a, "✓ Reached: it lists 1 tool.", "save it")
	press(t, a, "enter")
	var sent v1.McpServer
	if err := json.Unmarshal([]byte(fake.body("POST /v1/mcp-servers")), &sent); err != nil || sent.URL != "https://mcp.example.com/mcp" {
		t.Errorf("the server sent = %+v, %v", sent, err)
	}
	shows(t, a, "Registered the MCP server web.")
}

// The headers of an MCP server are added one at a time, each with how its
// value is kept, and the list shows them, but not a secret. A header is
// deleted, and one that is stored stays as it is.
func TestTheHeaderList(t *testing.T) {
	fake, api := serve(t, installation())
	fake.set("POST /v1/mcp-servers", v1.McpServer{ID: "m2", Name: "web"})
	fake.set("PUT /v1/mcp-servers/m1", docs)
	a := open(t, api, "team-a")
	press(t, a, "m", "n")
	typing(t, a, "web")
	press(t, a, "enter", "enter")
	typing(t, a, "https://mcp.example.com/mcp")
	press(t, a, "enter", "enter")
	shows(t, a, "Headers", "None.")
	press(t, a, "a")
	typing(t, a, "authorization")
	press(t, a, "enter", "down", "enter")
	typing(t, a, "Bearer k")
	press(t, a, "enter", "a")
	typing(t, a, "x-team")
	press(t, a, "enter", "enter")
	typing(t, a, "a")
	press(t, a, "enter")
	shows(t, a, "authorization", "secret", "••••", "x-team", "plain text")
	if strings.Contains(screenOf(a), "Bearer k") {
		t.Errorf("the list shows a secret:\n%s", screenOf(a))
	}
	// The cursor is on the header added last.
	press(t, a, "d")
	if strings.Contains(screenOf(a), "x-team") {
		t.Errorf("a deleted header is listed:\n%s", screenOf(a))
	}
	press(t, a, "enter", "enter")
	var sent v1.McpServer
	if err := json.Unmarshal([]byte(fake.body("POST /v1/mcp-servers")), &sent); err != nil || len(sent.Headers) != 1 ||
		sent.Headers[0].Name != "authorization" || sent.Headers[0].Secret == nil || sent.Headers[0].Secret.Value != "Bearer k" {
		t.Errorf("the server sent = %+v, %v", sent, err)
	}

	press(t, a, "e")
	shows(t, a, "Change docs")
	press(t, a, "enter", "enter", "enter", "enter")
	shows(t, a, "authorization", "secret", "stored")
	press(t, a, "enter", "enter")
	if err := json.Unmarshal([]byte(fake.body("PUT /v1/mcp-servers/m1")), &sent); err != nil || len(sent.Headers) != 1 ||
		sent.Headers[0].Secret == nil || !sent.Headers[0].Secret.Stored {
		t.Errorf("the server sent unchanged = %+v, %v", sent, err)
	}
}

// A server that answers but lists no tools is reached, and the warning that
// it lists none says why, with what it said, as the agent's form does.
func TestAServerThatListsNoTools(t *testing.T) {
	responses := installation()
	responses["POST /v1/mcp-servers/check"] = v1.Check{Reached: true, Status: http.StatusUnauthorized,
		Reason: "the server answered 401 Unauthorized", Message: "the token is not valid for this server"}
	fake, api := serve(t, responses)
	fake.set("POST /v1/mcp-servers", v1.McpServer{ID: "m2", Name: "web"})
	a := open(t, api, "team-a")
	press(t, a, "m", "n")
	typing(t, a, "web")
	press(t, a, "enter", "enter")
	typing(t, a, "https://mcp.example.com/mcp")
	press(t, a, "enter", "enter", "enter")
	shows(t, a, "✓ Reached.", "⚠ It lists no tools: the server answered 401 Unauthorized.",
		`It said: "the token is not valid for this server"`, "save it")
	press(t, a, "enter")
	shows(t, a, "Registered the MCP server web.")
	press(t, a, "esc", "a", "n")
	typing(t, a, "writer")
	press(t, a, "enter", "enter", "enter", "enter", "enter")
	shows(t, a, "MCP servers", "docs", "✓ reached", "⚠ no tools: 401 Unauthorized, the token is not valid for this server")
}

// An endpoint that answers but lists nothing, as a gateway may for a server
// behind it that refuses, is reached, with a warning that it lists none.
func TestAnEndpointThatListsNothing(t *testing.T) {
	responses := installation()
	responses["POST /v1/providers/check"] = v1.Check{Reached: true, Status: http.StatusOK, Models: []string{}}
	responses["POST /v1/mcp-servers/check"] = v1.Check{Reached: true, Status: http.StatusOK, Tools: []string{}}
	fake, api := serve(t, responses)
	fake.set("POST /v1/mcp-servers", v1.McpServer{ID: "m2", Name: "web"})
	a := open(t, api, "team-a")
	press(t, a, "m", "n")
	typing(t, a, "web")
	press(t, a, "enter", "enter")
	typing(t, a, "https://mcp.example.com/mcp")
	press(t, a, "enter", "enter", "enter")
	shows(t, a, "✓ Reached.", "⚠ It lists no tools.", "save it")
	if strings.Contains(screenOf(a), "anyway") {
		t.Errorf("a server that answers is saved only anyway:\n%s", screenOf(a))
	}
	press(t, a, "enter", "esc", "a", "n")
	typing(t, a, "writer")
	press(t, a, "enter", "enter", "enter")
	shows(t, a, "Model provider", "✓ reached  ⚠ no models")
	press(t, a, "enter")
	shows(t, a, "Type a model name", "⚠ the provider lists no models")
	press(t, a, "enter")
	typing(t, a, "custom")
	press(t, a, "enter")
	shows(t, a, "MCP servers", "✓ reached  ⚠ no tools")
}

// A server that answers with an error in place of its tools, as a gateway
// does when the servers behind it fail, says the error as it is checked.
func TestAnErrorInPlaceOfTools(t *testing.T) {
	responses := installation()
	responses["POST /v1/mcp-servers/check"] = v1.Check{Reached: true, Status: http.StatusOK,
		Reason: "the server answered with an error", Message: "Every MCP server in scope failed to list tools"}
	_, api := serve(t, responses)
	a := open(t, api, "team-a")
	press(t, a, "a", "n")
	typing(t, a, "writer")
	press(t, a, "enter", "enter", "enter", "enter", "enter")
	shows(t, a, "MCP servers", "⚠ no tools: the server answered with an error, Every MCP server in scope")
}

// What an endpoint says as it refuses is shown whole as it is checked, on as
// many lines as it takes, and the agent's form keeps each provider and each
// server to a line, cut where it is longer.
func TestALongRefusal(t *testing.T) {
	long := "the key is not valid here: ask the team that runs the gateway for a key of your own, " +
		"and send it in every request as the docs of the gateway say, until the end"
	refused := v1.Check{Reached: true, Status: http.StatusUnauthorized, Reason: "the endpoint answered 401 Unauthorized", Message: long}
	responses := installation()
	responses["POST /v1/providers/check"] = refused
	responses["POST /v1/mcp-servers/check"] = refused
	fake, api := serve(t, responses)
	fake.set("POST /v1/mcp-servers", v1.McpServer{ID: "m2", Name: "web"})
	a := open(t, api, "team-a")
	lineWith := func(text string) string {
		for _, line := range strings.Split(screenOf(a), "\n") {
			if strings.Contains(line, text) {
				return strings.TrimRight(line, " ")
			}
		}
		return ""
	}
	press(t, a, "m", "n")
	typing(t, a, "web")
	press(t, a, "enter", "enter")
	typing(t, a, "https://mcp.example.com/mcp")
	press(t, a, "enter", "enter", "enter")
	shows(t, a, `It said: "the key is not valid here`, `until the end"`)
	if line := lineWith(`until the end"`); !strings.HasPrefix(line, "   ") || strings.Contains(line, "It said") {
		t.Errorf("what the server said does not go on to an indented line: %q", line)
	}
	press(t, a, "enter", "esc", "a", "n")
	typing(t, a, "writer")
	press(t, a, "enter", "enter", "enter")
	shows(t, a, "Model provider", "⚠ no models: 401 Unauthorized, the key")
	if line := lineWith("https://models.example.com/v1"); !strings.HasSuffix(line, "…") {
		t.Errorf("the provider is not cut to a line: %q", line)
	}
	press(t, a, "enter", "enter")
	typing(t, a, "custom")
	press(t, a, "enter")
	shows(t, a, "MCP servers", "⚠ no tools: 401 Unauthorized, the key is not valid here")
	if line := lineWith("docs  ✓ reached"); !strings.HasSuffix(line, "…") {
		t.Errorf("the server is not cut to a line: %q", line)
	}
}

// An agent's form offers the installation's harnesses, the space's providers
// and MCP servers, with what their checks found, and takes its instructions
// on many lines.
func TestRegisteringAnAgent(t *testing.T) {
	fake, api := serve(t, installation())
	fake.set("POST /v1/agents", v1.Agent{ID: "a2", Name: "writer"})
	a := open(t, api, "team-a")
	press(t, a, "a", "n")
	shows(t, a, "New agent", "Harness", "codex", "opencode")
	typing(t, a, "writer")
	press(t, a, "enter")
	typing(t, a, "Writes notes")
	press(t, a, "enter", "down", "enter")
	shows(t, a, "Model provider", "models", "✓ 2 models")
	press(t, a, "enter")
	// The provider's models are offered.
	shows(t, a, "Model", "big", "small", "Type a model name")
	press(t, a, "enter")
	shows(t, a, "MCP servers", "docs", "✓ 1 tool")
	press(t, a, "space", "enter")
	typing(t, a, "Write.")
	press(t, a, "ctrl+j")
	typing(t, a, "Be brief.")
	press(t, a, "enter")
	var sent v1.Agent
	if err := json.Unmarshal([]byte(fake.body("POST /v1/agents")), &sent); err != nil || sent.Space != "team-a" || sent.Name != "writer" ||
		sent.Description != "Writes notes" || sent.Harness != "opencode" || sent.Provider != "p1" || sent.Model != "big" ||
		strings.Join(sent.McpServers, ",") != "m1" || sent.Instructions != "Write.\nBe brief." {
		t.Errorf("the agent sent = %+v, %v", sent, err)
	}
	shows(t, a, "Registered the agent writer.")
}

// Where the provider's models do not load, the form says why, and takes a
// model that is typed.
func TestAModelThatIsTyped(t *testing.T) {
	responses := installation()
	responses["POST /v1/providers/check"] = v1.Check{Reason: "the provider refused the connection"}
	fake, api := serve(t, responses)
	fake.set("POST /v1/agents", v1.Agent{ID: "a2", Name: "writer"})
	a := open(t, api, "team-a")
	press(t, a, "a", "n")
	typing(t, a, "writer")
	press(t, a, "enter", "enter", "enter", "enter")
	shows(t, a, "Type a model name", "the provider refused the connection")
	press(t, a, "enter")
	typing(t, a, "custom")
	press(t, a, "enter", "enter", "enter")
	var sent v1.Agent
	if err := json.Unmarshal([]byte(fake.body("POST /v1/agents")), &sent); err != nil || sent.Model != "custom" {
		t.Errorf("the agent sent = %+v, %v", sent, err)
	}
}

// @ picks a file of an agent, as agents create -f takes it, from the folder
// in which aviary runs, and fills the form with it.
func TestAnAgentFromAFile(t *testing.T) {
	folder := t.TempDir()
	if err := os.MkdirAll(filepath.Join(folder, "agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	file := "name: from-file\nharness: opencode\nprovider: models\nmodel: big\nmcp_servers: [docs]\ninstructions: Read the file.\n"
	if err := os.WriteFile(filepath.Join(folder, "agents", "reader.yaml"), []byte(file), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "notes.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(folder)
	fake, api := serve(t, installation())
	fake.set("POST /v1/agents", v1.Agent{ID: "a3", Name: "from-file"})
	a := open(t, api, "team-a")
	press(t, a, "a", "@")
	shows(t, a, "agents/", "notes.txt")
	typing(t, a, "age")
	press(t, a, "enter")
	shows(t, a, "reader.yaml")
	press(t, a, "enter")
	shows(t, a, "New agent", "from-file")
	press(t, a, "enter", "enter", "enter", "enter", "enter", "enter", "enter")
	var sent v1.Agent
	if err := json.Unmarshal([]byte(fake.body("POST /v1/agents")), &sent); err != nil || sent.Name != "from-file" ||
		sent.Provider != "p1" || strings.Join(sent.McpServers, ",") != "m1" || sent.Instructions != "Read the file." {
		t.Errorf("the agent sent from the file = %+v, %v", sent, err)
	}

	// A file that is not an agent says why.
	if err := os.WriteFile(filepath.Join(folder, "agents", "wrong.yaml"), []byte("nmae: x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	press(t, a, "@")
	typing(t, a, "agents")
	press(t, a, "enter")
	typing(t, a, "wrong")
	press(t, a, "enter")
	shows(t, a, `unknown field "nmae"`)
}

// Changing an agent keeps its harness.
func TestChangingAnAgent(t *testing.T) {
	fake, api := serve(t, installation())
	fake.set("PUT /v1/agents/a1", reviewer)
	a := open(t, api, "team-a")
	press(t, a, "a", "e")
	shows(t, a, "Change reviewer", "opencode, which does not change")
	for range 8 {
		press(t, a, "enter")
	}
	var sent v1.Agent
	if err := json.Unmarshal([]byte(fake.body("PUT /v1/agents/a1")), &sent); err != nil || sent.Harness != "opencode" ||
		sent.Instructions != reviewer.Instructions || strings.Join(sent.McpServers, ",") != "m1" {
		t.Errorf("the agent sent unchanged = %+v, %v", sent, err)
	}
}

// sessions returns the responses of reviewer's sessions: one that goes on,
// with two turns, and one that ended.
func sessions(responses map[string]any) {
	now := time.Now()
	ongoing := v1.Session{Owner: ada, ID: "s1", AgentID: "a1", Title: "Review the release notes", Sandbox: "awake", CreatedAt: now, ActiveAt: now,
		LastTurn: &v1.Turn{ID: "t2", Seq: 2, State: "failed"}}
	ended := v1.Session{Owner: ada, ID: "s2", AgentID: "a1", Title: "Old talk", CreatedAt: now, ActiveAt: now, EndedAt: &now}
	said := func(text string) json.RawMessage {
		encoded, _ := json.Marshal(map[string]any{"role": "ROLE_USER", "parts": []map[string]string{{"text": text}}})
		return encoded
	}
	responses["GET /v1/agents/a1"] = reviewer
	responses["GET /v1/agents/a1/sessions?limit=50&order=active"] = v1.Sessions{Sessions: []v1.Session{ongoing, ended}}
	responses["GET /v1/sessions/s1"] = ongoing
	turns := []v1.Turn{
		{ID: "t2", Seq: 2, State: "failed", Message: said("And the docs?"), Sender: &v1.Sender{Name: "mia"},
			Failure: &v1.Failure{Reason: "timed_out", Message: "the turn ran for longer than 1h"}},
		{ID: "t1", Seq: 1, State: "completed", Message: said("Review the release notes"), Sender: &v1.Sender{Name: "ada"},
			ForgottenAt: &now, Items: []json.RawMessage{
				json.RawMessage(`{"type": "thought", "text": "The notes first."}`),
				json.RawMessage(`{"type": "tool_call", "id": "c1", "title": "cat NOTES.md", "status": "completed",
					"output": {"output": "v2: faster\n", "metadata": {"exit": 0}}}`),
				json.RawMessage(`{"type": "message", "text": "They say v2 is faster."}`),
			}},
	}
	responses["GET /v1/sessions/s1/turns?before=3&limit=2&preview=false"] = v1.Turns{Turns: turns}
	// The previews cut what the agent said, and the screen reads the turns
	// whole once it shows them.
	previews := slices.Clone(turns)
	previews[1].Items = append(slices.Clone(turns[1].Items[:2]), json.RawMessage(`{"type": "message", "text": "They say... [14 more bytes cut]"}`))
	responses["GET /v1/sessions/s1/turns?limit=50&preview=true"] = v1.Turns{Turns: previews}
	responses["DELETE /v1/sessions/s1"] = ongoing
}

// told returns server-sent events, each of the name with the data as JSON.
func toldAs(t *testing.T, events ...any) sse {
	t.Helper()
	var said strings.Builder
	for i := 0; i < len(events); i += 2 {
		encoded, err := json.Marshal(events[i+1])
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&said, "event: %s\ndata: %s\n\n", events[i], encoded)
	}
	return sse(said.String())
}

// The screen of a space follows the space's events, from a stream that it
// opens before it loads: what the space holds, each as it is now, what is
// gone, and the space itself.
func TestTheSpaceAsItChanges(t *testing.T) {
	responses := installation()
	critic := reviewer
	critic.Name = "critic"
	unshared := team
	unshared.SecretProvider = nil
	responses["GET /v1/spaces/team-a/events"] = toldAs(t,
		"agent", critic, "provider", v1.Provider{ID: "p2", Space: "team-a", Name: "spare", URL: "https://spare.example.com/v1"},
		"deleted", v1.Deleted{Kind: "mcp_server", ID: "m1"}, "space", unshared)
	_, api := serve(t, responses)
	a := open(t, api, "team-a")
	shows(t, a, pad("Agents", 18)+pad("1", 5)+"critic", pad("Model providers", 18)+pad("2", 5)+"models, spare",
		pad("MCP servers", 18)+pad("0", 5), pad("Secret store", 23)+"none")
}

// The screens below the space's follow what changes in it, as it tells them:
// a list of what the space holds, and an agent's screen, with its sessions,
// until the agent is deleted. Where they may have missed changes, they load
// again.
func TestFollowersOfTheSpace(t *testing.T) {
	responses := installation()
	sessions(responses)
	fake, api := serve(t, responses)
	a := open(t, api, "team-a")
	change := func(event *client.SpaceEvent) {
		t.Helper()
		settle(t, a, func() tea.Msg { return spaceChange{space: "team-a", event: event} })
	}
	press(t, a, "a")
	writer := v1.Agent{ID: "a2", Space: "team-a", Name: "writer", Harness: "codex", Provider: "p1", Model: "big"}
	change(&client.SpaceEvent{Agent: &writer})
	shows(t, a, "reviewer", "writer")
	press(t, a, "enter")
	shows(t, a, "●  Review the release notes")
	change(&client.SpaceEvent{Session: &v1.Session{Owner: ada, ID: "s1", AgentID: "a1", Title: "Review the release notes", Sandbox: "asleep",
		LastTurn: &v1.Turn{ID: "t3", Seq: 3, State: "completed"}}})
	shows(t, a, "○  Review the release notes", "completed")
	change(&client.SpaceEvent{Session: &v1.Session{Owner: ada, ID: "s3", AgentID: "a1", Title: "A new talk", Sandbox: "awake", CreatedAt: time.Now(), ActiveAt: time.Now()}})
	change(&client.SpaceEvent{Session: &v1.Session{Owner: ada, ID: "s4", AgentID: "a2", Title: "Their talk"}})
	shown := screenOf(a)
	if !strings.Contains(shown, "●  A new talk") || strings.Index(shown, "A new talk") > strings.Index(shown, "Review the release notes") ||
		strings.Contains(shown, "Their talk") {
		t.Errorf("the sessions, after a new session of the agent and one of another agent:\n%s", shown)
	}
	change(&client.SpaceEvent{Deleted: &v1.Deleted{Kind: "agent", ID: "a1"}})
	shows(t, a, "The agent was deleted.")
	// The list loads again as it shows again, as the API has it now.
	fake.set("GET /v1/agents?space=team-a", v1.Agents{Agents: []v1.Agent{reviewer, writer}})
	press(t, a, "esc")
	change(&client.SpaceEvent{Deleted: &v1.Deleted{Kind: "agent", ID: "a1"}})
	shows(t, a, "writer")
	if strings.Contains(screenOf(a), "reviewer") {
		t.Errorf("the deleted agent is listed:\n%s", screenOf(a))
	}
	scout := v1.Agent{ID: "a3", Space: "team-a", Name: "scout", Harness: "codex", Provider: "p1", Model: "big"}
	fake.set("GET /v1/agents?space=team-a", v1.Agents{Agents: []v1.Agent{scout}})
	change(nil)
	shows(t, a, "scout")
}

// An agent's screen tells what the agent is and lists its sessions, and a
// session shows its conversation.
func TestAnAgentsSessions(t *testing.T) {
	responses := installation()
	sessions(responses)
	fake, api := serve(t, responses)
	a := open(t, api, "team-a")
	press(t, a, "a", "enter")
	shows(t, a, "reviewer", "opencode · big of models · MCP: docs", "1 session goes on, 1 yours, 1 awake",
		"●  Review the release notes", "failed")
	if strings.Contains(screenOf(a), "Old talk") {
		t.Errorf("an ended session is listed:\n%s", screenOf(a))
	}
	press(t, a, "a")
	shows(t, a, "Old talk", "ended")
	press(t, a, "a")

	press(t, a, "enter")
	shows(t, a, "reviewer · Review the release notes", "● awake",
		"ada › Review the release notes", "∴ The notes first.", "● cat NOTES.md", "└ v2: faster", "They say v2 is faster.",
		"⚠ the agent no longer remembers this turn", "mia › And the docs?", "✗ failed: the turn ran for longer than 1h")
	shown := screenOf(a)
	if strings.Index(shown, "ada ›") > strings.Index(shown, "mia ›") {
		t.Errorf("the turns are not in order:\n%s", shown)
	}

	press(t, a, "esc", "x")
	shows(t, a, "End the session \"Review the release notes\" and delete its sandbox?")
	press(t, a, "y")
	shows(t, a, "Ended the session \"Review the release notes\".")
	if _, sent := fake.sent["DELETE /v1/sessions/s1"]; !sent {
		t.Error("the session was not ended")
	}
}

// The agent's sessions show whose they are, and m lists only one's own.
func TestMineOrAllSessions(t *testing.T) {
	responses := installation()
	sessions(responses)
	now := time.Now()
	carol := &v1.Sender{Issuer: "https://idp.example.com", Subject: "carol", Name: "carol"}
	responses["GET /v1/agents/a1/sessions?limit=50&order=active"] = v1.Sessions{Sessions: []v1.Session{
		{Owner: ada, ID: "s1", AgentID: "a1", Title: "Mine", Sandbox: "awake", CreatedAt: now, ActiveAt: now},
		{Owner: carol, ID: "s5", AgentID: "a1", Title: "Hers", Sandbox: "asleep", CreatedAt: now.Add(-time.Hour), ActiveAt: now.Add(-time.Hour)}}}
	responses["GET /v1/agents/a1/sessions?limit=50&mine=true&order=active"] = v1.Sessions{Sessions: []v1.Session{
		{Owner: ada, ID: "s1", AgentID: "a1", Title: "Mine", Sandbox: "awake", CreatedAt: now, ActiveAt: now}}}
	_, api := serve(t, responses)
	a := open(t, api, "team-a")
	press(t, a, "a", "enter")
	shows(t, a, "2 sessions go on, 1 yours, 1 awake", "everyone's, those that go on", "you", "carol", "Hers", "just now")
	press(t, a, "m")
	shows(t, a, "yours, those that go on")
	if strings.Contains(screenOf(a), "Hers") {
		t.Errorf("the sessions of others, listed as one's own:\n%s", screenOf(a))
	}
	press(t, a, "m")
	press(t, a, "down", "x")
	shows(t, a, "Refused: only the session's owner and administrators end it.")
}

// A form that edits what was replaced since it was read keeps its answers.
func TestSomeoneChangedIt(t *testing.T) {
	fake, api := serve(t, installation())
	fake.set("PUT /v1/agents/a1", refusal{http.StatusPreconditionFailed, v1.Error{Code: "changed", Message: "changed"}})
	a := open(t, api, "team-a")
	press(t, a, "a", "e")
	for range 8 {
		press(t, a, "enter")
	}
	shows(t, a, "Someone changed it since you opened it. esc, then open it again to see their version.", "Change reviewer")
}

// A space that the caller lost its role in takes the caller back to the
// spaces.
func TestAccessToASpaceIsLost(t *testing.T) {
	fake, api := serve(t, installation())
	a := open(t, api, "team-a")
	press(t, a, "a")
	fake.set("GET /v1/agents?space=team-a", refusal{http.StatusNotFound, v1.Error{Code: "not_found", Message: `no space named "team-a" that you may use`}})
	fake.set("GET /v1/spaces", v1.Spaces{})
	press(t, a, "r")
	shows(t, a, `You no longer have access to "team-a".`, "You have no role in any space")
}

// A conversation shows the previews of its turns, reads the newest whole,
// and the rest when it is expanded.
func TestPreviewsAreReadWhole(t *testing.T) {
	responses := installation()
	sessions(responses)
	var whole, previews []v1.Turn
	for seq := 12; seq >= 1; seq-- {
		turn := v1.Turn{ID: fmt.Sprintf("t%d", seq), Seq: seq, State: "completed", Items: []json.RawMessage{
			json.RawMessage(fmt.Sprintf(`{"type": "message", "text": "answer %d in full"}`, seq)),
		}}
		whole = append(whole, turn)
		turn.Items = []json.RawMessage{json.RawMessage(fmt.Sprintf(`{"type": "message", "text": "answer %d... [8 more bytes cut]"}`, seq))}
		previews = append(previews, turn)
	}
	responses["GET /v1/sessions/s1/turns?limit=50&preview=true"] = v1.Turns{Turns: previews}
	responses["GET /v1/sessions/s1/turns?before=13&limit=10&preview=false"] = v1.Turns{Turns: whole[:10]}
	responses["GET /v1/sessions/s1/turns?before=3&limit=2&preview=false"] = v1.Turns{Turns: whole[10:]}
	_, api := serve(t, responses)
	a := open(t, api, "team-a")
	press(t, a, "a", "enter")
	press(t, a, "enter")
	shows(t, a, "answer 12 in full")
	press(t, a, "home")
	shows(t, a, "answer 1... [8 more bytes cut]", "answer 3 in full")
	press(t, a, "ctrl+o")
	press(t, a, "home")
	shows(t, a, "answer 1 in full", "answer 2 in full")
}
