package app

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/auth"
	"aviary/supervisor/internal/spaces"
)

// spaceEvent is an event of a space's stream, as a client reads it.
type spaceEvent struct {
	name string
	data json.RawMessage
}

// followSpace follows the events of the named space with the token. The
// stream ends with the test.
func (s *supervisor) followSpace(token, space string) <-chan spaceEvent {
	s.t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	s.t.Cleanup(stop)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, s.api+"/v1/spaces/"+space+"/events", nil)
	if err != nil {
		s.t.Fatal(err)
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := httpClient.Do(request)
	if err != nil {
		s.t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || response.Header.Get("Content-Type") != "text/event-stream" {
		response.Body.Close()
		s.t.Fatalf("follow the events of space %s: status %d, %s", space, response.StatusCode, response.Header.Get("Content-Type"))
	}
	told := make(chan spaceEvent)
	go func() {
		defer close(told)
		defer response.Body.Close()
		lines := bufio.NewScanner(response.Body)
		lines.Buffer(nil, 1<<20)
		var event spaceEvent
		for lines.Scan() {
			switch line := lines.Text(); {
			case strings.HasPrefix(line, "event: "):
				event.name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				event.data = json.RawMessage(strings.TrimPrefix(line, "data: "))
			case line == "" && event.name != "":
				select {
				case told <- event:
				case <-ctx.Done():
					return
				}
				event = spaceEvent{}
			}
		}
	}()
	return told
}

// spaceTold returns the data of the first event of the name that holds, of
// a space's stream, skipping the other events.
func spaceTold[T any](t *testing.T, told <-chan spaceEvent, name string, holds func(T) bool) T {
	t.Helper()
	deadline := time.After(patience)
	for {
		select {
		case event, open := <-told:
			if !open {
				t.Fatalf("the space's stream ended before a %s event", name)
			}
			var data T
			if event.name == name && json.Unmarshal(event.data, &data) == nil && holds(data) {
				return data
			}
		case <-deadline:
			t.Fatalf("the space's stream did not tell the %s event wanted", name)
		}
	}
}

// spaceEventsUntil returns the names of the events of a space's stream up to
// the one that the event of the name with the field, as JSON, ends.
func spaceEventsUntil(t *testing.T, told <-chan spaceEvent, name, field string) []string {
	t.Helper()
	deadline := time.After(patience)
	var names []string
	for {
		select {
		case event, open := <-told:
			if !open {
				t.Fatalf("the space's stream ended before a %s event with %s", name, field)
			}
			names = append(names, event.name)
			if event.name == name && strings.Contains(string(event.data), field) {
				return names
			}
		case <-deadline:
			t.Fatalf("the space's stream did not tell a %s event with %s; it told %v", name, field, names)
		}
	}
}

// spaceToldAll waits until the events of a space's stream hold each of the
// tests, in any order.
func spaceToldAll(t *testing.T, told <-chan spaceEvent, tests ...func(spaceEvent) bool) {
	t.Helper()
	deadline := time.After(patience)
	for len(tests) > 0 {
		select {
		case event, open := <-told:
			if !open {
				t.Fatal("the space's stream ended")
			}
			tests = slices.DeleteFunc(tests, func(test func(spaceEvent) bool) bool { return test(event) })
		case <-deadline:
			t.Fatalf("the space's stream did not tell %d of the events wanted", len(tests))
		}
	}
}

// A space's events tell its agents, providers and MCP servers, and the
// sessions of its agents, each as it is now whenever it changes, and what
// of them is deleted.
func TestSpaceEvents(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	told := s.followSpace("", "default")
	provider := s.provider()
	if got := spaceTold(t, told, "provider", func(p v1.Provider) bool { return p.ID == provider }); got.Space != "default" || got.Name != "models" {
		t.Errorf("the provider event = %+v", got)
	}
	server := s.create("/v1/mcp-servers", `{"name": "web", "transport": "stdio", "command": "uvx"}`)
	spaceTold(t, told, "mcp_server", func(m v1.McpServer) bool { return m.ID == server && m.Name == "web" })
	agent := s.create("/v1/agents", `{"name": "an agent", "harness": "opencode", "model": "a-model", "provider": "`+provider+`"}`)
	spaceTold(t, told, "agent", func(a v1.Agent) bool { return a.ID == agent && a.Name == "an agent" })
	if status := s.request("PUT", "/v1/agents/"+agent, `{"name": "a renamed agent", "harness": "opencode", "model": "a-model", "provider": "`+provider+`", "mcp_servers": ["`+server+`"]}`, nil); status != http.StatusOK {
		t.Fatalf("PUT of the agent: status %d", status)
	}
	spaceTold(t, told, "agent", func(a v1.Agent) bool { return a.ID == agent && a.Name == "a renamed agent" && len(a.McpServers) == 1 })
	// The agent names its server as the server is renamed.
	if status := s.request("PUT", "/v1/mcp-servers/"+server, `{"name": "search", "transport": "stdio", "command": "uvx"}`, nil); status != http.StatusOK {
		t.Fatalf("PUT of the MCP server: status %d", status)
	}
	spaceTold(t, told, "agent", func(a v1.Agent) bool { return a.ID == agent && slices.Equal(a.McpServerNames, []string{"search"}) })

	remote := s.remote(agent, a2a.TransportProtocolHTTPJSON)
	sent := tell(t, remote, saying("", "hello"))
	spaceTold(t, told, "session", func(session v1.Session) bool { return session.ID == sent.ContextID && session.AgentID == agent })
	given := s.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)
	given.Tell("finished", finished)
	spaceTold(t, told, "session", func(session v1.Session) bool {
		return session.ID == sent.ContextID && session.LastTurn != nil && session.LastTurn.State == "completed"
	})

	s.request("DELETE", "/v1/mcp-servers/"+server, "", nil)
	spaceTold(t, told, "deleted", func(gone v1.Deleted) bool { return gone == v1.Deleted{Kind: "mcp_server", ID: server} })
	if status := s.request("DELETE", "/v1/agents/"+agent, "", nil); status != http.StatusNoContent {
		t.Fatalf("DELETE of the agent: status %d", status)
	}
	// The agent and its sessions end together.
	spaceToldAll(t, told, func(event spaceEvent) bool {
		var gone v1.Deleted
		return event.name == "deleted" && json.Unmarshal(event.data, &gone) == nil && gone == v1.Deleted{Kind: "agent", ID: agent}
	}, func(event spaceEvent) bool {
		var session v1.Session
		return event.name == "session" && json.Unmarshal(event.data, &session) == nil && session.ID == sent.ContextID && session.EndedAt != nil
	})
	s.request("DELETE", "/v1/providers/"+provider, "", nil)
	spaceTold(t, told, "deleted", func(gone v1.Deleted) bool { return gone == v1.Deleted{Kind: "provider", ID: provider} })
}

// A space's events tell what the caller may see: providers and MCP servers
// to its editors, and agents and their sessions to its members too.
func TestSpaceEventsByRole(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	i.defaultSpace = auth.Roles{
		Editors: []auth.Rule{{Claim: "groups", Values: []string{"team-a-leads"}}},
		Members: []auth.Rule{{Claim: "groups", Values: []string{"team-a"}}},
	}
	s := i.supervisor()
	lead := issuer.TokenWith(t, map[string]any{"sub": "lee", "groups": []string{"team-a-leads"}})
	member := issuer.TokenWith(t, map[string]any{"sub": "mia", "groups": []string{"team-a"}})
	other := issuer.TokenWith(t, map[string]any{"sub": "max", "groups": []string{"team-a"}})
	stranger := issuer.TokenWith(t, map[string]any{"sub": "sam"})
	if status, _ := s.requestAs(stranger, "GET", "/v1/spaces/default/events", "", nil); status != http.StatusNotFound {
		t.Errorf("a stranger follows the space: status %d, want 404", status)
	}
	leads, members, others := s.followSpace(lead, "default"), s.followSpace(member, "default"), s.followSpace(other, "default")

	var provider v1.Provider
	s.requestAs(lead, "POST", "/v1/providers", `{"name": "models", "url": "https://models.example.com/v1"}`, &provider)
	var agent v1.Agent
	s.requestAs(lead, "POST", "/v1/agents", `{"name": "an agent", "harness": "opencode", "model": "a-model", "provider": "`+provider.ID+`"}`, &agent)
	// Changes of a moment are told in any order.
	spaceToldAll(t, leads, func(event spaceEvent) bool {
		return event.name == "provider" && strings.Contains(string(event.data), provider.ID)
	}, func(event spaceEvent) bool {
		return event.name == "agent" && strings.Contains(string(event.data), agent.ID)
	})
	if names := spaceEventsUntil(t, members, "agent", agent.ID); len(names) != 1 {
		t.Errorf("the events that a member is told = %v, want only the agent", names)
	}
	spaceEventsUntil(t, others, "agent", agent.ID)
	sent := tell(t, s.remoteAs(agent.ID, member), saying("", "hello"))
	spaceTold(t, members, "session", func(session v1.Session) bool { return session.ID == sent.ContextID })
	spaceTold(t, others, "session", func(session v1.Session) bool {
		return session.ID == sent.ContextID && session.Owner != nil && session.Owner.Subject == "mia"
	})
}

// A space's events tell the space as its declaration changes, and that it
// is gone when it is deleted, after which they end.
func TestSpaceEventsFollowTheDeclaration(t *testing.T) {
	t.Parallel()
	i, client := declaring(t)
	s := i.supervisor()
	declare(t, client, "team-a")
	eventually(t, "team-a is ready", func() bool { return atespaceOf(t, client, "team-a") != "" })
	told := s.followSpace("", "team-a")
	declared := client.Resource(spaces.Resource).Namespace("aviary-system")
	read, err := declared.Get(context.Background(), "team-a", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	vault := map[string]any{"vault": map[string]any{"address": "https://vault.example.com", "path": "team-a/aviary", "token": map[string]any{"value": "a-token"}}}
	if err := unstructured.SetNestedMap(read.Object, vault, "spec", "secretProvider"); err != nil {
		t.Fatal(err)
	}
	if _, err := declared.Update(context.Background(), read, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	spaceTold(t, told, "space", func(space v1.Space) bool {
		return space.Name == "team-a" && space.SecretProvider != nil && space.SecretProvider.Vault.Path == "team-a/aviary"
	})
	if err := declared.Delete(context.Background(), "team-a", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	spaceTold(t, told, "deleted", func(gone v1.Deleted) bool { return gone.Kind == "space" })
	for event := range told {
		t.Errorf("an event after the space is deleted: %+v", event)
	}
}
