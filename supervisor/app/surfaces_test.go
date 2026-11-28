package app

import (
	"encoding/json"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"testing"
	"time"

	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/sandbox"
)

// drew is the event of one of the surface's messages.
func drew(surface string, drawn any) message {
	return message{"surface.update", map[string]any{"id": surface, "message": drawn}}
}

// waitsOn is the event of an agent's call, with the request ID request, that
// waits on the surface.
func waitsOn(surface, request string) message {
	return message{"surface.waiting", map[string]string{"id": surface, "request": request}}
}

// answeredOn is the event of the answer on the surface that request waited
// on.
func answeredOn(surface, request string, answer map[string]any) message {
	data := map[string]any{"id": surface, "request": request}
	maps.Copy(data, answer)
	return message{"surface.answered", data}
}

// answerOn answers on the surface of the turn and returns the response
// status and body.
func (s *supervisor) answerOn(turn, surface, body string) (int, map[string]any) {
	s.t.Helper()
	var reply map[string]any
	status, _ := s.request("POST", "/v1/turns/"+turn+"/surfaces/"+surface+"/answer", body, &reply)
	return status, reply
}

// heard waits for the Supervisor to deliver an answer on a surface, and
// returns the request and the answer.
func (r *runner) heard() (request, answer string) {
	r.installation.t.Helper()
	return r.Said(r.installation.t)
}

// sameJSON reports whether two texts are the same JSON value.
func sameJSON(t *testing.T, got, want string) bool {
	t.Helper()
	var has, was any
	if err := json.Unmarshal([]byte(got), &has); err != nil {
		t.Fatalf("%s: %v", got, err)
	}
	if err := json.Unmarshal([]byte(want), &was); err != nil {
		t.Fatalf("%s: %v", want, err)
	}
	return reflect.DeepEqual(has, was)
}

// The sandbox of a turn whose agent waits on a surface sleeps soon, well
// before the idle time, and an answer wakes it. The time that the turn waited
// does not count toward its limit.
func TestASurfaceThatWaitsSleepsUntilItsAnswer(t *testing.T) {
	t.Parallel()
	aviary := install(t, func(config *driver.Config) {
		// Long before the idle time.
		config.Idle = time.Hour
		config.WaitAwake = 50 * time.Millisecond
		config.MaxTurn = time.Second
		config.Sweep = 20 * time.Millisecond
	})
	aviary.service.KeepProcesses()
	s := aviary.supervisor()
	turn := s.send(s.session(), "write to Kim")
	runner := aviary.given(turn.ID)
	watching := s.watch(turn.ID)
	runner.report(started("harness-session"))
	created := map[string]any{"version": "1.0", "createSurface": map[string]any{"surfaceId": "mail", "catalogId": "urn:aviary:a2ui:v1"}}
	runner.report(drew("mail", created))
	runner.report(waitsOn("mail", "1"))
	if surfaces := s.turn(turn.ID).Surfaces; !slices.Equal(surfaces, []string{"mail"}) {
		t.Errorf("surfaces that wait = %v, want mail", surfaces)
	}
	eventually(t, patience, "the sandbox of the turn that waits does not sleep", func() bool {
		return aviary.service.State(runner.Sandbox) == sandbox.Asleep
	})
	time.Sleep(1500 * time.Millisecond)
	if record := s.turn(turn.ID); record.EndedAt != nil || aviary.service.State(runner.Sandbox) != sandbox.Asleep {
		t.Fatalf("turn that waited for longer than it may run = %+v, sandbox %s; want it to wait on, asleep",
			record, aviary.service.State(runner.Sandbox))
	}

	for body, want := range map[string]int{
		`{"text": ""}`: http.StatusBadRequest,
		`{"text": "Send", "action": {"name": ""}}`:                     http.StatusBadRequest,
		`{"text": "Send", "action": {"name": "send", "context": [1]}}`: http.StatusBadRequest,
		`{"text": "Send", "data": "body"}`:                             http.StatusBadRequest,
	} {
		if status, reply := s.answerOn(turn.ID, "mail", body); status != want {
			t.Errorf("answer %s = %d %v, want %d", body, status, reply, want)
		}
	}
	if status, reply := s.answerOn(turn.ID, "chart", `{"text": "Yes"}`); status != http.StatusNotFound {
		t.Errorf("answer on a surface that no call waited on = %d %v, want 404", status, reply)
	}
	const answer = `{"text": "Send", "action": {"name": "send", "context": {"to": "kim@example.com"}}, "data": {"body": "Hi"}}`
	if status, reply := s.answerOn(turn.ID, "mail", answer); status != http.StatusAccepted || reply["surface"] != "mail" || reply["request"] != "1" {
		t.Fatalf("answer = %d %v, want 202 for request 1", status, reply)
	}
	// The answer wakes the sandbox and reaches the runner, and the first
	// answer stands.
	if request, said := runner.heard(); request != "1" || !sameJSON(t, said, answer) {
		t.Errorf("runner got %s for request %q", said, request)
	}
	if status, reply := s.answerOn(turn.ID, "mail", `{"text": "No"}`); status != http.StatusConflict || reply["code"] != "surface_answered" {
		t.Errorf("second answer = %d %v, want 409 surface_answered", status, reply)
	}
	if surfaces := s.turn(turn.ID).Surfaces; len(surfaces) != 0 {
		t.Errorf("surfaces that wait after the answer = %v, want none", surfaces)
	}
	runner.report(answeredOn("mail", "1", map[string]any{
		"text": "Send", "action": map[string]any{"name": "send", "context": map[string]string{"to": "kim@example.com"}},
		"data": map[string]string{"body": "Hi"},
	}))
	runner.report(finished("end_turn", nil))

	events := watching()
	expected := []string{"turn.started", "surface.update", "surface.waiting", "surface.answered", "turn.completed"}
	if !slices.Equal(types(events), expected) {
		t.Fatalf("event types = %v, want %v", types(events), expected)
	}
	// The record draws the surface as the person left it, with the answer
	// after it.
	record := s.turn(turn.ID)
	kept := items(t, record)
	if len(kept) != 2 || kept[0]["type"] != "surface" || kept[0]["id"] != "mail" || kept[0]["asked"] != true ||
		len(kept[0]["messages"].([]any)) != 2 || kept[1]["type"] != "answer" || kept[1]["surface"] != "mail" ||
		kept[1]["text"] != "Send" || record.Surfaces != nil {
		t.Errorf("turn items = %v, surfaces = %v", kept, record.Surfaces)
	}
}

// A call that waits on a surface ends without an answer when the turn is
// stopped, and its surface waits no more.
func TestASurfaceThatWaitsIsCancelledWithItsTurn(t *testing.T) {
	t.Parallel()
	aviary := install(t)
	s := aviary.supervisor()
	turn := s.send(s.session(), "write to Kim")
	runner := aviary.given(turn.ID)
	runner.report(started("harness-session"))
	runner.report(drew("mail", map[string]any{"version": "1.0", "createSurface": map[string]any{"surfaceId": "mail"}}))
	runner.report(waitsOn("mail", "1"))
	runner.report(message{"surface.cancelled", map[string]string{"id": "mail", "request": "1"}})
	if surfaces := s.turn(turn.ID).Surfaces; len(surfaces) != 0 {
		t.Errorf("surfaces that wait after the call was cancelled = %v, want none", surfaces)
	}
	if status, reply := s.answerOn(turn.ID, "mail", `{"text": "Send"}`); status != http.StatusConflict || reply["code"] != "surface_answered" {
		t.Errorf("answer after the call was cancelled = %d %v, want 409 surface_answered", status, reply)
	}
	runner.report(finished("cancelled", nil))
	if status, reply := s.answerOn(turn.ID, "mail", `{"text": "Send"}`); status != http.StatusConflict || reply["code"] != "turn_ended" {
		t.Errorf("answer after the turn = %d %v, want 409 turn_ended", status, reply)
	}
}

// A message may carry what a person did on a surface of one of the session's
// ended turns: the turn keeps the action, and its runner gets it.
func TestAMessageCarriesTheActionOfASurface(t *testing.T) {
	t.Parallel()
	aviary := install(t)
	s := aviary.supervisor()
	session := s.session()
	first := s.send(session, "how do the trials do?")
	s.run(first.ID, "Here is a chart.")

	other := s.session()
	elsewhere := s.send(other, "hello")
	for _, action := range []string{
		`{"turn": "` + first.ID + `", "surface": "churn"}`,
		`{"turn": "` + first.ID + `", "name": "win_back"}`,
		`{"turn": "` + first.ID + `", "surface": "churn", "name": "win_back", "context": "trial"}`,
		`{"turn": "` + elsewhere.ID + `", "surface": "churn", "name": "win_back"}`,
		`{"turn": "0193a8b0-0000-7000-8000-000000000001", "surface": "churn", "name": "win_back"}`,
	} {
		var reply map[string]any
		if status, _ := s.request("POST", "/v1/sessions/"+session+"/messages", `{"text": "Win them back", "action": `+action+`}`, &reply); status != http.StatusBadRequest {
			t.Errorf("message with the action %s = %d %v, want 400", action, status, reply)
		}
	}

	action := `{"turn": "` + first.ID + `", "surface": "churn", "name": "win_back", "context": {"segment": "trial"}}`
	var accepted turn
	if status, _ := s.request("POST", "/v1/sessions/"+session+"/messages", `{"text": "Win them back", "action": `+action+`}`, &accepted); status != http.StatusAccepted {
		t.Fatalf("message with an action: status %d, want 202", status)
	}
	if !sameJSON(t, string(accepted.Action), action) || !sameJSON(t, string(s.turn(accepted.ID).Action), action) {
		t.Errorf("turn with an action = %s, want %s", accepted.Action, action)
	}
	if runner := aviary.given(accepted.ID); !sameJSON(t, string(runner.Action), action) {
		t.Errorf("runner got the action %s, want %s", runner.Action, action)
	}
}

// The runner gives every harness an MCP server named aviary, so a project's
// server cannot have that name.
func TestAnMcpServerCannotBeNamedAfterTheRunners(t *testing.T) {
	t.Parallel()
	aviary := install(t)
	s := aviary.supervisor()
	var reply map[string]any
	status, _ := s.request("POST", "/v1/projects/"+s.project()+"/mcp-servers",
		`{"slug": "aviary", "name": "Aviary", "transport": "http", "url": "https://mcp.example.com/mcp"}`, &reply)
	if status != http.StatusBadRequest {
		t.Errorf("MCP server named aviary = %d %v, want 400", status, reply)
	}
}
