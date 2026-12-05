package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/auth"
	"aviary/supervisor/internal/auth/authtest"
)

// signingIn returns an installation where callers sign in with tokens of the
// issuer, and those in the group aviary-admins administer it.
func signingIn(t *testing.T) (*installation, *authtest.Issuer) {
	t.Helper()
	issuer := authtest.New(t)
	people, err := auth.NewPeople([]auth.Issuer{{URL: issuer.URL, CABundle: issuer.CA()}})
	if err != nil {
		t.Fatal(err)
	}
	i := install(t)
	i.people, i.admins = people, []auth.Rule{{Claim: "groups", Values: []string{"aviary-admins"}}}
	return i, issuer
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

// remoteAs returns an A2A client of the agent that sends the token.
func (s *supervisor) remoteAs(agent, token string) *a2aclient.Client {
	s.t.Helper()
	client := &http.Client{Transport: bearing{token, httpClient.Transport}}
	served := []*a2a.AgentInterface{a2a.NewAgentInterface(s.api+"/a2a/agents/"+agent, a2a.TransportProtocolHTTPJSON)}
	remote, err := a2aclient.NewFromEndpoints(context.Background(), served, a2aclient.WithRESTTransport(client))
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { remote.Destroy() })
	return remote
}

// Where callers sign in, a request needs a token of one of the issuers. An
// administrator may do everything, and anyone else only ask who they are.
// The agents' cards name the issuers.
func TestCallersSignIn(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	s := i.supervisor()
	alice := issuer.TokenWith(t, map[string]any{"sub": "alice", "groups": []string{"aviary-admins"}})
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

	var me v1.Me
	if s.requestAs(alice, "GET", "/v1/me", "", &me); me.Kind != "person" || me.Subject != "alice" || me.Issuer != issuer.URL || !me.Admin {
		t.Errorf("alice is %+v, want an administrator", me)
	}
	if s.requestAs(bob, "GET", "/v1/me", "", &me); me.Subject != "bob" || me.Admin {
		t.Errorf("bob is %+v, want no administrator", me)
	}
	if status, _ := s.requestAs(bob, "GET", "/v1/agents", "", nil); status != http.StatusForbidden {
		t.Errorf("bob lists the agents: status %d, want 403", status)
	}

	var provider v1.Provider
	if status, _ := s.requestAs(alice, "POST", "/v1/providers", `{"name": "models", "url": "https://models.example.com/v1", "api_key": "sk-a-key"}`, &provider); status != http.StatusCreated {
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
}
