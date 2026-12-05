package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/auth"
	"aviary/supervisor/internal/auth/authtest"
	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/gateway"
	"aviary/supervisor/internal/sandbox"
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
	client := &http.Client{Transport: fromSandbox{token, httpClient.Transport}}
	served := []*a2a.AgentInterface{a2a.NewAgentInterface(s.api+"/a2a/agents/"+agent, a2a.TransportProtocolHTTPJSON)}
	remote, err := a2aclient.NewFromEndpoints(context.Background(), served, a2aclient.WithRESTTransport(client))
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { remote.Destroy() })
	return remote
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

	// Once its turn has ended, the sandbox's token opens nothing.
	given.Tell("finished", finished)
	remote := s.remote(agent, a2a.TransportProtocolHTTPJSON)
	eventually(t, "the task completes", func() bool { return task(t, remote, sent.ID).Status.State == a2a.TaskStateCompleted })
	if code := s.sandboxRequest(http.StatusForbidden, token, "GET", "/a2a/agents/"+agent+"/.well-known/agent-card.json"); code != "forbidden" {
		t.Errorf("a request from a sandbox whose turn has ended: %s, want forbidden", code)
	}

	if status := s.request("GET", "/v1/agents", "", nil); status != http.StatusOK {
		t.Errorf("GET /v1/agents from another caller: status %d, want 200", status)
	}
}

// Where callers sign in, agents do not call agents yet: an agent cannot act
// for the person whose session it works in.
func TestSandboxesWhereCallersSignIn(t *testing.T) {
	t.Parallel()
	issuer := authtest.New(t)
	i, people := signingIn(t)
	i.config.SandboxAPI, i.config.MaxAgentDepth = sandboxURL, 1
	i.tokens = auth.NewSandboxes(issuer.URL, issuer.Keys, sandboxURL, issuer.Client())
	s := i.supervisor()
	admin := people.TokenWith(t, map[string]any{"sub": "alice", "groups": []string{"aviary-admins"}})
	var provider, agent v1.Agent
	s.requestAs(admin, "POST", "/v1/providers", `{"name": "models", "url": "https://models.example.com/v1"}`, &provider)
	s.requestAs(admin, "POST", "/v1/agents", `{"name": "an agent", "harness": "opencode", "model": "a-model", "provider": "`+provider.ID+`"}`, &agent)
	sent := tell(t, s.remoteAs(agent.ID, admin), saying("", "hello"))
	given := s.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)
	token := issuer.Token(t, "actor/"+atespace+"/"+given.Sandbox, sandboxURL)
	if code := s.sandboxRequest(http.StatusForbidden, token, "GET", "/a2a/agents/"+agent.ID+"/.well-known/agent-card.json"); code != "forbidden" {
		t.Errorf("an agent's request where callers sign in: %s, want forbidden", code)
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
