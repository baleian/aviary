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
	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/auth"
)

// sessionEvent is an event of a session's stream, as a client reads it: a
// task event's data in told, and a context event's in context.
type sessionEvent struct {
	id, name string
	told     v1.SessionEvent
	context  v1.ContextWindow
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
			case strings.HasPrefix(line, "data: "):
				_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event.told)
			case line == "" && event.id != "":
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

// nextEvent returns the next event of a session's stream.
func nextEvent(t *testing.T, told <-chan sessionEvent) sessionEvent {
	t.Helper()
	select {
	case event, open := <-told:
		if !open {
			t.Fatal("the session's stream ended")
		}
		return event
	case <-time.After(patience):
		t.Fatal("the session's stream told nothing")
	}
	return sessionEvent{}
}

// A session's events tell each turn as it is queued in the session, with its
// sender and the sender's name where callers sign in: also the turns that
// others send. A new client gets only what comes after it, and one that
// comes back with the ID of the last event that it got gets what followed.
func TestSessionEvents(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	i.defaultSpace = auth.Roles{Members: []auth.Rule{{Claim: "groups", Values: []string{"team-a"}}}}
	s := i.supervisor()
	admin := issuer.TokenWith(t, map[string]any{"sub": "ada", "preferred_username": "Ada", "groups": []string{"aviary-admins"}})
	owner := issuer.TokenWith(t, map[string]any{"sub": "mia", "preferred_username": "Mia", "groups": []string{"team-a"}})
	stranger := issuer.TokenWith(t, map[string]any{"sub": "sam", "groups": []string{"team-a"}})
	var provider v1.Provider
	var agent v1.Agent
	s.requestAs(admin, "POST", "/v1/providers", `{"name": "models", "url": "https://models.example.com/v1"}`, &provider)
	s.requestAs(admin, "POST", "/v1/agents", `{"name": "an agent", "harness": "opencode", "model": "a-model", "provider": "`+provider.ID+`"}`, &agent)
	owning, administering := s.remoteAs(agent.ID, owner), s.remoteAs(agent.ID, admin, activity)
	first := tell(t, owning, saying("", "hello"))
	given := s.service.TurnWith(t, string(first.ID))
	given.Tell("started", started)

	told := s.followSession(owner, first.ContextID, "")
	behind := tell(t, administering, saying(first.ContextID, "and me"))
	again := tell(t, owning, saying(first.ContextID, "again"))
	adas := nextEvent(t, told)
	if adas.told.Task != string(behind.ID) || adas.told.Seq != 2 || adas.told.Sender == nil ||
		*adas.told.Sender != (v1.Sender{Issuer: issuer.URL, Subject: "ada", Name: "Ada"}) {
		t.Errorf("the first event = %+v, want the administrator's turn", adas)
	}
	if mias := nextEvent(t, told); mias.told.Task != string(again.ID) || mias.told.Seq != 3 || mias.told.Sender == nil || mias.told.Sender.Name != "Mia" {
		t.Errorf("the second event = %+v, want mia's turn", mias)
	}
	if later := nextEvent(t, s.followSession(owner, first.ContextID, adas.id)); later.told.Task != string(again.ID) {
		t.Errorf("the event after the first, for a client that comes back = %+v, want mia's turn", later)
	}

	// The task's record names the sender, also after the event log forgets
	// the turn.
	if err := s.log.Expire(context.Background(), uuid.MustParse(string(behind.ID)), 0); err != nil {
		t.Fatal(err)
	}
	read := task(t, administering, behind.ID)
	record, _ := read.Metadata[activity].(map[string]any)
	if sender, _ := record["sender"].(map[string]any); sender["name"] != "Ada" || sender["subject"] != "ada" {
		t.Errorf("the record of the administrator's turn names %v as its sender, want Ada", record["sender"])
	}
	// The record names the sender as the sender's latest message names it.
	renamed := issuer.TokenWith(t, map[string]any{"sub": "ada", "preferred_username": "Ada L.", "groups": []string{"aviary-admins"}})
	tell(t, s.remoteAs(agent.ID, renamed), saying(first.ContextID, "renamed"))
	read = task(t, administering, behind.ID)
	record, _ = read.Metadata[activity].(map[string]any)
	if sender, _ := record["sender"].(map[string]any); sender["name"] != "Ada L." {
		t.Errorf("the record of the administrator's turn names %v as its sender after a rename, want Ada L.", record["sender"])
	}

	// Others do not see the session.
	if status, _ := s.requestAs(stranger, "GET", "/v1/sessions/"+first.ContextID+"/events", "", nil); status != http.StatusNotFound {
		t.Errorf("another member follows the session: status %d, want 404", status)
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
}
