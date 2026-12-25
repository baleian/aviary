package app

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/auth"
	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/store/storetest"
)

// sessionEvent is an event of a session's stream, as a client reads it: a
// task event's data in told, a context event's in context, a title event's in
// title, a sandbox event's in sandbox, a resources event's in resources, and a
// session event's in session.
type sessionEvent struct {
	id, name  string
	told      v1.SessionEvent
	context   v1.ContextWindow
	title     v1.TitleEvent
	sandbox   v1.SandboxEvent
	resources v1.Resources
	session   v1.Session
}

// followSession follows the events of the session with the token, after the
// event with the ID after if it is not empty. The stream ends with the test.
func (s *supervisor) followSession(token, session, after string) <-chan sessionEvent {
	s.t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	s.t.Cleanup(stop)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, s.api+"/v1/sessions/"+session+"/events", nil)
	if err != nil {
		s.t.Fatal(err)
	}
	request.Header.Set("Accept", "text/event-stream")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	if after != "" {
		request.Header.Set("Last-Event-ID", after)
	}
	response, err := httpClient.Do(request)
	if err != nil {
		s.t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || response.Header.Get("Content-Type") != "text/event-stream" {
		response.Body.Close()
		s.t.Fatalf("follow the events of session %s: status %d, %s", session, response.StatusCode, response.Header.Get("Content-Type"))
	}
	told := make(chan sessionEvent)
	go func() {
		defer close(told)
		defer response.Body.Close()
		lines := bufio.NewScanner(response.Body)
		var event sessionEvent
		for lines.Scan() {
			switch line := lines.Text(); {
			case strings.HasPrefix(line, "id: "):
				event.id = strings.TrimPrefix(line, "id: ")
			case strings.HasPrefix(line, "event: "):
				event.name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: ") && event.name == "context":
				_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event.context)
			case strings.HasPrefix(line, "data: ") && event.name == "title":
				_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event.title)
			case strings.HasPrefix(line, "data: ") && event.name == "sandbox":
				_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event.sandbox)
			case strings.HasPrefix(line, "data: ") && event.name == "resources":
				_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event.resources)
			case strings.HasPrefix(line, "data: ") && event.name == "session":
				_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event.session)
			case strings.HasPrefix(line, "data: "):
				_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event.told)
			case line == "" && event.name != "":
				select {
				case told <- event:
				case <-ctx.Done():
					return
				}
				event = sessionEvent{}
			}
		}
	}()
	return told
}

// nextEvent returns the next task, context, title or resources event of a
// session's stream. The session and background events, which tell how the session is, and
// the sandbox events are skipped.
func nextEvent(t *testing.T, told <-chan sessionEvent) sessionEvent {
	t.Helper()
	deadline := time.After(patience)
	for {
		select {
		case event, open := <-told:
			if !open {
				t.Fatal("the session's stream ended")
			}
			if event.name != "session" && event.name != "background" && event.name != "sandbox" {
				return event
			}
		case <-deadline:
			t.Fatal("the session's stream told nothing")
		}
	}
}

// nextSandbox returns the data of the next sandbox event of a session's
// stream, skipping the other events.
func nextSandbox(t *testing.T, told <-chan sessionEvent) v1.SandboxEvent {
	t.Helper()
	deadline := time.After(patience)
	for {
		select {
		case event, open := <-told:
			if !open {
				t.Fatal("the session's stream ended")
			}
			if event.name == "sandbox" {
				return event.sandbox
			}
		case <-deadline:
			t.Fatal("the session's stream told no sandbox")
		}
	}
}

// sessionTold returns the first session event of a session's stream that
// holds, skipping the other events.
func sessionTold(t *testing.T, told <-chan sessionEvent, holds func(v1.Session) bool) v1.Session {
	t.Helper()
	deadline := time.After(patience)
	for {
		select {
		case event, open := <-told:
			if !open {
				t.Fatal("the session's stream ended")
			}
			if event.name == "session" && holds(event.session) {
				return event.session
			}
		case <-deadline:
			t.Fatal("the session's stream did not tell the session as wanted")
		}
	}
}

// ends fails the test unless the session's stream ends.
func ends(t *testing.T, told <-chan sessionEvent) {
	t.Helper()
	deadline := time.After(patience)
	for {
		select {
		case _, open := <-told:
			if !open {
				return
			}
		case <-deadline:
			t.Fatal("the session's stream did not end")
		}
	}
}

// A member following the session sees new turns with the owner's identity
// and can resume after the last event they received.
func TestSessionEvents(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	i.defaultSpace = auth.Roles{Members: []auth.Rule{{Claim: "groups", Values: []string{"team-a"}}}}
	s := i.supervisor()
	admin := issuer.TokenWith(t, map[string]any{"sub": "ada", "preferred_username": "Ada", "groups": []string{"aviary-admins"}})
	owner := issuer.TokenWith(t, map[string]any{"sub": "mia", "preferred_username": "Mia", "groups": []string{"team-a"}})
	member := issuer.TokenWith(t, map[string]any{"sub": "max", "groups": []string{"team-a"}})
	stranger := issuer.TokenWith(t, map[string]any{"sub": "sam"})
	var provider v1.Provider
	var agent v1.Agent
	s.requestAs(admin, "POST", "/v1/providers", `{"name": "models", "url": "https://models.example.com/v1"}`, &provider)
	s.requestAs(admin, "POST", "/v1/agents", `{"name": "an agent", "harness": "opencode", "model": "a-model", "provider": "`+provider.ID+`"}`, &agent)
	owning, administering := s.remoteAs(agent.ID, owner), s.remoteAs(agent.ID, admin, activity)
	first := tell(t, owning, saying("", "hello"))
	given := s.service.TurnWith(t, string(first.ID))
	given.Tell("started", started)

	told := s.followSession(member, first.ContextID, "")
	behind := tell(t, owning, saying(first.ContextID, "one more"))
	again := tell(t, owning, saying(first.ContextID, "again"))
	second := nextEvent(t, told)
	if second.told.Task != string(behind.ID) || second.told.Seq != 2 || second.told.Sender == nil ||
		*second.told.Sender != (v1.Sender{Issuer: issuer.URL, Subject: "mia", Name: "Mia"}) {
		t.Errorf("the first event = %+v, want the owner's turn", second)
	}
	if mias := nextEvent(t, told); mias.told.Task != string(again.ID) || mias.told.Seq != 3 || mias.told.Sender == nil || mias.told.Sender.Name != "Mia" {
		t.Errorf("the second event = %+v, want mia's turn", mias)
	}
	if later := nextEvent(t, s.followSession(member, first.ContextID, second.id)); later.told.Task != string(again.ID) {
		t.Errorf("the event after the first, for a client that comes back = %+v, want mia's turn", later)
	}

	// A queued turn has no output stream. Its record names the sender.
	read := task(t, administering, behind.ID)
	record, _ := read.Metadata[activity].(map[string]any)
	if sender, _ := record["sender"].(map[string]any); sender["name"] != "Mia" || sender["subject"] != "mia" {
		t.Errorf("the record of the owner's turn names %v as its sender, want Mia", record["sender"])
	}
	// The record names the sender as the sender's latest message names it.
	renamed := issuer.TokenWith(t, map[string]any{"sub": "mia", "preferred_username": "Mia L.", "groups": []string{"team-a"}})
	tell(t, s.remoteAs(agent.ID, renamed), saying(first.ContextID, "renamed"))
	read = task(t, administering, behind.ID)
	record, _ = read.Metadata[activity].(map[string]any)
	if sender, _ := record["sender"].(map[string]any); sender["name"] != "Mia L." {
		t.Errorf("the record of the owner's turn names %v as its sender after a rename, want Mia L.", record["sender"])
	}

	// Every member of the space follows the session, and sees whose it is.
	// Others do not see it.
	sessionTold(t, s.followSession(member, first.ContextID, ""), func(session v1.Session) bool {
		return session.Owner != nil && *session.Owner == (v1.Sender{Issuer: issuer.URL, Subject: "mia", Name: "Mia L."})
	})
	if status, _ := s.requestAs(stranger, "GET", "/v1/sessions/"+first.ContextID+"/events", "", nil); status != http.StatusNotFound {
		t.Errorf("a stranger follows the session: status %d, want 404", status)
	}
	// So the members list the sessions of the space's agents, and their own.
	for query, want := range map[string]int{"": 1, "?mine=true": 0} {
		var listed v1.Sessions
		if status, _ := s.requestAs(member, "GET", "/v1/spaces/default/sessions"+query, "", &listed); status != http.StatusOK || len(listed.Sessions) != want {
			t.Errorf("a member lists the sessions of the space%s: status %d, %d sessions, want %d", query, status, len(listed.Sessions), want)
		}
	}
	if status, _ := s.requestAs(stranger, "GET", "/v1/spaces/default/sessions", "", nil); status != http.StatusNotFound {
		t.Errorf("a stranger lists the sessions of the space: status %d, want 404", status)
	}
}

// Where callers do not sign in, a session's events have no sender.
func TestSessionEventsWithoutSigningIn(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	remote := s.remote(s.agent(), a2a.TransportProtocolHTTPJSON)
	first := tell(t, remote, saying("", "hello"))
	told := s.followSession("", first.ContextID, "")
	given := s.service.TurnWith(t, string(first.ID))
	given.Tell("started", started)
	given.Tell("finished", finished)
	eventually(t, "the task completes", func() bool { return task(t, remote, first.ID).Status.State == a2a.TaskStateCompleted })
	next := tell(t, remote, saying(first.ContextID, "again"))
	if event := nextEvent(t, told); event.name != "task" || event.told.Task != string(next.ID) || event.told.Seq != 2 || event.told.Sender != nil {
		t.Errorf("the event = %+v, want the next turn without a sender", event)
	}
}

// A session's events tell how full the context of its harness is, as the
// harness tells it, to every client that follows the session.
func TestSessionEventsTellTheContext(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	remote := s.remote(s.agent(), a2a.TransportProtocolHTTPJSON)
	sent := tell(t, remote, saying("", "hello"))
	clients := []<-chan sessionEvent{s.followSession("", sent.ContextID, ""), s.followSession("", sent.ContextID, "")}
	given := s.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)
	given.Tell("context.update", map[string]int{"used": 18342, "size": 258400})
	for _, told := range clients {
		if event := nextEvent(t, told); event.name != "context" || event.context != (v1.ContextWindow{Used: 18342, Size: 258400}) {
			t.Errorf("the event = %+v, want the context", event)
		}
	}
	// A harness that does not tell it: the turn's end does, with no size.
	given.Tell("finished", map[string]any{"stop_reason": "end_turn", "context": map[string]int{"used": 20}})
	for _, told := range clients {
		if event := nextEvent(t, told); event.name != "context" || event.context != (v1.ContextWindow{Used: 20}) {
			t.Errorf("the event = %+v, want the context of the turn's end", event)
		}
	}
	// A client that comes later gets the newest context that the log has.
	if event := nextEvent(t, s.followSession("", sent.ContextID, "")); event.name != "context" || event.context != (v1.ContextWindow{Used: 20}) || event.id != "" {
		t.Errorf("the first event after the session, for a new client = %+v, want the newest context", event)
	}
}

// A session's events tell the title that its harness gives the conversation,
// which the session does not take. A client that comes later gets the newest.
func TestSessionEventsTellTheTitle(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	remote := s.remote(s.agent(), a2a.TransportProtocolHTTPJSON)
	sent := tell(t, remote, saying("", "hello"))
	told := s.followSession("", sent.ContextID, "")
	given := s.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)
	for _, title := range []string{"Greetings", "Farewells"} {
		given.Tell("session.update", map[string]string{"title": title})
		if event := nextEvent(t, told); event.name != "title" || event.title.Title != title {
			t.Errorf("the event = %+v, want the title %s", event, title)
		}
	}
	if event := nextEvent(t, s.followSession("", sent.ContextID, "")); event.name != "title" || event.title.Title != "Farewells" || event.id != "" {
		t.Errorf("the first event after the session, for a new client = %+v, want the newest title", event)
	}
	var session v1.Session
	if s.request("GET", "/v1/sessions/"+sent.ContextID, "", &session); session.Title != "hello" {
		t.Errorf("the session's title = %q, want that of its first message", session.Title)
	}
}

// A session's events tell how much of the CPU and memory of its sandbox is in
// use, as the runner of a turn tells it. A client that comes later gets the
// newest.
func TestSessionEventsTellTheResources(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	remote := s.remote(s.agent(), a2a.TransportProtocolHTTPJSON)
	sent := tell(t, remote, saying("", "hello"))
	told := s.followSession("", sent.ContextID, "")
	given := s.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)
	var first, second v1.Resources
	first.CPU.Used, first.CPU.Limit, first.Memory.Used, first.Memory.Limit = 0.42, 2, 1288490188, 2147483648
	second.CPU.Used, second.CPU.Limit, second.Memory.Used, second.Memory.Limit = 1.5, 2, 1610612736, 2147483648
	for _, resources := range []v1.Resources{first, second} {
		given.Tell("resources.update", resources)
		if event := nextEvent(t, told); event.name != "resources" || event.resources != resources {
			t.Errorf("the event = %+v, want the resources %+v", event, resources)
		}
	}
	if event := nextEvent(t, s.followSession("", sent.ContextID, "")); event.name != "resources" || event.resources != second || event.id != "" {
		t.Errorf("the first event after the session, for a new client = %+v, want the newest resources", event)
	}
}

// A session's events tell how the session's sandbox is readied for each turn
// until the turn's harness is ready, or the turn ends before: a new sandbox
// starts, and one that sleeps wakes. A client that comes later gets the
// newest.
func TestSessionEventsTellTheSandbox(t *testing.T) {
	t.Parallel()
	s := install(t, func(config *driver.Config) { config.Idle = 100 * time.Millisecond }).supervisor()
	remote := s.remote(s.agent(), a2a.TransportProtocolHTTPJSON)
	sent := tell(t, remote, saying("", "hello"))
	told := s.followSession("", sent.ContextID, "")
	readied := func(task a2a.TaskID, state string) {
		t.Helper()
		if event := nextSandbox(t, told); event != (v1.SandboxEvent{Task: string(task), State: state}) {
			t.Errorf("the sandbox event = %+v, want %s for %s", event, state, task)
		}
	}
	readied(sent.ID, "starting")
	given := s.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)
	readied(sent.ID, "ready")
	given.Tell("finished", finished)
	sessionTold(t, told, func(session v1.Session) bool { return session.Sandbox == "asleep" })

	// The sandbox wakes slowly, and the turn is cancelled before its harness
	// is ready.
	s.service.Slow(true)
	again := tell(t, remote, saying(sent.ContextID, "again"))
	readied(again.ID, "waking")
	if event := nextSandbox(t, s.followSession("", sent.ContextID, "")); event != (v1.SandboxEvent{Task: string(again.ID), State: "waking"}) {
		t.Errorf("the first sandbox event for a new client = %+v, want the waking", event)
	}
	if _, err := remote.CancelTask(context.Background(), &a2a.CancelTaskRequest{ID: again.ID}); err != nil {
		t.Fatal(err)
	}
	readied(again.ID, "ended")
}

// A session's events tell the session first, then each time that it changes
// to every client that follows it: its newest turn, its sandbox as it wakes
// and sleeps, its title, its MCP servers and its end, after which the stream
// ends. A client whose stream ends as changes may have been missed connects
// again.
func TestSessionEventsTellTheSession(t *testing.T) {
	t.Parallel()
	s := install(t, func(config *driver.Config) { config.Idle = 100 * time.Millisecond }).supervisor()
	web := s.create("/v1/mcp-servers", `{"name": "web", "transport": "stdio", "command": "uvx"}`)
	remote := s.remote(s.agent(), a2a.TransportProtocolHTTPJSON)
	sent := tell(t, remote, saying("", "hello"))
	told := s.followSession("", sent.ContextID, "")
	if first := sessionTold(t, told, func(v1.Session) bool { return true }); first.ID != sent.ContextID || first.LastTurn == nil {
		t.Errorf("the first event = %+v, want the session with its turn", first)
	}
	given := s.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)
	sessionTold(t, told, func(session v1.Session) bool { return session.Sandbox == "awake" })
	given.Tell("finished", finished)
	sessionTold(t, told, func(session v1.Session) bool { return session.LastTurn != nil && session.LastTurn.State == "completed" })
	sessionTold(t, told, func(session v1.Session) bool { return session.Sandbox == "asleep" })
	s.request("PUT", "/v1/sessions/"+sent.ContextID, `{"title": "Greetings"}`, nil)
	sessionTold(t, told, func(session v1.Session) bool { return session.Title == "Greetings" })
	s.request("PUT", "/v1/sessions/"+sent.ContextID+"/mcp-servers/"+web, `{"enabled": true}`, nil)
	sessionTold(t, told, func(session v1.Session) bool { return len(session.McpServers) == 1 && session.McpServers[0].ID == web })

	storetest.Exec(t, s.database, `select pg_terminate_backend(pid) from pg_stat_activity
		where datname = current_database() and query = 'listen aviary_changes'`)
	ends(t, told)
	told = s.followSession("", sent.ContextID, "")
	if again := sessionTold(t, told, func(v1.Session) bool { return true }); again.Title != "Greetings" {
		t.Errorf("the session for a client that connects again = %+v", again)
	}

	s.request("DELETE", "/v1/sessions/"+sent.ContextID, "", nil)
	sessionTold(t, told, func(session v1.Session) bool { return session.EndedAt != nil })
	ends(t, told)
	late := s.followSession("", sent.ContextID, "")
	if first := sessionTold(t, late, func(v1.Session) bool { return true }); first.EndedAt == nil {
		t.Errorf("the session for a client of an ended session = %+v", first)
	}
	ends(t, late)
}
