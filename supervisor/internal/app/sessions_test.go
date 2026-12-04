package app

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"
	credprovider "go.ate.dev/substrate/api/credprovider/v1"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/gateway"
	"aviary/supervisor/internal/sandbox"
)

// The sessions of an agent are listed newest first, a page at a time, each
// with its last turn.
func TestSessions(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent := s.agent()
	remote := s.remote(agent, a2a.TransportProtocolHTTPJSON)
	var contexts []string
	for range 3 {
		sent := tell(t, remote, saying("", "hello"))
		given := s.service.TurnWith(t, string(sent.ID))
		given.Tell("started", started)
		given.Tell("session.update", map[string]string{"title": "Greetings"})
		given.Tell("finished", finished)
		eventually(t, "the task completes", func() bool { return task(t, remote, sent.ID).Status.State == a2a.TaskStateCompleted })
		contexts = append(contexts, sent.ContextID)
	}

	var page v1.Sessions
	if status := s.request("GET", "/v1/agents/"+agent+"/sessions?limit=2", "", &page); status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	if len(page.Sessions) != 2 || page.Sessions[0].ID != contexts[2] || page.Sessions[1].ID != contexts[1] {
		t.Fatalf("first page = %+v", page.Sessions)
	}
	newest := page.Sessions[0]
	if newest.AgentID != agent || newest.Title != "Greetings" || newest.Sandbox != "awake" || newest.LastTurn == nil ||
		newest.LastTurn.State != "completed" || newest.LastTurn.EndedAt == nil {
		t.Errorf("newest session = %+v, last turn %+v", newest, newest.LastTurn)
	}
	s.request("GET", "/v1/agents/"+agent+"/sessions?limit=2&before="+page.Sessions[1].ID, "", &page)
	if len(page.Sessions) != 1 || page.Sessions[0].ID != contexts[0] {
		t.Errorf("second page = %+v", page.Sessions)
	}
	for _, query := range []string{"?limit=0", "?limit=101", "?before=a"} {
		s.refused(http.StatusBadRequest, "GET", "/v1/agents/"+agent+"/sessions"+query, "")
	}

	// Ending a session deletes its sandbox.
	var ended v1.Session
	if status := s.request("DELETE", "/v1/sessions/"+contexts[0], "", &ended); status != http.StatusOK {
		t.Fatalf("end: status %d", status)
	}
	if ended.EndedAt == nil || ended.Sandbox != "" {
		t.Errorf("ended session = %+v", ended)
	}
	if made := s.service.Made(); len(made) != 2 {
		t.Errorf("sandboxes after a session ended = %d, want 2", len(made))
	}
	var read v1.Session
	s.request("GET", "/v1/sessions/"+contexts[0], "", &read)
	if read.EndedAt == nil || read.LastTurn == nil {
		t.Errorf("read ended session = %+v", read)
	}
	s.refused(http.StatusNotFound, "GET", "/v1/sessions/"+uuid.NewString(), "")
}

// A session with a turn that runs is not ended.
func TestABusySessionDoesNotEnd(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	remote := s.remote(s.agent(), a2a.TransportProtocolHTTPJSON)
	sent := tell(t, remote, saying("", "hello"))
	s.service.TurnWith(t, string(sent.ID)).Tell("started", started)
	if code := s.refused(http.StatusConflict, "DELETE", "/v1/sessions/"+sent.ContextID, ""); code != "session_busy" {
		t.Errorf("code %q", code)
	}
}

// The egress gateway gets a provider's key for the sandbox of a session in
// which a turn of the provider's agent runs, and metrics count the turns.
func TestTheGatewayAndMetricsAreServed(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent := s.agent()
	var read v1.Agent
	s.request("GET", "/v1/agents/"+agent, "", &read)
	remote := s.remote(agent, a2a.TransportProtocolHTTPJSON)
	sent := tell(t, remote, saying("", "hello"))
	given := s.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)

	made := s.service.Made()[given.Sandbox]
	host, err := sandbox.HostOf("https://models.example.com/v1")
	if err != nil {
		t.Fatal(err)
	}
	key := gateway.ProviderKey(uuid.MustParse(read.Provider), host)
	found := false
	for _, secret := range made.Egress.Secrets {
		found = found || secret.URI == key
	}
	if !found {
		t.Fatalf("the egress of the sandbox has no key %s: %+v", key, made.Egress.Secrets)
	}
	actor := "spiffe://substrate-actor.local/actor/" + atespace + "/" + given.Sandbox
	answer, err := s.gateway.FetchSecret(context.Background(), &credprovider.FetchSecretRequest{Uri: key, ActorSpiffeId: actor})
	if err != nil || string(answer.GetOpaqueBytes()) != "sk-a-key" {
		t.Errorf("FetchSecret = %v, %v", answer, err)
	}

	given.Tell("finished", finished)
	eventually(t, "the task completes", func() bool { return task(t, remote, sent.ID).Status.State == a2a.TaskStateCompleted })
	response, err := httpClient.Get(s.metrics + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	exposed, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(exposed), `aviary_turns_ended_total{harness="opencode",reason="",state="completed"} 1`) {
		t.Errorf("metrics = %s", exposed)
	}
}
