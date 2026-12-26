package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	credprovider "go.ate.dev/substrate/api/credprovider/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/auth"
	"aviary/supervisor/internal/auth/authtest"
	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/gateway"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/sandbox/runnertest"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

// signingIn returns an installation where callers sign in, as signInTo has
// them.
func signingIn(t *testing.T) (*installation, *authtest.Issuer) {
	t.Helper()
	i := install(t)
	return i, signInTo(t, i)
}

// signInTo has the callers of the installation sign in with tokens of the
// issuer that it returns, of whom those in the group aviary-admins
// administer it.
func signInTo(t *testing.T, i *installation) *authtest.Issuer {
	t.Helper()
	issuer := authtest.New(t)
	people, err := auth.NewPeople([]auth.Issuer{{URL: issuer.URL, CABundle: issuer.CA()}})
	if err != nil {
		t.Fatal(err)
	}
	i.people, i.admins = people, []auth.Rule{{Claim: "groups", Values: []string{"aviary-admins"}}}
	return issuer
}

// bearing sends requests with a bearer token.
type bearing struct {
	token string
	next  http.RoundTripper
}

func (b bearing) RoundTrip(request *http.Request) (*http.Response, error) {
	request = request.Clone(request.Context())
	request.Header.Set("Authorization", "Bearer "+b.token)
	return b.next.RoundTrip(request)
}

// requestAs sends an API request with the token, as request does, and also
// returns the response's headers.
func (s *supervisor) requestAs(token, method, path, body string, into any) (int, http.Header) {
	s.t.Helper()
	request, err := http.NewRequest(method, s.api+path, strings.NewReader(body))
	if err != nil {
		s.t.Fatal(err)
	}
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := (&http.Client{Transport: bearing{token, httpClient.Transport}}).Do(request)
	if err != nil {
		s.t.Fatal(err)
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(response.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	if into != nil {
		if err := json.Unmarshal(answer, into); err != nil {
			s.t.Fatalf("%s %s: decode response %d %s: %v", method, path, response.StatusCode, answer, err)
		}
	}
	return response.StatusCode, response.Header
}

// remoteAs returns an A2A client of the agent that sends the token, and asks
// for the extensions, if any.
func (s *supervisor) remoteAs(agent, token string, extensions ...string) *a2aclient.Client {
	s.t.Helper()
	return s.remoteVia(agent, a2a.TransportProtocolHTTPJSON, bearing{token, httpClient.Transport}, extensions...)
}

// Where callers sign in, a request needs a token of one of the issuers. An
// administrator has access to every space. The agents' cards name the issuers, and
// GET /v1/auth tells anyone the issuers and the client of command-line
// tools.
func TestCallersSignIn(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	i.cli = &v1.AuthClient{Issuer: issuer.URL, ClientID: "aviary-cli", Scopes: []string{"openid", "offline_access"}}
	s := i.supervisor()
	alice := issuer.TokenWith(t, map[string]any{"sub": "alice", "preferred_username": "Alice", "groups": []string{"aviary-admins"}})
	bob := issuer.TokenWith(t, map[string]any{"sub": "bob", "groups": []string{"team-a"}})

	status, headers := s.requestAs("", "GET", "/v1/agents", "", nil)
	if status != http.StatusUnauthorized || !strings.HasPrefix(headers.Get("WWW-Authenticate"), "Bearer") {
		t.Errorf("a request without a token: status %d, WWW-Authenticate %q", status, headers.Get("WWW-Authenticate"))
	}
	if status, _ := s.requestAs(authtest.New(t).TokenWith(t, map[string]any{"sub": "eve"}), "GET", "/v1/agents", "", nil); status != http.StatusUnauthorized {
		t.Errorf("a request with a token of another issuer: status %d, want 401", status)
	}
	if status, _ := s.requestAs("", "GET", "/healthz", "", nil); status != http.StatusNoContent {
		t.Errorf("GET /healthz without a token: status %d, want 204", status)
	}
	eventually(t, "GET /readyz without a token", func() bool {
		status, _ := s.requestAs("", "GET", "/readyz", "", nil)
		return status == http.StatusNoContent
	})
	var told v1.Auth
	if status, _ := s.requestAs("", "GET", "/v1/auth", "", &told); status != http.StatusOK || !slices.Equal(told.Issuers, []string{issuer.URL}) ||
		told.CLI == nil || told.CLI.ClientID != "aviary-cli" || told.CLI.Issuer != issuer.URL || len(told.CLI.Scopes) != 2 {
		t.Errorf("GET /v1/auth without a token: status %d, %+v", status, told)
	}

	var me, bobs v1.Me
	if s.requestAs(alice, "GET", "/v1/me", "", &me); me.Kind != "person" || me.Subject != "alice" || me.Issuer != issuer.URL || me.Name != "Alice" || !me.Admin {
		t.Errorf("alice is %+v, want an administrator named Alice", me)
	}
	if s.requestAs(bob, "GET", "/v1/me", "", &bobs); bobs.Subject != "bob" || bobs.Name != "" || bobs.Admin || bobs.Roles != nil {
		t.Errorf("bob is %+v, want no administrator, without a name or roles", bobs)
	}

	var provider v1.Provider
	if status, _ := s.requestAs(alice, "POST", "/v1/providers", `{"name": "models", "url": "https://models.example.com/v1", "api_key": {"secret": {"value": "sk-a-key"}}}`, &provider); status != http.StatusCreated {
		t.Fatalf("alice registers a provider: status %d", status)
	}
	var agent v1.Agent
	if status, _ := s.requestAs(alice, "POST", "/v1/agents", `{"name": "an agent", "harness": "opencode", "model": "a-model", "provider": "`+provider.ID+`"}`, &agent); status != http.StatusCreated {
		t.Fatalf("alice registers an agent: status %d", status)
	}
	var card a2a.AgentCard
	if s.requestAs(alice, "GET", "/a2a/agents/"+agent.ID+"/.well-known/agent-card.json", "", &card); len(card.SecuritySchemes) != 1 || len(card.SecurityRequirements) != 1 {
		t.Errorf("the card's security = %+v, %+v, want the issuer", card.SecuritySchemes, card.SecurityRequirements)
	}
	for _, scheme := range card.SecuritySchemes {
		if connect, ok := scheme.(a2a.OpenIDConnectSecurityScheme); !ok || connect.OpenIDConnectURL != issuer.URL+"/.well-known/openid-configuration" {
			t.Errorf("the card's scheme = %+v, want the issuer's discovery document", scheme)
		}
	}
	if status, _ := s.requestAs("", "GET", "/a2a/agents/"+agent.ID+"/.well-known/agent-card.json", "", nil); status != http.StatusUnauthorized {
		t.Errorf("the card without a token: status %d, want 401", status)
	}
	if status, _ := s.requestAs(bob, "GET", "/a2a/agents/"+agent.ID+"/.well-known/agent-card.json", "", nil); status != http.StatusNotFound {
		t.Errorf("the card for bob, who has no role in its space: status %d, want 404", status)
	}
	sent := tell(t, s.remoteAs(agent.ID, alice), saying("", "hello"))
	if sent.ContextID == "" {
		t.Errorf("alice's message = %+v, want a task of a new session", sent)
	}
}

// Where callers do not sign in, anyone may do everything.
func TestAnyoneWithoutSigningIn(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	var me v1.Me
	if status := s.request("GET", "/v1/me", "", &me); status != http.StatusOK || me.Kind != "anyone" || !me.Admin || me.Subject != "" {
		t.Errorf("GET /v1/me: status %d, %+v, want anyone who may do everything", status, me)
	}
	var told v1.Auth
	if status := s.request("GET", "/v1/auth", "", &told); status != http.StatusOK || told.Issuers == nil || len(told.Issuers) != 0 || told.CLI != nil {
		t.Errorf("GET /v1/auth: status %d, %+v, want no issuers", status, told)
	}
}

// refusedAs sends the request with the token, and returns the status and the
// code of the refusal.
func (s *supervisor) refusedAs(token, method, path, body string) (int, string) {
	s.t.Helper()
	var refusal v1.Error
	status, _ := s.requestAs(token, method, path, body, &refusal)
	return status, refusal.Code
}

// sendAs sends the message to the agent with the token, without waiting for
// its task to end.
func (s *supervisor) sendAs(token, agent string, message *a2a.Message) (*a2a.Task, error) {
	s.t.Helper()
	result, err := s.remoteAs(agent, token).SendMessage(context.Background(), &a2a.SendMessageRequest{
		Message: message, Config: &a2a.SendMessageConfig{ReturnImmediately: true},
	})
	if err != nil {
		return nil, err
	}
	task, _ := result.(*a2a.Task)
	return task, nil
}

// Where callers sign in, a caller's role in a space decides what it may do
// there: an editor registers the space's agents, model providers and MCP
// servers, and talks to its agents, a member reads them and talks to the
// agents, and others do not see the space. Editors and members read every
// session of the space's agents. Only the owner sends messages.
func TestRolesInSpaces(t *testing.T) {
	t.Parallel()
	i, client := declaring(t)
	issuer := signInTo(t, i)
	i.defaultSpace = auth.Roles{Members: []auth.Rule{{Claim: "groups", Values: []string{"team-a"}}}}
	s := i.supervisor()
	declare(t, client, "team-a", map[string]any{
		"editors": []any{map[string]any{"claim": "groups", "values": []any{"team-a-leads"}}},
		"members": []any{map[string]any{"claim": "groups", "values": []any{"team-a"}}},
	})
	eventually(t, "team-a is ready", func() bool { return atespaceOf(t, client, "team-a") != "" })
	type caller struct{ name, token string }
	as := func(name string, groups ...string) caller {
		return caller{name, issuer.TokenWith(t, map[string]any{"sub": name, "groups": groups})}
	}
	admin, lead, member, other, stranger := as("ada", "aviary-admins"), as("lee", "team-a-leads"), as("mia", "team-a"), as("max", "team-a"), as("sam")

	for _, test := range []struct {
		caller
		want map[string]string
	}{
		{admin, map[string]string{"default": "", "team-a": ""}},
		{lead, map[string]string{"team-a": "editor"}},
		{member, map[string]string{"default": "member", "team-a": "member"}},
		{stranger, map[string]string{}},
	} {
		var listed v1.Spaces
		s.requestAs(test.token, "GET", "/v1/spaces", "", &listed)
		seen := map[string]string{}
		for _, space := range listed.Spaces {
			seen[space.Name] = space.Role
		}
		if !maps.Equal(seen, test.want) {
			t.Errorf("the spaces that %s sees = %v, want %v", test.name, seen, test.want)
		}
	}
	var me v1.Me
	if s.requestAs(member.token, "GET", "/v1/me", "", &me); !maps.Equal(me.Roles, map[string]string{"default": "member", "team-a": "member"}) {
		t.Errorf("the roles of %s = %v", member.name, me.Roles)
	}

	// Only editors register what members read.
	registering := `{"space": "team-a", "name": "models", "url": "https://models.example.com/v1"}`
	var provider v1.Provider
	if status, _ := s.requestAs(lead.token, "POST", "/v1/providers", registering, &provider); status != http.StatusCreated {
		t.Fatalf("%s registers a provider: status %d", lead.name, status)
	}
	for _, test := range []struct {
		caller
		body   string
		status int
		code   string
	}{
		{member, registering, http.StatusForbidden, "forbidden"},
		{stranger, registering, http.StatusNotFound, "not_found"},
		{lead, `{"name": "models", "url": "https://models.example.com/v1"}`, http.StatusNotFound, "not_found"},
	} {
		if status, code := s.refusedAs(test.token, "POST", "/v1/providers", test.body); status != test.status || code != test.code {
			t.Errorf("%s registers %s: %d %s, want %d %s", test.name, test.body, status, code, test.status, test.code)
		}
	}
	var agent v1.Agent
	if status, _ := s.requestAs(lead.token, "POST", "/v1/agents",
		`{"space": "team-a", "name": "an agent", "harness": "opencode", "model": "a-model", "provider": "`+provider.ID+`"}`, &agent); status != http.StatusCreated {
		t.Fatalf("%s registers an agent: status %d", lead.name, status)
	}
	for _, test := range []struct {
		caller
		method, path string
		status       int
	}{
		{lead, "GET", "/v1/providers/" + provider.ID, http.StatusOK},
		{admin, "GET", "/v1/providers/" + provider.ID, http.StatusOK},
		{member, "GET", "/v1/providers/" + provider.ID, http.StatusOK},
		{stranger, "GET", "/v1/providers/" + provider.ID, http.StatusNotFound},
		{member, "PUT", "/v1/providers/" + provider.ID, http.StatusForbidden},
		{member, "DELETE", "/v1/providers/" + provider.ID, http.StatusForbidden},
		{member, "GET", "/v1/providers?space=team-a", http.StatusOK},
		{stranger, "GET", "/v1/providers?space=team-a", http.StatusNotFound},
		{member, "GET", "/v1/agents/" + agent.ID, http.StatusOK},
		{stranger, "GET", "/v1/agents/" + agent.ID, http.StatusNotFound},
		{stranger, "GET", "/v1/spaces/team-a/sessions?needs_response=true&q=review", http.StatusNotFound},
		{stranger, "GET", "/v1/spaces/team-a/sessions/stats", http.StatusNotFound},
		{stranger, "GET", "/v1/spaces/team-a/sessions/recent", http.StatusNotFound},
		{member, "DELETE", "/v1/agents/" + agent.ID, http.StatusForbidden},
		{stranger, "DELETE", "/v1/agents/" + agent.ID, http.StatusNotFound},
		{member, "GET", "/a2a/agents/" + agent.ID + "/.well-known/agent-card.json", http.StatusOK},
		{stranger, "GET", "/a2a/agents/" + agent.ID + "/.well-known/agent-card.json", http.StatusNotFound},
	} {
		if status, _ := s.requestAs(test.token, test.method, test.path, "", nil); status != test.status {
			t.Errorf("%s: %s %s: status %d, want %d", test.name, test.method, test.path, status, test.status)
		}
	}
	for _, test := range []struct {
		caller
		providers, agents int
	}{
		{admin, 1, 1}, {lead, 1, 1}, {member, 1, 1}, {stranger, 0, 0},
	} {
		var providers v1.Providers
		var agents v1.Agents
		s.requestAs(test.token, "GET", "/v1/providers", "", &providers)
		s.requestAs(test.token, "GET", "/v1/agents", "", &agents)
		if len(providers.Providers) != test.providers || len(agents.Agents) != test.agents {
			t.Errorf("%s lists %d providers and %d agents, want %d and %d",
				test.name, len(providers.Providers), len(agents.Agents), test.providers, test.agents)
		}
	}

	// Each member's session is its own.
	answered := func(sent *a2a.Task) {
		t.Helper()
		given := s.service.TurnWith(t, string(sent.ID))
		given.Tell("started", started)
		given.Tell("finished", finished)
		eventually(t, "the task completes", func() bool {
			read, err := s.remoteAs(agent.ID, admin.token).GetTask(context.Background(), &a2a.GetTaskRequest{ID: sent.ID})
			return err == nil && read.Status.State == a2a.TaskStateCompleted
		})
	}
	mine := tell(t, s.remoteAs(agent.ID, member.token), saying("", "hello"))
	answered(mine)
	theirs := tell(t, s.remoteAs(agent.ID, other.token), saying("", "hi"))
	answered(theirs)
	// Listing without a context has the same read scope as GetTask.
	for _, binding := range bindings {
		client := s.remoteVia(agent.ID, binding, bearing{member.token, httpClient.Transport})
		page, err := client.ListTasks(t.Context(), &a2a.ListTasksRequest{PageSize: 1})
		if err != nil || page.TotalSize != 2 || len(page.Tasks) != 1 || page.NextPageToken == "" {
			t.Fatalf("%s: list both members' tasks: %+v, %v", binding, page, err)
		}
		token := page.NextPageToken
		next, err := client.ListTasks(t.Context(), &a2a.ListTasksRequest{PageToken: token})
		if err != nil || next.TotalSize != 2 || len(next.Tasks) != 1 || next.Tasks[0].ID == page.Tasks[0].ID || next.NextPageToken != "" {
			t.Fatalf("%s: next context: %+v, %v", binding, next, err)
		}
		unauthorized := s.remoteVia(agent.ID, binding, bearing{stranger.token, httpClient.Transport})
		if got, err := unauthorized.ListTasks(t.Context(), &a2a.ListTasksRequest{PageToken: token}); err == nil || got != nil {
			t.Fatalf("%s: unauthorized listing with a member's page token: %+v, %v", binding, got, err)
		}
	}
	both := []string{theirs.ContextID, mine.ContextID}
	for _, test := range []struct {
		caller
		query string
		want  []string
	}{
		{member, "", both}, {lead, "", both}, {admin, "", both},
		{member, "?mine=true", []string{mine.ContextID}}, {other, "?mine=true", []string{theirs.ContextID}}, {lead, "?mine=true", nil},
	} {
		var listed v1.Sessions
		s.requestAs(test.token, "GET", "/v1/agents/"+agent.ID+"/sessions"+test.query, "", &listed)
		var ids []string
		for _, session := range listed.Sessions {
			ids = append(ids, session.ID)
		}
		if !slices.Equal(ids, test.want) {
			t.Errorf("the sessions that %s lists with %q = %v, want %v", test.name, test.query, ids, test.want)
		}
	}
	if status, code := s.refusedAs(member.token, "GET", "/v1/agents/"+agent.ID+"/sessions?mine=yes", ""); status != http.StatusBadRequest || code != "invalid_request" {
		t.Errorf("mine=yes: %d %s, want 400 invalid_request", status, code)
	}
	for _, test := range []struct {
		caller
		status int
	}{
		{member, http.StatusOK}, {admin, http.StatusOK}, {other, http.StatusOK}, {lead, http.StatusOK},
		{stranger, http.StatusNotFound},
	} {
		var read v1.Session
		if status, _ := s.requestAs(test.token, "GET", "/v1/sessions/"+mine.ContextID, "", &read); status != test.status {
			t.Errorf("%s reads the session of %s: status %d, want %d", test.name, member.name, status, test.status)
		} else if status == http.StatusOK && (read.Owner == nil || *read.Owner != (v1.Sender{Issuer: issuer.URL, Subject: member.name})) {
			t.Errorf("the owner of the session of %s, as %s reads it = %+v", member.name, test.name, read.Owner)
		}
		if status, _ := s.requestAs(test.token, "GET", "/v1/sessions/"+mine.ContextID+"/turns", "", nil); status != test.status {
			t.Errorf("%s lists the turns of the session of %s: status %d, want %d", test.name, member.name, status, test.status)
		}
	}
	// Those who only read a session do not act in it.
	if _, err := s.remoteAs(agent.ID, other.token).GetTask(context.Background(), &a2a.GetTaskRequest{ID: mine.ID}); err != nil {
		t.Errorf("%s reads the task of %s: %v", other.name, member.name, err)
	}
	if _, err := s.sendAs(other.token, agent.ID, saying(mine.ContextID, "and me")); !errors.Is(err, a2a.ErrUnauthorized) || codeOf(err) != "forbidden" {
		t.Errorf("%s sends to the context of %s: %v, want permission denied", other.name, member.name, err)
	}
	if _, err := s.remoteAs(agent.ID, lead.token).CancelTask(context.Background(), &a2a.CancelTaskRequest{ID: mine.ID}); !errors.Is(err, a2a.ErrUnauthorized) {
		t.Errorf("%s cancels the task of %s: %v, want permission denied", lead.name, member.name, err)
	}
	for _, method := range []string{"PUT", "DELETE"} {
		if status, code := s.refusedAs(lead.token, method, "/v1/sessions/"+mine.ContextID, `{"title": "theirs"}`); status != http.StatusForbidden || code != "forbidden" {
			t.Errorf("%s: %s of the session of %s: %d %s, want 403 forbidden", lead.name, method, member.name, status, code)
		}
	}
	if _, err := s.sendAs(admin.token, agent.ID, saying(mine.ContextID, "and me")); !errors.Is(err, a2a.ErrUnauthorized) || codeOf(err) != "forbidden" {
		t.Errorf("administrator sends to another owner's context: %v", err)
	}
	if status, _ := s.refusedAs(admin.token, "PUT", "/v1/sessions/"+mine.ContextID, `{"title":"renamed"}`); status != http.StatusForbidden {
		t.Errorf("administrator changes another owner's title: %d", status)
	}
	again, err := s.sendAs(member.token, agent.ID, saying(mine.ContextID, "again"))
	if err != nil {
		t.Fatalf("%s continues the session: %v", member.name, err)
	}
	answered(again)

	// Session overrides require both ownership and edit access to the space.
	var tools v1.McpServer
	if status, _ := s.requestAs(lead.token, "POST", "/v1/mcp-servers",
		`{"space": "team-a", "name": "tools", "transport": "stdio", "command": "uvx"}`, &tools); status != http.StatusCreated {
		t.Fatalf("%s registers an MCP server: status %d", lead.name, status)
	}
	for _, test := range []struct {
		caller
		method, path string
		status       int
	}{
		{member, "GET", "/v1/mcp-servers/" + tools.ID, http.StatusOK},
		{member, "GET", "/v1/mcp-servers?space=team-a", http.StatusOK},
		{member, "PUT", "/v1/mcp-servers/" + tools.ID, http.StatusForbidden},
		{member, "DELETE", "/v1/mcp-servers/" + tools.ID, http.StatusForbidden},
		{stranger, "GET", "/v1/mcp-servers/" + tools.ID, http.StatusNotFound},
		{stranger, "GET", "/v1/mcp-servers?space=team-a", http.StatusNotFound},
	} {
		if status, _ := s.requestAs(test.token, test.method, test.path, "", nil); status != test.status {
			t.Errorf("%s: %s %s: status %d, want %d", test.name, test.method, test.path, status, test.status)
		}
	}
	turnOn := "/v1/sessions/" + mine.ContextID + "/mcp-servers/" + tools.ID
	for _, test := range []struct {
		caller
		method, path, body string
	}{
		{member, "PUT", turnOn, `{"enabled": true}`},
		{member, "DELETE", "/v1/sessions/" + mine.ContextID + "/mcp-servers", ""},
		{lead, "PUT", turnOn, `{"enabled": true}`},
		{other, "PUT", turnOn, `{"enabled": true}`},
		{admin, "PUT", turnOn, `{"enabled": true}`},
		{admin, "DELETE", "/v1/sessions/" + mine.ContextID + "/mcp-servers", ""},
	} {
		if status, code := s.refusedAs(test.token, test.method, test.path, test.body); status != http.StatusForbidden || code != "forbidden" {
			t.Errorf("%s: %s %s in the session of %s: %d %s, want 403 forbidden", test.name, test.method, test.path, member.name, status, code)
		}
	}
	leads := tell(t, s.remoteAs(agent.ID, lead.token), saying("", "hello"))
	answered(leads)
	if status, _ := s.requestAs(lead.token, "PUT", "/v1/sessions/"+leads.ContextID+"/mcp-servers/"+tools.ID, `{"enabled": true}`, nil); status != http.StatusOK {
		t.Errorf("%s turns a server on in the session of its own: status %d", lead.name, status)
	}
	var withTools v1.Session
	if s.requestAs(member.token, "GET", "/v1/sessions/"+leads.ContextID, "", &withTools); len(withTools.McpServers) != 1 ||
		withTools.McpServers[0] != (v1.SessionMcpServer{ID: tools.ID, Name: "tools"}) {
		t.Errorf("the servers that %s sees in the editor's session = %+v", member.name, withTools.McpServers)
	}

	// Who reads a session reads the workspace of its sandbox, and who may
	// act in the session changes it.
	files := "/v1/sessions/" + mine.ContextID + "/workspace"
	if status, _ := s.requestAs(other.token, "GET", files, "", nil); status != http.StatusOK {
		t.Errorf("%s lists the workspace of the session of %s: status %d", other.name, member.name, status)
	}
	for _, test := range []struct{ method, path, body string }{
		{"GET", "/v1/sessions/" + mine.ContextID + "/exec", ""},
		{"PUT", files + "/content?path=notes.md", "to do"},
		{"PUT", files + "/directory?path=notes", ""},
		{"POST", files + "/move", `{"from": "notes.md", "to": "done.md"}`},
		{"DELETE", files + "?path=notes.md", ""},
	} {
		for _, who := range []caller{other, admin} {
			if status, code := s.refusedAs(who.token, test.method, test.path, test.body); status != http.StatusForbidden || code != "forbidden" {
				t.Errorf("%s: %s %s in the session of %s: %d %s, want 403 forbidden", who.name, test.method, test.path, member.name, status, code)
			}
		}
	}
	if status, _ := s.requestAs(member.token, "PUT", files+"/content?path=mine.md", "to do", nil); status != http.StatusCreated {
		t.Errorf("owner writes a file: status %d", status)
	}

	// No one can continue an ownerless session after sign-in is enabled.
	ownerless, first, _, err := s.store.CreateSession(context.Background(), uuid.MustParse(agent.ID), uuid.New(), nil, 0, nil, store.Person{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.store.CancelTurn(context.Background(), first.ID, store.Person{}, ""); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the first turn of the session without an owner ends", func() bool {
		last, err := s.store.LastTurns(context.Background(), []uuid.UUID{ownerless.ID})
		return err == nil && last[ownerless.ID].EndedAt != nil
	})
	var read v1.Session
	if status, _ := s.requestAs(member.token, "GET", "/v1/sessions/"+ownerless.ID.String(), "", &read); status != http.StatusOK || read.Owner != nil {
		t.Errorf("%s reads a session without an owner: status %d, owner %+v, want none", member.name, status, read.Owner)
	}
	if _, err := s.sendAs(member.token, agent.ID, saying(ownerless.ID.String(), "anyone there?")); !errors.Is(err, a2a.ErrUnauthorized) {
		t.Errorf("%s sends to a session without an owner: %v, want permission denied", member.name, err)
	}
	if _, err := s.sendAs(admin.token, agent.ID, saying(ownerless.ID.String(), "anyone there?")); !errors.Is(err, a2a.ErrUnauthorized) {
		t.Errorf("the administrator sends to a session without an owner: %v", err)
	}

	if status, _ := s.requestAs(other.token, "DELETE", "/v1/sessions/"+theirs.ContextID, "", nil); status != http.StatusOK {
		t.Errorf("%s ends its session: status %d", other.name, status)
	}
	if status, _ := s.requestAs(other.token, "DELETE", "/v1/sessions/"+mine.ContextID, "", nil); status != http.StatusForbidden {
		t.Errorf("%s ends the session of %s: status %d, want 403", other.name, member.name, status)
	}
	if status, _ := s.requestAs(admin.token, "DELETE", "/v1/sessions/"+mine.ContextID, "", nil); status != http.StatusOK {
		t.Errorf("the administrator ends the session of %s: status %d", member.name, status)
	}
	// Whoever may end a session may delete its record once it has ended.
	if status, _ := s.requestAs(other.token, "DELETE", "/v1/sessions/"+mine.ContextID+"/record", "", nil); status != http.StatusForbidden {
		t.Errorf("%s deletes the record of the session of %s: status %d, want 403", other.name, member.name, status)
	}
	if status, _ := s.requestAs(other.token, "DELETE", "/v1/sessions/"+theirs.ContextID+"/record", "", nil); status != http.StatusNoContent {
		t.Errorf("%s deletes the record of its session: status %d, want 204", other.name, status)
	}
	if status, _ := s.requestAs(admin.token, "DELETE", "/v1/sessions/"+mine.ContextID+"/record", "", nil); status != http.StatusNoContent {
		t.Errorf("administrator deletes another owner's ended session: status %d, want 204", status)
	}
}

// Only the owner answers. The record also identifies who cancelled a turn.
func TestSessionAnswersAndCancellation(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	i.defaultSpace = auth.Roles{Members: []auth.Rule{{Claim: "groups", Values: []string{"team-a"}}}}
	s := i.supervisor()
	admin := issuer.TokenWith(t, map[string]any{"sub": "ada", "groups": []string{"aviary-admins"}})
	owner := issuer.TokenWith(t, map[string]any{"sub": "mia", "groups": []string{"team-a"}})
	reader := issuer.TokenWith(t, map[string]any{"sub": "max", "groups": []string{"team-a"}})
	var provider v1.Provider
	var agent v1.Agent
	s.requestAs(admin, "POST", "/v1/providers", `{"name": "models", "url": "https://models.example.com/v1"}`, &provider)
	s.requestAs(admin, "POST", "/v1/agents", `{"name": "an agent", "harness": "opencode", "a2ui": true, "model": "a-model", "provider": "`+provider.ID+`"}`, &agent)
	administering, owning := s.remoteAs(agent.ID, admin, activity), s.remoteAs(agent.ID, owner)
	first := tell(t, owning, showing("", "draft a mail"))
	given := s.service.TurnWith(t, string(first.ID))
	given.Tell("started", started)
	given.Tell("surface.update", map[string]any{"id": "mail", "message": created})
	given.Tell("surface.waiting", map[string]string{"id": "mail", "request": "1"})
	eventually(t, "the surface asks for input", func() bool { return task(t, administering, first.ID).Status.State == a2a.TaskStateInputRequired })
	button := a2a.NewMessageForTask(a2a.MessageRoleUser, first, a2a.NewTextPart("Send"), acting("mail", "send", nil))
	if _, err := s.sendAs(admin, agent.ID, button); !errors.Is(err, a2a.ErrUnauthorized) {
		t.Fatalf("administrator answers the owner's surface: %v", err)
	}
	tell(t, owning, button)
	if id, _ := given.Replied(t); id != "1" {
		t.Fatalf("unexpected surface request %s", id)
	}
	given.Tell("surface.answered", map[string]any{"id": "mail", "request": "1", "text": "Send", "action": map[string]any{"name": "send"}})
	given.Tell("finished", finished)
	eventually(t, "the task completes", func() bool { return task(t, owning, first.ID).Status.State == a2a.TaskStateCompleted })

	sent := tell(t, owning, saying(first.ContextID, "clean up"))
	given = s.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)
	given.Tell("approval.requested", asks)
	var asked *a2a.Task
	eventually(t, "the task requires input", func() bool {
		asked = task(t, administering, sent.ID)
		return asked.Status.State == a2a.TaskStateInputRequired
	})
	record, _ := asked.Metadata[activity].(map[string]any)
	if sender, _ := record["sender"].(map[string]any); sender["issuer"] != issuer.URL || sender["subject"] != "mia" {
		t.Errorf("the record names %v as its sender, want mia", record["sender"])
	}
	if _, err := s.sendAs(reader, agent.ID, answering(t, asked, "1", "once")); !errors.Is(err, a2a.ErrUnauthorized) {
		t.Errorf("max answers in mia's session: %v, want permission denied", err)
	}
	for _, binding := range []a2a.TransportProtocol{a2a.TransportProtocolHTTPJSON, a2a.TransportProtocolJSONRPC} {
		client := s.remoteVia(agent.ID, binding, bearing{admin, httpClient.Transport})
		for _, message := range []*a2a.Message{saying(first.ContextID, "join"), answering(t, asked, "1", "once")} {
			var refused bool
			for event, err := range client.SendStreamingMessage(t.Context(), &a2a.SendMessageRequest{Message: message}) {
				if event != nil || !errors.Is(err, a2a.ErrUnauthorized) {
					t.Fatalf("%s: administrator received %T, %v for a forbidden message", binding, event, err)
				}
				refused = true
			}
			if !refused || given.AnswerCount() != 0 {
				t.Fatalf("%s: missing refusal or answer reached the runner", binding)
			}
		}
	}
	// Waiting work is visible to readers but actionable only for the owner.
	check := func(who, token, query string, want int) {
		t.Helper()
		var listed v1.Sessions
		status, _ := s.requestAs(token, "GET", "/v1/spaces/default/sessions?"+query, "", &listed)
		if status != http.StatusOK || len(listed.Sessions) != want ||
			(want == 1 && (listed.Sessions[0].ID != first.ContextID || listed.Sessions[0].WaitingTurnID != string(sent.ID))) {
			t.Errorf("%s lists %s: %d, %+v, want %d waiting", who, query, status, listed.Sessions, want)
		}
	}
	for _, order := range []string{"order=active&", "order=waiting&"} {
		check("reader", reader, order+"status=waiting", 1)
		check("reader", reader, order+"needs_response=true", 0)
		check("owner", owner, order+"needs_response=true&status=waiting&status=running", 1)
		check("administrator", admin, order+"needs_response=true", 0)
		check("administrator", admin, order+"needs_response=true&mine=true", 0)
	}
	check("owner", owner, "order=active&status=running", 0)
	for _, test := range []struct {
		token, query   string
		waiting, needs int64
	}{
		{reader, "", 1, 0}, {owner, "?mine=true", 1, 1}, {admin, "", 1, 0}, {admin, "?mine=true", 0, 0},
	} {
		var recent v1.RecentSessions
		status, _ := s.requestAs(test.token, "GET", "/v1/spaces/default/sessions/recent"+test.query, "", &recent)
		var waiting, needs int64
		for _, row := range recent.Sessions {
			if row.Status == "waiting" {
				waiting++
			}
			if row.NeedsResponse {
				needs++
			}
		}
		if status != http.StatusOK || waiting != test.waiting || needs != test.needs {
			t.Errorf("recent sessions: %d, %+v, want %d waiting, %d actionable", status, recent, test.waiting, test.needs)
		}
		var stats v1.SessionStats
		status, _ = s.requestAs(test.token, "GET", "/v1/spaces/default/sessions/stats"+test.query, "", &stats)
		if status != http.StatusOK || stats.Total.Waiting != test.waiting || stats.Total.NeedsResponse != test.needs {
			t.Errorf("statistics: %d, %+v, want %d waiting, %d actionable", status, stats, test.waiting, test.needs)
		}
	}
	ended := sending(t, owning, answering(t, asked, "1", "once"))
	if request, option := given.Answered(t); request != "1" || option != "once" {
		t.Errorf("the harness was given option %q for request %q", option, request)
	}
	given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
	given.Tell("finished", finished)
	if done := ended(); done.Status.State != a2a.TaskStateCompleted {
		t.Errorf("mia's task after the answer = %+v", done.Status)
	}
	check("owner", owner, "needs_response=true", 0)
	var turns v1.Turns
	s.requestAs(admin, "GET", "/v1/sessions/"+first.ContextID+"/turns?limit=1", "", &turns)
	var approval struct {
		AnsweredBy *v1.Sender `json:"answered_by"`
	}
	if len(turns.Turns) == 1 && len(turns.Turns[0].Items) == 1 {
		_ = json.Unmarshal(turns.Turns[0].Items[0], &approval)
	}
	if approval.AnsweredBy == nil || approval.AnsweredBy.Issuer != issuer.URL || approval.AnsweredBy.Subject != "mia" {
		t.Errorf("mia's turn = %+v, want its approval answered by mia", turns.Turns)
	}

	for _, test := range []struct {
		what      string
		canceller string
		by        string
	}{
		{"mia cancels her turn", owner, "mia"},
		{"the administrator cancels mia's turn", admin, "ada"},
	} {
		sent := tell(t, owning, saying(first.ContextID, "wait"))
		given := s.service.TurnWith(t, string(sent.ID))
		given.Tell("started", started)
		cancelling := s.remoteAs(agent.ID, test.canceller)
		cancelled := make(chan error, 1)
		go func() {
			read, err := cancelling.CancelTask(context.Background(), &a2a.CancelTaskRequest{ID: sent.ID})
			if err == nil && read.Status.State != a2a.TaskStateCanceled {
				err = fmt.Errorf("the task is %s", read.Status.State)
			}
			cancelled <- err
		}()
		given.Stopped(t)
		given.Tell("finished", map[string]string{"stop_reason": "cancelled"})
		if err := <-cancelled; err != nil {
			t.Errorf("%s: %v", test.what, err)
		}
		var turns v1.Turns
		s.requestAs(admin, "GET", "/v1/sessions/"+first.ContextID+"/turns?limit=1", "", &turns)
		if len(turns.Turns) != 1 || turns.Turns[0].CancelledBy == nil || turns.Turns[0].CancelledBy.Subject != test.by {
			t.Errorf("%s: the turn = %+v, want it cancelled by %s", test.what, turns.Turns, test.by)
		}
		record, _ := task(t, administering, sent.ID).Metadata[activity].(map[string]any)
		if by, _ := record["cancelled_by"].(map[string]any); by["subject"] != test.by {
			t.Errorf("%s: the task's record names %v as who cancelled it, want %s", test.what, record["cancelled_by"], test.by)
		}
	}
}

// Where callers sign in, a provider or an MCP server at a host that the
// installation names can take the token of the turn's sender in place of a
// key, which the egress gateway gives it.
func TestUserTokens(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	gatewayHost := sandbox.Host{TLS: true, Name: "gateway.example.com", Port: 443}
	i.userTokenHosts = []sandbox.Host{gatewayHost}
	s := i.supervisor()
	admin := issuer.TokenWith(t, map[string]any{"sub": "ada", "groups": []string{"aviary-admins"}})
	for _, refused := range []struct{ path, body string }{
		{"/v1/providers", `{"name": "models", "url": "https://elsewhere.example.com/v1", "auth": "user_token"}`},
		{"/v1/providers", `{"name": "models", "url": "https://gateway.example.com/v1", "auth": "user_token", "api_key": {"value": "sk"}}`},
		{"/v1/providers", `{"name": "models", "url": "https://gateway.example.com/v1", "auth": "fixed"}`},
		{"/v1/mcp-servers", `{"name": "tools", "transport": "stdio", "command": "uvx", "auth": "user_token"}`},
		{"/v1/mcp-servers", `{"name": "tools", "transport": "http", "url": "https://gateway.example.com/mcp", "auth": "user_token",
			"headers": [{"name": "authorization", "value": "Bearer a"}]}`},
		{"/v1/mcp-servers", `{"name": "tools", "transport": "http", "url": "https://elsewhere.example.com/mcp", "auth": "user_token"}`},
	} {
		if status, code := s.refusedAs(admin, "POST", refused.path, refused.body); status != http.StatusBadRequest || code != "invalid_request" {
			t.Errorf("POST %s %s: %d %s, want 400 invalid_request", refused.path, refused.body, status, code)
		}
	}
	var provider v1.Provider
	if status, _ := s.requestAs(admin, "POST", "/v1/providers", `{"name": "models", "url": "https://gateway.example.com/v1", "auth": "user_token"}`, &provider); status != http.StatusCreated || provider.Auth != v1.AuthUserToken {
		t.Fatalf("a provider of the user's token: status %d, %+v", status, provider)
	}
	var server v1.McpServer
	if status, _ := s.requestAs(admin, "POST", "/v1/mcp-servers", `{"name": "tools", "transport": "http", "url": "https://gateway.example.com/mcp",
		"auth": "user_token", "headers": [{"name": "x-region", "value": "eu"}]}`, &server); status != http.StatusCreated || server.Auth != v1.AuthUserToken {
		t.Fatalf("an MCP server of the user's token: status %d, %+v", status, server)
	}
	var agent v1.Agent
	s.requestAs(admin, "POST", "/v1/agents", `{"name": "an agent", "harness": "opencode", "model": "a-model", "provider": "`+provider.ID+
		`", "mcp_servers": ["`+server.ID+`"]}`, &agent)

	// The endpoints of each turn get the token of the latest message of the
	// turn's sender, until it expires.
	begin := func(token, contextID string) (*a2a.Task, *runnertest.Turn) {
		t.Helper()
		sent := tell(t, s.remoteAs(agent.ID, token), saying(contextID, "hello"))
		given := s.service.TurnWith(t, string(sent.ID))
		given.Tell("started", started)
		if mcp := given.McpServers; len(mcp) != 1 || !slices.Contains(mcp[0].Headers, runnertest.McpHeader{Name: "authorization", Value: gateway.Placeholder}) {
			t.Errorf("the MCP server given to the runner = %+v, want a placeholder for authorization", mcp)
		}
		return sent, given
	}
	fetch := func(actor string) (string, error) {
		t.Helper()
		answer, err := s.gateway.FetchSecret(context.Background(), &credprovider.FetchSecretRequest{
			Uri: gateway.ProviderKey(uuid.MustParse(provider.ID), gatewayHost), ActorSpiffeId: actor,
		})
		return string(answer.GetOpaqueBytes()), err
	}
	sent, given := begin(admin, "")
	actor := "spiffe://substrate-actor.local/actor/" + atespace + "/" + given.Sandbox
	if value, err := fetch(actor); err != nil || value != admin {
		t.Errorf("the key of the provider = %q, %v, want the token of the turn's sender", value, err)
	}
	given.Tell("finished", finished)
	remote := s.remoteAs(agent.ID, admin)
	eventually(t, "the task completes", func() bool { return task(t, remote, sent.ID).Status.State == a2a.TaskStateCompleted })
	// The owner's next message brings a newer token for this sandbox.
	newer := issuer.TokenWith(t, map[string]any{"sub": "ada", "groups": []string{"aviary-admins"}, "exp": time.Now().Add(time.Hour).Unix()})
	begin(newer, sent.ContextID)
	if value, err := fetch(actor); err != nil || value != newer {
		t.Errorf("the key of the provider = %q, %v, want the newer token", value, err)
	}
}

// Work goes on as its sender for as long as a client of theirs stays: of the
// tokens that their requests bring, the one that was issued last counts, for
// the calls of agents and the endpoints that take it alike. Nothing acts for a
// person once it has expired, until they are back.
func TestNewerTokensForWork(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	actors := authtest.New(t)
	i.config.SandboxAPI, i.config.MaxAgentDepth = sandboxURL, 2
	i.tokens = auth.NewSandboxes(actors.URL, actors.Keys, sandboxURL, actors.Client())
	gatewayHost := sandbox.Host{TLS: true, Name: "gateway.example.com", Port: 443}
	i.userTokenHosts = []sandbox.Host{gatewayHost}
	s := i.supervisor()
	// A token names whole seconds, here from when the test began.
	began := time.Now().Truncate(time.Second)
	at := func(seconds int) time.Time { return began.Add(time.Duration(seconds) * time.Second) }
	names := map[string]string{}
	token := func(person, of string, issued, expires int, claims ...string) string {
		all := map[string]any{"sub": person, "groups": []string{"aviary-admins"}, "iat": at(issued).Unix(), "exp": at(expires).Unix()}
		for _, without := range claims {
			all[without] = nil
		}
		made := issuer.TokenWith(t, all)
		names[made] = person + "'s " + of
		return made
	}
	admin := token("ada", "token", 0, 900)
	var provider v1.Provider
	s.requestAs(admin, "POST", "/v1/providers", `{"name": "models", "url": "https://gateway.example.com/v1", "auth": "user_token"}`, &provider)
	register := func(name string) string {
		var agent v1.Agent
		s.requestAs(admin, "POST", "/v1/agents", `{"name": "`+name+`", "harness": "opencode", "model": "a-model", "provider": "`+provider.ID+`"}`, &agent)
		return agent.ID
	}
	parent, child := register("parent"), register("child")
	begin := func(token string) (*a2a.Task, string) {
		t.Helper()
		sent := tell(t, s.remoteAs(parent, token), saying("", "work for hours"))
		given := s.service.TurnWith(t, string(sent.ID))
		given.Tell("started", started)
		return sent, given.Sandbox
	}
	// The endpoint of the model and another agent are asked for the session.
	acts := func(when, session, want string, calls bool) {
		t.Helper()
		answer, err := s.gateway.FetchSecret(context.Background(), &credprovider.FetchSecretRequest{
			Uri: gateway.ProviderKey(uuid.MustParse(provider.ID), gatewayHost), ActorSpiffeId: "spiffe://substrate-actor.local/actor/" + atespace + "/" + session,
		})
		if got := names[string(answer.GetOpaqueBytes())]; got != want || (want == "") != (status.Code(err) == codes.PermissionDenied) {
			t.Errorf("%s: the model gets %q, %v, want %q", when, got, err, want)
		}
		_, err = s.sandboxRemote(child, actors.Token(t, "actor/"+atespace+"/"+session, sandboxURL)).SendMessage(t.Context(),
			&a2a.SendMessageRequest{Message: saying("", "help"), Config: &a2a.SendMessageConfig{ReturnImmediately: true}})
		if (err == nil) != calls {
			t.Errorf("%s: the agent calls another: %v", when, err)
		}
	}
	asks := func(token string, working bool) {
		t.Helper()
		var me v1.Me
		if status, _ := s.requestAs(token, "GET", "/v1/me", "", &me); status != http.StatusOK || me.Working != working {
			t.Errorf("GET /v1/me with %s: status %d, working = %t, want %t", names[token], status, me.Working, working)
		}
	}

	// A script of alice's that only reads has a token that lasts for hours.
	asks(token("alice", "script", -90, 9000), false)
	message, window := token("alice", "message", -60, 900), token("alice", "window", -30, 600)
	sent, alices := begin(message)
	acts("a message", alices, "alice's message", true)
	asks(window, true)
	acts("a window with a newer token", alices, "alice's window", true)
	// Another window has the token from before.
	asks(message, true)
	tell(t, s.remoteAs(parent, message), saying(sent.ContextID, "and this"))
	acts("a window with an older token", alices, "alice's window", true)
	// Alice administers nothing any more, as her newest token has it.
	brief := token("alice", "brief token", -10, 6, "groups")
	asks(brief, true)
	acts("a newer token that ends sooner", alices, "alice's brief token", false)
	time.Sleep(time.Until(at(6)))
	acts("past the time of the newest", alices, "", false)
	// Any request will do.
	s.requestAs(window, "GET", "/v1/agents", "", nil)
	acts("a window that is still there", alices, "alice's window", true)

	// Of tokens that do not tell when they were issued, the last one counts.
	first, second := token("bob", "first token", 0, 900, "iat"), token("bob", "second token", 0, 600, "iat")
	_, bobs := begin(first)
	asks(second, true)
	acts("a token without its time", bobs, "bob's second token", true)
	asks(first, true)
	acts("the other one again", bobs, "bob's first token", true)
}

// A token that was kept can be refused before it expires, once the provider's
// keys or the installation's settings have changed. It gives way then to one
// that is taken, even to one that was issued before.
func TestKeptTokenThatIsNoLongerTaken(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	actors := authtest.New(t)
	i.config.SandboxAPI, i.config.MaxAgentDepth = sandboxURL, 2
	i.tokens = auth.NewSandboxes(actors.URL, actors.Keys, sandboxURL, actors.Client())
	s := i.supervisor()
	issued := func(minutes int, audience string) string {
		return issuer.TokenWith(t, map[string]any{"sub": "alice", "groups": []string{"aviary-admins"}, "aud": []string{audience},
			"iat": time.Now().Add(time.Duration(-minutes) * time.Minute).Unix()})
	}
	parent, child := s.delegationAgents(issued(0, "another"))
	sent := tell(t, s.remoteAs(parent, issued(0, "another")), saying("", "work for hours"))
	given := i.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)

	// From now on the installation takes only tokens for itself.
	changed := *i
	people, err := auth.NewPeople([]auth.Issuer{{URL: issuer.URL, CABundle: issuer.CA(), Audiences: []string{"aviary"}}})
	if err != nil {
		t.Fatal(err)
	}
	changed.people, changed.store = people, storetest.Open(t, i.database)
	next := changed.supervisor()
	call := func() error {
		_, err := next.sandboxRemote(child, actors.Token(t, "actor/"+atespace+"/"+given.Sandbox, sandboxURL)).SendMessage(t.Context(),
			&a2a.SendMessageRequest{Message: saying("", "help"), Config: &a2a.SendMessageConfig{ReturnImmediately: true}})
		return err
	}
	if err := call(); err == nil || !strings.Contains(err.Error(), "once they open Aviary or send a message") {
		t.Fatalf("an agent calls with a token that is refused: %v", err)
	}
	if status, _ := next.requestAs(issued(1, "aviary"), "GET", "/v1/agents", "", nil); status != http.StatusOK {
		t.Fatalf("GET /v1/agents: status %d", status)
	}
	if err := call(); err != nil {
		t.Errorf("an agent calls after its sender has come with a token that is taken: %v", err)
	}
}

type tokenlessLog struct {
	events.Log
	down  atomic.Bool
	asked atomic.Int64
}

func (l *tokenlessLog) Keep(ctx context.Context, name, value string, until time.Time) error {
	l.asked.Add(1)
	if l.down.Load() {
		return errors.New("event log unreachable")
	}
	return l.Log.Keep(ctx, name, value, until)
}

// An event log that cannot keep a token fails no request, and is not asked
// again for each. A message is refused, whose turn could not act for its
// sender.
func TestTokensThatCannotBeKept(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	log := &tokenlessLog{Log: i.log}
	i.log = log
	s := i.supervisor()
	admin := issuer.TokenWith(t, map[string]any{"sub": "ada", "groups": []string{"aviary-admins"}})
	agent, _ := s.delegationAgents(admin)
	log.down.Store(true)
	log.asked.Store(0)
	alice := issuer.TokenWith(t, map[string]any{"sub": "alice", "groups": []string{"aviary-admins"}})
	for range 5 {
		if status, _ := s.requestAs(alice, "GET", "/v1/agents", "", nil); status != http.StatusOK {
			t.Errorf("GET /v1/agents: status %d, want 200", status)
		}
	}
	if asked := log.asked.Load(); asked != 1 {
		t.Errorf("the event log was asked %d times to keep one token, want once", asked)
	}
	if _, err := s.sendAs(alice, agent, saying("", "hello")); err == nil {
		t.Error("took a message whose turn has no token")
	}
	log.down.Store(false)
	tell(t, s.remoteAs(agent, alice), saying("", "hello"))
}

// Where callers do not sign in, or the installation has no encryption key
// to keep the users' tokens sealed with, nothing takes a user's token.
func TestUserTokensNeedSignInAndAKey(t *testing.T) {
	t.Parallel()
	hosts := []sandbox.Host{{TLS: true, Name: "gateway.example.com", Port: 443}}
	body := `{"name": "models", "url": "https://gateway.example.com/v1", "auth": "user_token"}`
	unsigned := install(t)
	unsigned.userTokenHosts = hosts
	unsigned.supervisor().refused(http.StatusBadRequest, "POST", "/v1/providers", body)
	keyless, issuer := signingIn(t)
	keyless.keys, keyless.userTokenHosts = nil, hosts
	admin := issuer.TokenWith(t, map[string]any{"sub": "ada", "groups": []string{"aviary-admins"}})
	if status, code := keyless.supervisor().refusedAs(admin, "POST", "/v1/providers", body); status != http.StatusBadRequest || code != "invalid_request" {
		t.Errorf("a provider of the user's token without an encryption key: %d %s, want 400 invalid_request", status, code)
	}
}

func TestSessionOwnerAcrossSignInChanges(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	actors := authtest.New(t)
	i.tokens = auth.NewSandboxes(actors.URL, actors.Keys, sandboxURL, actors.Client())
	i.config.SandboxAPI, i.config.MaxAgentDepth = sandboxURL, 2
	host := sandbox.Host{TLS: true, Name: "gateway.example.com", Port: 443}
	i.userTokenHosts = []sandbox.Host{host}
	people := i.people
	admin := issuer.TokenWith(t, map[string]any{"sub": "alice", "groups": []string{"aviary-admins"}})
	s := i.supervisor()
	var provider v1.Provider
	var agent v1.Agent
	s.requestAs(admin, "POST", "/v1/providers", `{"name":"models","url":"https://gateway.example.com/v1","auth":"user_token"}`, &provider)
	s.requestAs(admin, "POST", "/v1/agents", `{"name":"caller","harness":"opencode","model":"a-model","provider":"`+provider.ID+`"}`, &agent)
	key := gateway.ProviderKey(uuid.MustParse(provider.ID), host)
	for _, signedIn := range []bool{true, false} {
		token := admin
		if !signedIn {
			token = ""
		}
		client := s.remoteAs(agent.ID, token)
		sent := tell(t, client, saying("", "wait"))
		given := s.service.TurnWith(t, string(sent.ID))
		given.Tell("started", started)
		given.Tell("approval.requested", asks)
		var asked *a2a.Task
		eventually(t, "waiting for user", func() bool {
			asked = task(t, client, sent.ID)
			return asked.Status.State == a2a.TaskStateInputRequired
		})
		fetch := func() (string, error) {
			answer, err := s.gateway.FetchSecret(t.Context(), &credprovider.FetchSecretRequest{Uri: key, ActorSpiffeId: "spiffe://substrate-actor.local/actor/" + atespace + "/" + given.Sandbox})
			return string(answer.GetOpaqueBytes()), err
		}
		if signedIn {
			if value, err := fetch(); err != nil || value != admin {
				t.Fatal("owner token unavailable", err)
			}
		}
		s.stop()
		if signedIn {
			i.people = nil
			token = ""
		} else {
			i.people = people
			token = admin
		}
		s = i.supervisor()
		t.Log("sign-in now enabled:", !signedIn)
		if got := task(t, s.remoteAs(agent.ID, token), sent.ID); got.Status.State != a2a.TaskStateInputRequired {
			t.Fatal(got.Status)
		}
		if value, err := fetch(); value != "" || status.Code(err) != codes.PermissionDenied {
			t.Errorf("provider received token after switch: %t, %v", value != "", err)
		}
		actor := actors.Token(t, "actor/"+atespace+"/"+given.Sandbox, sandboxURL)
		s.sandboxRequest(http.StatusForbidden, actor, "GET", "/a2a/agents/"+agent.ID+"/.well-known/agent-card.json")
		delegate := s.sandboxRemote(agent.ID, actor)
		if _, err := delegate.SendMessage(t.Context(), &a2a.SendMessageRequest{Message: saying("", "child"), Config: &a2a.SendMessageConfig{ReturnImmediately: true}}); !errors.Is(err, a2a.ErrUnauthorized) {
			t.Errorf("delegated after switch: %v", err)
		}
		for _, m := range []*a2a.Message{saying(sent.ContextID, "next"), answering(t, asked, "1", "once")} {
			if _, err := s.sendAs(token, agent.ID, m); !errors.Is(err, a2a.ErrUnauthorized) {
				t.Errorf("cross-owner send: %v", err)
			}
		}
		var listed v1.Sessions
		if code, _ := s.requestAs(token, "GET", "/v1/spaces/default/sessions?needs_response=true", "", &listed); code != http.StatusOK || len(listed.Sessions) != 0 {
			t.Errorf("actionable sessions: %d, %d", code, len(listed.Sessions))
		}
		var stats v1.SessionStats
		if code, _ := s.requestAs(token, "GET", "/v1/spaces/default/sessions/stats", "", &stats); code != http.StatusOK || stats.Total.NeedsResponse != 0 || stats.Total.Waiting != 1 {
			t.Errorf("waiting stats: %d %+v", code, stats.Total)
		}
		if given.AnswerCount() != 0 {
			t.Fatal("answer reached runner")
		}
		cancelled := make(chan error, 1)
		manager := s.remoteAs(agent.ID, token)
		go func() {
			_, err := manager.CancelTask(t.Context(), &a2a.CancelTaskRequest{ID: sent.ID})
			cancelled <- err
		}()
		given.Stopped(t)
		given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "cancelled"})
		given.Tell("finished", map[string]string{"stop_reason": "cancelled"})
		if err := <-cancelled; err != nil {
			t.Fatal(err)
		}
		path := "/v1/sessions/" + sent.ContextID
		if code, _ := s.requestAs(token, "DELETE", path, "", nil); code != http.StatusOK {
			t.Fatalf("ending the session: %d", code)
		}
		if code, _ := s.requestAs(token, "DELETE", path+"/record", "", nil); code != http.StatusNoContent {
			t.Fatalf("deleting history: %d", code)
		}
	}
}

func TestTaskQuarantineScope(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	i, issuer := signingIn(t)
	i.defaultSpace = auth.Roles{Members: []auth.Rule{{Claim: "groups", Values: []string{"members"}}}}
	// Keep the driver from probing the overdue stops during the requests.
	i.config.Sweep = time.Hour
	private, err := i.store.CreateSpace(ctx, "private", "private")
	if err != nil {
		t.Fatal(err)
	}
	createAgent := func(space uuid.UUID) string {
		t.Helper()
		provider, err := i.store.CreateProvider(ctx, store.Provider{Space: space, Name: "provider", URL: "https://api.example.com/v1"})
		if err != nil {
			t.Fatal(err)
		}
		agent, err := i.store.CreateAgent(ctx, store.Agent{Space: space, Name: "agent", Harness: "opencode", Provider: provider.ID, Model: "model"})
		if err != nil {
			t.Fatal(err)
		}
		return agent.ID.String()
	}
	visible, hidden := createAgent(store.DefaultSpace), createAgent(private.ID)
	s := i.supervisor()
	member := issuer.TokenWith(t, map[string]any{"sub": "member", "groups": []string{"members"}})
	admin := issuer.TokenWith(t, map[string]any{"sub": "admin", "groups": []string{"aviary-admins"}})
	if status, _ := s.requestAs(member, "GET", "/v1/agents/"+hidden, "", nil); status != http.StatusNotFound {
		t.Fatalf("private agent: status %d", status)
	}
	client := s.remoteAs(visible, member)
	conn, err := pgx.Connect(ctx, i.database)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	// Reading through the Store would itself publish an overdue quarantine.
	stamp := func(id uuid.UUID) time.Time {
		t.Helper()
		var at time.Time
		if err := conn.QueryRow(ctx, "select status_changed_at from turns where id=$1", id).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	methods := []string{"get", "subscribe", "cancel", "answer"}
	for _, method := range methods {
		id := uuid.New()
		_, err := conn.Exec(ctx, `with session as (
			insert into sessions(id,agent_id) values(gen_random_uuid(),$1) returning id
		)
		insert into turns(id, session_id, seq, state, execution_id, failure_reason, stop_control_seq, control_deadline, status_changed_at)
		select $2,id,1,'running',gen_random_uuid(),'runner_error',1,now()-interval '1 minute',date_trunc('milliseconds', now()-interval '2 minutes') from session`, uuid.MustParse(hidden), id)
		if err != nil {
			t.Fatal(err)
		}
		task := a2a.TaskID(id.String())
		before := stamp(id)
		switch method {
		case "get":
			_, err = client.GetTask(ctx, &a2a.GetTaskRequest{ID: task})
		case "subscribe":
			for _, e := range client.SubscribeToTask(ctx, &a2a.SubscribeToTaskRequest{ID: task}) {
				err = e
				break
			}
		case "cancel":
			_, err = client.CancelTask(ctx, &a2a.CancelTaskRequest{ID: task})
		case "answer":
			message := saying("", "once")
			message.TaskID = task
			_, err = client.SendMessage(ctx, &a2a.SendMessageRequest{Message: message})
		}
		if !errors.Is(err, a2a.ErrTaskNotFound) {
			t.Fatalf("%s: %v, want TaskNotFound", method, err)
		}
		if after := stamp(id); !after.Equal(before) {
			t.Errorf("%s: TaskNotFound changed another agent's status time from %v to %v", method, before, after)
		}
	}
	// Only the authorized session list should publish these quarantines.
	var list v1.Sessions
	if status, _ := s.requestAs(admin, "GET", "/v1/agents/"+hidden+"/sessions", "", &list); status != http.StatusOK || len(list.Sessions) != len(methods) {
		t.Fatal(status, list)
	}
	for _, session := range list.Sessions {
		if session.LastTurn == nil || session.LastTurn.Execution != v1.ExecutionQuarantined {
			t.Fatal(session.LastTurn)
		}
	}
	var pending int
	if err := conn.QueryRow(ctx, "select count(*) from turns where status_changed_at < date_trunc('milliseconds',control_deadline)").Scan(&pending); err != nil || pending != 0 {
		t.Errorf("unpublished after session list: %d, %v", pending, err)
	}
}
