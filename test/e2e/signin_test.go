package e2e

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	v1 "aviary/api/v1"
)

// issuer is the issuer of the Keycloak of make keycloak, which its tokens
// name.
const issuer = "http://keycloak.localhost:8081/realms/aviary"

// tokenOf returns a token that the Keycloak of make keycloak gives the user,
// whose password is the username.
func tokenOf(t *testing.T, user string) string {
	t.Helper()
	response, err := http.PostForm(keycloakURL+"/realms/aviary/protocol/openid-connect/token", url.Values{
		"grant_type": {"password"}, "client_id": {"aviary"}, "username": {user}, "password": {user},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var answer struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(response.Body).Decode(&answer); err != nil || response.StatusCode != http.StatusOK || answer.AccessToken == "" {
		t.Fatalf("a token of %s from Keycloak: status %d, %v", user, response.StatusCode, err)
	}
	return answer.AccessToken
}

// meOf returns who the API takes the caller with the token for.
func meOf(t *testing.T, token string) v1.Me {
	t.Helper()
	var me v1.Me
	if status := requestAs(t, token, "GET", "/v1/me", "", &me); status != http.StatusOK {
		t.Fatalf("GET /v1/me: status %d", status)
	}
	return me
}

// TestSignIn runs the tests on the installation after `make keycloak`, where
// callers sign in with the tokens of its Keycloak: alice administers the
// installation, and in the space default bob is an editor and carol a
// member. dave has no role.
func TestSignIn(t *testing.T) {
	if !signingIn {
		t.Skip("callers do not sign in: make keycloak has them sign in")
	}
	if keycloakURL == "" {
		t.Fatal("AVIARY_E2E_KEYCLOAK must be set: run the tests with `make e2e`")
	}
	alice, bob, carol, dave := tokenOf(t, "alice"), tokenOf(t, "bob"), tokenOf(t, "carol"), tokenOf(t, "dave")

	response, err := http.Get(apiURL + "/v1/agents")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized || !strings.HasPrefix(response.Header.Get("WWW-Authenticate"), "Bearer") {
		t.Errorf("a request without a token: status %d, WWW-Authenticate %q", response.StatusCode, response.Header.Get("WWW-Authenticate"))
	}

	// A Space makes carol an editor of its space.
	name := unique("signed")
	spaces := resources.Resource(space).Namespace(system)
	declared := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "aviary.io/v1alpha1", "kind": "Space", "metadata": map[string]any{"name": name},
		"spec": map[string]any{"editors": []any{map[string]any{"claim": "groups", "values": []any{"team-a"}}}},
	}}
	if _, err := spaces.Create(ctx, declared, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = spaces.Delete(context.Background(), name, metav1.DeleteOptions{}) })
	eventually(t, time.Minute, "the Space did not become ready", func() bool {
		read, err := spaces.Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		conditions, _, _ := unstructured.NestedSlice(read.Object, "status", "conditions")
		for _, condition := range conditions {
			if fields, _ := condition.(map[string]any); fields["type"] == "Ready" && fields["status"] == "True" {
				return true
			}
		}
		return false
	})
	// Each Supervisor reads the roles from its own copy of the Spaces.
	eventually(t, soon, "carol did not become an editor of the Space's space", func() bool {
		return meOf(t, carol).Roles[name] == "editor"
	})
	for _, test := range []struct {
		user, token string
		admin       bool
		roles       map[string]string
	}{
		{"alice", alice, true, nil},
		{"bob", bob, false, map[string]string{"default": "editor"}},
		{"carol", carol, false, map[string]string{"default": "member", name: "editor"}},
		{"dave", dave, false, nil},
	} {
		if me := meOf(t, test.token); me.Kind != "person" || me.Issuer != issuer || me.Name != test.user || me.Admin != test.admin || !maps.Equal(me.Roles, test.roles) {
			t.Errorf("%s is %+v, want one of that name, an administrator: %t, with the roles %v", test.user, me, test.admin, test.roles)
		}
	}

	// bob registers an agent in the space default, where carol may not.
	provider := createAs(t, bob, "/v1/providers", v1.Provider{Name: "mock", URL: mockURL, APIKey: secret(mockKey)})
	agent := createAs(t, bob, "/v1/agents", v1.Agent{Name: "signed-in " + harnesses[0], Harness: harnesses[0], Provider: provider, Model: "mock"})
	if status := requestAs(t, carol, "POST", "/v1/providers", `{"name": "mock", "url": "`+mockURL+`"}`, nil); status != http.StatusForbidden {
		t.Errorf("carol registers a provider in the space default: status %d, want 403", status)
	}
	createAs(t, carol, "/v1/providers", v1.Provider{Space: name, Name: "mock", URL: mockURL})
	for _, path := range []string{"/v1/agents/" + agent, "/a2a/agents/" + agent + "/.well-known/agent-card.json"} {
		if status := requestAs(t, dave, "GET", path, "", nil); status != http.StatusNotFound {
			t.Errorf("dave gets %s: status %d, want 404", path, status)
		}
	}

	// carol's session is hers. bob, an editor of its space, reads it but does
	// not end it. The administrator reads it, and sends to it as the
	// administrator: their messages at once run one after the other.
	c := talkAs(t, carol, agent)
	said := "say " + unique("hers")
	hers := c.run(said)
	sessionsOf := func(token, agent, query string) []string {
		var listed v1.Sessions
		if status := requestAs(t, token, "GET", "/v1/agents/"+agent+"/sessions"+query, "", &listed); status != http.StatusOK {
			t.Fatalf("list the sessions of %s: status %d", agent, status)
		}
		var ids []string
		for _, session := range listed.Sessions {
			ids = append(ids, session.ID)
		}
		return ids
	}
	for _, test := range []struct {
		user, token, query string
		want               []string
	}{
		{"carol", carol, "", []string{c.session}}, {"bob", bob, "", []string{c.session}}, {"alice", alice, "", []string{c.session}},
		{"carol", carol, "?mine=true", []string{c.session}}, {"bob", bob, "?mine=true", nil},
	} {
		if listed := sessionsOf(test.token, agent, test.query); !slices.Equal(listed, test.want) {
			t.Errorf("the sessions that %s lists with %q = %v, want %v", test.user, test.query, listed, test.want)
		}
	}
	var read v1.Session
	if status := requestAs(t, bob, "GET", "/v1/sessions/"+c.session, "", &read); status != http.StatusOK ||
		read.Owner == nil || read.Owner.Issuer != issuer || read.Owner.Name != "carol" {
		t.Errorf("bob gets the session of carol: status %d, owner %+v, want carol", status, read.Owner)
	}
	if status := requestAs(t, bob, "DELETE", "/v1/sessions/"+c.session, "", nil); status != http.StatusForbidden {
		t.Errorf("bob ends the session of carol: status %d, want 403", status)
	}
	administering := remoteAs(t, alice, agent, a2a.TransportProtocolHTTPJSON)
	listed, err := administering.ListTasks(ctx, &a2a.ListTasksRequest{ContextID: c.session, IncludeArtifacts: true})
	if err != nil || len(listed.Tasks) != 1 {
		t.Fatalf("the administrator lists the tasks of carol's session: %v, %v", listed, err)
	}
	if read := turnOf(t, listed.Tasks[0]); !strings.Contains(read.said(), strings.TrimPrefix(said, "say ")) {
		t.Errorf("the administrator reads carol's turn as saying %q", read.said())
	}
	administrator := meOf(t, alice).Subject
	joined := &conversation{t: t, agent: agent, remote: administering, session: c.session}
	following := followSession(t, carol, c.session)
	reply := strings.Repeat("report ", 800) + unique("end")
	saidByAlice := "say " + reply
	sentByAlice, sentByCarol := joined.send(saidByAlice), c.send("say "+unique("again"))
	mine, again := joined.end(sentByAlice.ID), c.end(sentByCarol.ID)
	if mine.State != "completed" || mine.SessionID != c.session || mine.Sender.Issuer != issuer || mine.Sender.Subject != administrator {
		t.Errorf("the administrator's turn in carol's session = %+v, want one that the administrator sent", mine)
	}
	if again.State != "completed" || again.Sender.Subject != meOf(t, carol).Subject || again.StartedAt == nil || mine.EndedAt == nil || !again.StartedAt.After(*mine.EndedAt) {
		t.Errorf("carol's turn sent with the administrator's = %+v, want one of carol that began after the administrator's (%+v) ended", again, mine)
	}
	// carol is told of both turns as they are queued, with their numbers and
	// their senders.
	for _, want := range []struct {
		task       a2a.TaskID
		seq        int
		user, name string
	}{{sentByAlice.ID, mine.Seq, administrator, "alice"}, {sentByCarol.ID, again.Seq, meOf(t, carol).Subject, "carol"}} {
		select {
		case event := <-following:
			if event.Task != string(want.task) || event.Seq != want.seq || event.Sender == nil || event.Sender.Subject != want.user || event.Sender.Name != want.name {
				t.Errorf("carol is told %+v, want the task %s of %s", event, want.task, want.name)
			}
		case <-time.After(soon):
			t.Fatalf("carol is not told of the task %s", want.task)
		}
	}
	// carol reads what the administrator said, and the answer, in the task's
	// history.
	task, err := c.remote.GetTask(ctx, &a2a.GetTaskRequest{ID: sentByAlice.ID})
	if err != nil || len(task.History) < 2 || task.History[0].Parts[0].Text() != saidByAlice ||
		task.History[len(task.History)-1].Role != a2a.MessageRoleAgent {
		t.Fatalf("carol could not read the administrator's message and answer: %v", err)
	}
	checkLinkedReply(t, task, reply, carol, dave)

	// carol's agent calls another agent as carol: the session that it opens
	// is carol's.
	callee := createAs(t, bob, "/v1/agents", v1.Agent{Name: "signed-in callee", Harness: harnesses[0], Provider: provider, Model: "mock"})
	if said := c.run(call + callee).said(); !strings.Contains(said, "status 200") || !strings.Contains(said, "pong") {
		t.Errorf("carol's agent calls another agent: said %q, want status 200 and the other agent's answer", said)
	}
	if listed := sessionsOf(carol, callee, "?mine=true"); len(listed) != 1 {
		t.Errorf("the sessions of the agent that carol's agent called, as carol lists hers = %v, want one", listed)
	}
	if listed := sessionsOf(bob, callee, "?mine=true"); len(listed) != 0 {
		t.Errorf("the sessions of the agent that carol's agent called, as bob lists his = %v, want none", listed)
	}

	// A provider and an MCP server of the user's token get the token of
	// the turn's sender.
	tokened := createAs(t, bob, "/v1/providers", v1.Provider{Name: "mock of the user's token", URL: mockURL, Auth: v1.AuthUserToken})
	web := createAs(t, bob, "/v1/mcp-servers", v1.McpServer{
		Name: "web", Transport: v1.TransportHTTP, URL: "http://" + mcpHost + "/mcp", Auth: v1.AuthUserToken,
	})
	helper := createAs(t, bob, "/v1/agents", v1.Agent{
		Name: "signed-in helper", Harness: harnesses[0], Provider: tokened, Model: "mock", McpServers: []string{web},
	})
	// Neither carol, a member who owns the session, nor bob, an editor who
	// does not, turns a server on in it.
	for _, test := range []struct{ user, token string }{{"carol", carol}, {"bob", bob}} {
		if status := requestAs(t, test.token, "PUT", "/v1/sessions/"+c.session+"/mcp-servers/"+web, `{"enabled": true}`, nil); status != http.StatusForbidden {
			t.Errorf("%s turns a server on in carol's session: status %d, want 403", test.user, status)
		}
	}
	asked := talkAs(t, carol, helper)
	subject := meOf(t, carol).Subject
	if whose := asked.run("whose"); !strings.Contains(whose.said(), "the token of "+subject) {
		t.Errorf("the model of the user's token said %q, want the token of carol, %s", whose.said(), subject)
	}
	if heard := asked.run(`use web headers {"names": ["authorization"]}`); !strings.Contains(heard.said(), "authorization: Bearer "+carol) {
		t.Errorf("the MCP server of the user's token was not sent carol's token: said %q", heard.said())
	}
	interjecting := &conversation{t: t, agent: helper, remote: remoteAs(t, alice, helper, a2a.TransportProtocolHTTPJSON), session: asked.session}
	if whose := interjecting.run("whose"); !strings.Contains(whose.said(), "the token of "+administrator) {
		t.Errorf("the model of the user's token in the administrator's turn said %q, want the token of the administrator, %s", whose.said(), administrator)
	}

	// The egress gateway's log names the sender of each turn as the user of
	// its requests.
	for _, test := range []struct{ turn, user string }{{hers.ID, subject}, {mine.ID, administrator}} {
		eventually(t, soon, "the egress log has no request of the turn "+test.turn, func() bool {
			for _, line := range egressLog(t) {
				if line["turn"] == test.turn && line["authority"] == mockHost {
					if line["user"] != test.user || line["issuer"] != issuer {
						t.Fatalf("the log of a request of the turn %s = %v, want the user %s of %s", test.turn, line, test.user, issuer)
					}
					return true
				}
			}
			return false
		})
	}

	// The sessions from before callers signed in have no owner: the members
	// of their space read them, and only the administrator acts in them.
	var agents v1.Agents
	if status := requestAs(t, alice, "GET", "/v1/agents?space=default", "", &agents); status != http.StatusOK {
		t.Fatalf("the administrator lists the agents: status %d", status)
	}
	before := ""
	for _, listed := range agents.Agents {
		if sessions := sessionsOf(alice, listed.ID, ""); strings.HasPrefix(listed.Name, "e2e ") && len(sessions) > 0 {
			before = listed.ID
			if mine := sessionsOf(carol, listed.ID, "?mine=true"); len(mine) != 0 {
				t.Errorf("carol lists sessions from before sign-in as hers: %v", mine)
			}
			var read v1.Session
			if status := requestAs(t, carol, "GET", "/v1/sessions/"+sessions[0], "", &read); status != http.StatusOK || read.Owner != nil {
				t.Errorf("carol gets a session from before sign-in: status %d, owner %+v, want none", status, read.Owner)
			}
			if status := requestAs(t, carol, "PUT", "/v1/sessions/"+sessions[0], `{"title": "mine"}`, nil); status != http.StatusForbidden {
				t.Errorf("carol titles a session from before sign-in: status %d, want 403", status)
			}
			break
		}
	}
	if before == "" {
		t.Error("no agent has a session from before callers signed in: the tests without sign-in run first")
	}
}

// The link advertised to an A2A client must work outside the cluster and
// require the same access as the task.
func checkLinkedReply(t *testing.T, task *a2a.Task, want, member, outsider string) {
	t.Helper()
	for _, artifact := range task.Artifacts {
		for _, part := range artifact.Parts {
			link, ok := part.Content.(a2a.URL)
			if !ok || part.MediaType != "text/plain" {
				continue
			}
			path, ok := strings.CutPrefix(string(link), apiURL+"/")
			if !ok {
				t.Fatalf("the reply link points outside the API: %s", link)
			}
			status, body := exchange(t, member, "GET", "/"+path, "")
			if status != http.StatusOK || string(body) != want {
				t.Errorf("linked reply: status %d, got %d bytes, want %d", status, len(body), len(want))
			}
			if status := requestAs(t, outsider, "GET", "/"+path, "", nil); status != http.StatusNotFound {
				t.Errorf("a caller outside the space got status %d for the reply, want 404", status)
			}
			return
		}
	}
	t.Fatal("the task has no link to the full answer")
}
