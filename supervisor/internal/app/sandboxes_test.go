package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/auth"
	"aviary/supervisor/internal/auth/authtest"
	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/gateway"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/sandbox/runnertest"
)

// sandboxURL is where the sandboxes of the tests reach the API.
const sandboxURL = "http://aviary-supervisor.aviary.svc.cluster.local"

// fromSandbox sends requests as the egress gateway passes on those of a
// sandbox: marked, and with the token in place of the sandbox's, if any.
type fromSandbox struct {
	token string
	next  http.RoundTripper
}

func (f fromSandbox) RoundTrip(request *http.Request) (*http.Response, error) {
	request = request.Clone(request.Context())
	request.Header.Set(gateway.SandboxHeader, "1")
	if f.token != "" {
		request.Header.Set("Authorization", "Bearer "+f.token)
	}
	return f.next.RoundTrip(request)
}

// sandboxRequest sends a request as a sandbox with the token, which the API
// must refuse with the status, and returns the code of the refusal.
func (s *supervisor) sandboxRequest(status int, token, method, path string) string {
	s.t.Helper()
	request, err := http.NewRequest(method, s.api+path, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	response, err := (&http.Client{Transport: fromSandbox{token, httpClient.Transport}}).Do(request)
	if err != nil {
		s.t.Fatal(err)
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(response.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	var refused refusal
	if err := json.Unmarshal(answer, &refused); err != nil {
		s.t.Fatalf("%s %s from a sandbox: decode response %d %s: %v", method, path, response.StatusCode, answer, err)
	}
	if response.StatusCode != status {
		s.t.Fatalf("%s %s from a sandbox: status %d %+v, want %d", method, path, response.StatusCode, refused, status)
	}
	return refused.Code
}

// sandboxRemote returns an A2A client of the agent that calls as a sandbox
// with the token.
func (s *supervisor) sandboxRemote(agent, token string) *a2aclient.Client {
	s.t.Helper()
	return s.remoteVia(agent, a2a.TransportProtocolHTTPJSON, fromSandbox{token, httpClient.Transport})
}

// A sandbox in which a turn runs calls agents over A2A as its session, with
// the token that the egress gateway puts into its requests, and nothing
// else. A session that an agent opens records the chain, as deep as the
// installation allows. Other callers are not affected.
func TestSandboxesCallOnlyAgents(t *testing.T) {
	t.Parallel()
	issuer := authtest.New(t)
	i := install(t, func(config *driver.Config) {
		config.SandboxAPI = sandboxURL
		config.MaxAgentDepth = 1
	})
	i.tokens = auth.NewSandboxes(issuer.URL, issuer.Keys, sandboxURL, issuer.Client())
	s := i.supervisor()
	agent := s.agent()
	sent := tell(t, s.remote(agent, a2a.TransportProtocolHTTPJSON), saying("", "hello"))
	given := s.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)
	token := issuer.Token(t, "actor/"+atespace+"/"+given.Sandbox, sandboxURL)

	// The sandbox reaches the API with a token for it in place of the
	// placeholder that its harness is given.
	want := sandbox.Secret{
		Host:   sandbox.Host{Name: "aviary-supervisor.aviary.svc.cluster.local", Port: 80},
		Header: "authorization", Prefix: "Bearer ", Audience: sandboxURL,
	}
	if secrets := s.service.Made()[given.Sandbox].Egress.Secrets; !slices.Contains(secrets, want) {
		t.Errorf("the sandbox's secrets = %+v, want %+v among them", secrets, want)
	}
	if got := given.Environment; got["AVIARY_A2A_URL"] != sandboxURL+"/a2a/agents" || got["AVIARY_A2A_TOKEN"] != gateway.Placeholder {
		t.Errorf("the harness's environment = %v, want the address of the agents and the placeholder", got)
	}

	if code := s.sandboxRequest(http.StatusUnauthorized, "", "GET", "/v1/agents"); code != "unauthenticated" {
		t.Errorf("a request from a sandbox without a token: %s, want unauthenticated", code)
	}
	if code := s.sandboxRequest(http.StatusUnauthorized, issuer.Token(t, "actor/"+atespace+"/"+given.Sandbox, "http://elsewhere.example.com"), "GET", "/v1/agents"); code != "unauthenticated" {
		t.Errorf("a token for another audience: %s, want unauthenticated", code)
	}
	if code := s.sandboxRequest(http.StatusUnauthorized, issuer.Token(t, "actor/elsewhere/"+given.Sandbox, sandboxURL), "GET", "/v1/agents"); code != "unauthenticated" {
		t.Errorf("a token of a sandbox in another atespace: %s, want unauthenticated", code)
	}
	if code := s.sandboxRequest(http.StatusForbidden, token, "GET", "/v1/agents"); code != "forbidden" {
		t.Errorf("a sandbox's request under /v1: %s, want forbidden", code)
	}

	callee := s.agent()
	opened := tell(t, s.sandboxRemote(callee, token), saying("", "hello from an agent"))
	var session v1.Session
	if status := s.request("GET", "/v1/sessions/"+opened.ContextID, "", &session); status != http.StatusOK {
		t.Fatalf("GET the session that the agent opened: status %d", status)
	}
	if session.ParentSession != sent.ContextID || session.RootSession != sent.ContextID {
		t.Errorf("the session that the agent opened = %+v, want %s as its parent and its root", session, sent.ContextID)
	}

	// The agent of the session that an agent opened is as deep as agents
	// may go.
	deeper := s.service.TurnWith(t, string(opened.ID))
	deeper.Tell("started", started)
	_, err := s.sandboxRemote(agent, issuer.Token(t, "actor/"+atespace+"/"+deeper.Sandbox, sandboxURL)).SendMessage(context.Background(),
		&a2a.SendMessageRequest{Message: saying("", "and further"), Config: &a2a.SendMessageConfig{ReturnImmediately: true}})
	if code := codeOf(err); code != "chain_too_deep" {
		t.Errorf("a session opened from the deepest session: %v, want chain_too_deep", err)
	}

	reply := strings.Repeat("result", 2000)
	deeper.Tell("message.delta", map[string]string{"text": reply})
	deeper.Tell("finished", finished)
	delegated := s.sandboxRemote(callee, token)
	eventually(t, "delegated turn ends", func() bool { return task(t, delegated, opened.ID).Status.State == a2a.TaskStateCompleted })
	link := sourceURL(t, task(t, delegated, opened.ID).Artifacts[0].Parts, "text/plain")
	path, ok := strings.CutPrefix(link, sandboxURL)
	if !ok || !strings.HasPrefix(path, "/a2a/agents/"+callee+"/") {
		t.Fatal(link)
	}
	response, err := (&http.Client{Transport: fromSandbox{token, httpClient.Transport}}).Get(s.api + path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != 200 || string(data) != reply {
		t.Fatal(response.StatusCode, len(data), err)
	}

	// Once its turn has ended, the sandbox's token opens nothing.
	given.Tell("finished", finished)
	remote := s.remote(agent, a2a.TransportProtocolHTTPJSON)
	eventually(t, "the task completes", func() bool { return task(t, remote, sent.ID).Status.State == a2a.TaskStateCompleted })
	if code := s.sandboxRequest(http.StatusForbidden, token, "GET", path); code != "forbidden" {
		t.Fatal(code)
	}
	if code := s.sandboxRequest(http.StatusForbidden, token, "GET", "/a2a/agents/"+agent+"/.well-known/agent-card.json"); code != "forbidden" {
		t.Errorf("a request from a sandbox whose turn has ended: %s, want forbidden", code)
	}

	if status := s.request("GET", "/v1/agents", "", nil); status != http.StatusOK {
		t.Errorf("GET /v1/agents from another caller: status %d, want 200", status)
	}
}

// Where callers sign in, an agent calls agents as the sender of its turn,
// with the sender's roles, while the sender's latest token lasts: also agents
// of other spaces in which the sender has a role. A session that it opens is
// the sender's.
func TestAgentsCallAsTheirSenders(t *testing.T) {
	t.Parallel()
	actors := authtest.New(t)
	i, client := declaring(t)
	people := signInTo(t, i)
	i.config.SandboxAPI, i.config.MaxAgentDepth = sandboxURL, 2
	i.tokens = auth.NewSandboxes(actors.URL, actors.Keys, sandboxURL, actors.Client())
	i.defaultSpace = auth.Roles{Members: []auth.Rule{{Claim: "groups", Values: []string{"team-a"}}}}
	s := i.supervisor()
	declare(t, client, "team-b", map[string]any{"members": []any{map[string]any{"claim": "groups", "values": []any{"team-b"}}}})
	eventually(t, "team-b is ready", func() bool { return atespaceOf(t, client, "team-b") != "" })
	as := func(name string, claims map[string]any) string {
		claims["sub"] = name
		return people.TokenWith(t, claims)
	}
	admin := as("ada", map[string]any{"groups": []string{"aviary-admins"}})
	both := as("ali", map[string]any{"groups": []string{"team-a", "team-b"}})
	one := as("cal", map[string]any{"groups": []string{"team-a"}})
	var provider, elsewhere v1.Provider
	var caller, callee v1.Agent
	s.requestAs(admin, "POST", "/v1/providers", `{"name": "models", "url": "https://models.example.com/v1"}`, &provider)
	s.requestAs(admin, "POST", "/v1/agents", `{"name": "a caller", "harness": "opencode", "model": "a-model", "provider": "`+provider.ID+`"}`, &caller)
	s.requestAs(admin, "POST", "/v1/providers", `{"space": "team-b", "name": "models", "url": "https://models.example.com/v1"}`, &elsewhere)
	s.requestAs(admin, "POST", "/v1/agents", `{"space": "team-b", "name": "a callee", "harness": "opencode", "model": "a-model", "provider": "`+elsewhere.ID+`"}`, &callee)
	// begin sends the caller a message with the token, in the context or in
	// a new one, and returns its task, its turn, and the token of its
	// sandbox.
	begin := func(token, contextID string) (*a2a.Task, *runnertest.Turn, string) {
		t.Helper()
		sent := tell(t, s.remoteAs(caller.ID, token), saying(contextID, "hello"))
		given := s.service.TurnWith(t, string(sent.ID))
		given.Tell("started", started)
		return sent, given, actors.Token(t, "actor/"+atespace+"/"+given.Sandbox, sandboxURL)
	}

	sent, given, actor := begin(both, "")
	opened := tell(t, s.sandboxRemote(callee.ID, actor), saying("", "hello from an agent of ali"))
	var session v1.Session
	if status, _ := s.requestAs(both, "GET", "/v1/sessions/"+opened.ContextID, "", &session); status != http.StatusOK || session.ParentSession != sent.ContextID ||
		session.Owner == nil || session.Owner.Subject != "ali" {
		t.Errorf("ali reads the session that ali's agent opened: status %d, %+v, want ali's, called from %s", status, session, sent.ContextID)
	}
	if status, _ := s.requestAs(one, "GET", "/v1/sessions/"+opened.ContextID, "", nil); status != http.StatusNotFound {
		t.Errorf("cal reads the session of ali's agent: status %d, want 404", status)
	}
	// Cal reads the session that called, but not that it called team-b.
	for token, want := range map[string]int{both: 1, one: 0} {
		var listed v1.Calls
		if status, _ := s.requestAs(token, "GET", "/v1/sessions/"+sent.ContextID+"/calls", "", &listed); status != http.StatusOK || len(listed.Calls) != want {
			t.Errorf("the calls of ali's agent: status %d, %+v, want %d of them", status, listed.Calls, want)
		}
	}
	if code := s.sandboxRequest(http.StatusForbidden, actor, "GET", "/v1/agents"); code != "forbidden" {
		t.Errorf("an agent's request under /v1 where callers sign in: %s, want forbidden", code)
	}

	// The administrator's agent cannot take over ali's session.
	given.Tell("finished", finished)
	remote := s.remoteAs(caller.ID, both)
	eventually(t, "ali's task completes", func() bool { return task(t, remote, sent.ID).Status.State == a2a.TaskStateCompleted })
	adminTurn, _, actor := begin(admin, "")
	delegate := s.sandboxRemote(callee.ID, actor)
	if _, err := delegate.CancelTask(t.Context(), &a2a.CancelTaskRequest{ID: opened.ID}); !errors.Is(err, a2a.ErrUnauthorized) {
		t.Fatalf("agent cancels ali's task as an administrator: %v", err)
	}
	if _, err := delegate.SendMessage(t.Context(), &a2a.SendMessageRequest{Message: saying(opened.ContextID, "join"), Config: &a2a.SendMessageConfig{ReturnImmediately: true}}); !errors.Is(err, a2a.ErrUnauthorized) {
		t.Fatalf("agent writes in ali's session as an administrator: %v", err)
	}
	opened = tell(t, s.sandboxRemote(callee.ID, actor), saying("", "hello from the administrator's turn"))
	if child := checkDelegation(t, s, opened, adminTurn, adminTurn); child.Sender.Subject != "ada" {
		t.Errorf("administrator's call attributed to %+v", child.Sender)
	}
	if status, _ := s.requestAs(both, "GET", "/v1/sessions/"+opened.ContextID, "", &session); status != http.StatusOK || session.Owner == nil || session.Owner.Subject != "ada" {
		t.Errorf("ali reads the session that the agent opened in the administrator's turn: status %d, owner %+v, want the administrator", status, session.Owner)
	}
	if status, _ := s.requestAs(both, "DELETE", "/v1/sessions/"+opened.ContextID, "", nil); status != http.StatusForbidden {
		t.Errorf("ali ends the session that the agent opened in the administrator's turn: status %d, want 403", status)
	}

	// cal has no role in team-b, and neither has cal's agent.
	_, _, actor = begin(one, "")
	if code := s.sandboxRequest(http.StatusNotFound, actor, "GET", "/a2a/agents/"+callee.ID+"/.well-known/agent-card.json"); code != "not_found" {
		t.Errorf("the agent of cal gets the card of an agent of team-b: %s, want not_found", code)
	}

	// Once the sender's token expires, the agent calls no one.
	brief := as("bri", map[string]any{"groups": []string{"team-a", "team-b"}, "exp": time.Now().Add(2 * time.Second).Unix()})
	_, _, actor = begin(brief, "")
	time.Sleep(3 * time.Second)
	if code := s.sandboxRequest(http.StatusForbidden, actor, "GET", "/a2a/agents/"+callee.ID+"/.well-known/agent-card.json"); code != "forbidden" {
		t.Errorf("the agent of a sender whose token expired: %s, want forbidden", code)
	}
}

// Sandboxes of an installation that does not let them call the API are
// refused.
func TestSandboxesThatDoNotCallTheAPI(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent := s.agent()
	if code := s.sandboxRequest(http.StatusUnauthorized, "a-token", "GET", "/a2a/agents/"+agent+"/.well-known/agent-card.json"); code != "unauthenticated" {
		t.Errorf("a request from a sandbox: %s, want unauthenticated", code)
	}
}
