package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aext/structuredinput"
	"github.com/google/uuid"

	"aviary/supervisor/internal/api"
	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/sandbox"
)

// waiting returns the IDs of the pending approval requests of the turn.
func (s *supervisor) waiting(turn string) []string {
	s.t.Helper()
	ids := []string{}
	for _, encoded := range s.turn(turn).Approvals {
		var request struct{ ID string }
		if err := json.Unmarshal(encoded, &request); err != nil {
			s.t.Fatal(err)
		}
		ids = append(ids, request.ID)
	}
	return ids
}

// choose answers the turn's approval request with the option, as the web UI
// does: with a structured input that names the request. It returns the turn
// as the agent then tells it, or the code of the API's error for the
// refusal, with the error.
func (s *supervisor) choose(id, request, option string) (turn, string, error) {
	s.t.Helper()
	part, err := structuredinput.NewResponsePart(request, map[string]any{"option": option})
	if err != nil {
		s.t.Fatal(err)
	}
	message := a2a.NewMessage(a2a.MessageRoleUser, part)
	message.TaskID = a2a.TaskID(id)
	return s.tells(s.agentWith(id), message)
}

// approve answers an approval request and returns the response status and
// body.
func (s *supervisor) approve(turn, request, body string) (int, map[string]string) {
	s.t.Helper()
	var reply map[string]string
	status, _ := s.request("POST", "/v1/turns/"+turn+"/approvals/"+request, body, &reply)
	return status, reply
}

// When a turn has waited for a person for the idle time, its sandbox sleeps
// like an idle session's, and an answer wakes it. The time that the turn
// waited does not count toward its limit.
func TestATurnThatWaitsSleeps(t *testing.T) {
	t.Parallel()
	aviary := install(t, func(config *driver.Config) {
		config.Idle = 300 * time.Millisecond
		config.MaxTurn = time.Second
		// Sandboxes are looked at only every few sweeps.
		config.Sweep = 20 * time.Millisecond
	})
	aviary.service.KeepProcesses()
	s := aviary.supervisor()
	turn := s.send(s.session(`{"harness": "opencode"}`), "hello")
	runner := aviary.given(turn.ID)
	runner.report(started("harness-session"))
	runner.report(asks("1", "rm -r build"))
	eventually(t, patience, "the sandbox of the turn that waits does not sleep", func() bool {
		return aviary.service.State(runner.Sandbox) == sandbox.Asleep
	})
	time.Sleep(1500 * time.Millisecond)
	if record := s.turn(turn.ID); record.EndedAt != nil || aviary.service.State(runner.Sandbox) != sandbox.Asleep {
		t.Fatalf("turn that waited for longer than it may run = %+v, sandbox %s; want it to wait on, asleep",
			record, aviary.service.State(runner.Sandbox))
	}

	if _, _, err := s.choose(turn.ID, "1", "once"); err != nil {
		t.Fatalf("the answer to the request: %v", err)
	}
	if id, option := runner.answer(); id != "1" || option != "once" {
		t.Errorf("runner got option %q for request %q", option, id)
	}
	runner.report(answered("1", "selected", "once"))
	runner.report(finished("end_turn", nil))
	if record := s.turn(turn.ID); record.State != "completed" {
		t.Errorf("turn = %+v, want it completed", record)
	}
}

// An approval request can be answered through any Supervisor.
func TestApproval(t *testing.T) {
	t.Parallel()
	aviary := install(t)
	following := aviary.supervisor()
	session := following.session(`{"harness": "opencode"}`)
	accepted := following.send(session, "hello")
	runner := aviary.given(accepted.ID)
	// Started after the dispatch, so that the other Supervisor follows the
	// turn.
	asked := aviary.supervisor()
	runner.report(started("harness-session"))
	if waiting := asked.waiting(accepted.ID); len(waiting) != 0 {
		t.Errorf("pending approvals = %v, want none", waiting)
	}

	runner.report(asks("1", "rm -r build"))
	runner.report(asks("2", "git push"))
	if waiting := asked.waiting(accepted.ID); !slices.Equal(waiting, []string{"1", "2"}) {
		t.Errorf("pending approvals = %v, want [1 2]", waiting)
	}

	// The answer reaches the runner through the Supervisor that follows the
	// turn.
	if told, _, err := asked.choose(accepted.ID, "2", "once"); err != nil || len(told.Approvals) != 1 {
		t.Errorf("the answer to the second request = %+v, %v; want the turn with the first still waiting", told, err)
	}
	if id, option := runner.answer(); id != "2" || option != "once" {
		t.Errorf("runner got option %q for request %q", option, id)
	}
	// The request is no longer pending, and a second answer to it is not
	// taken.
	if waiting := following.waiting(accepted.ID); !slices.Equal(waiting, []string{"1"}) {
		t.Errorf("pending approvals after an answer = %v, want [1]", waiting)
	}
	if told, _, err := following.choose(accepted.ID, "2", "never"); err != nil || len(told.Approvals) != 1 {
		t.Errorf("a second answer = %+v, %v; want the turn as it waited", told, err)
	}
	runner.report(answered("2", "selected", "once"))

	// The harness cancels the other request, as when the turn is stopped.
	// The turn then waits for no answer.
	runner.report(answered("1", "cancelled", ""))
	if _, code, err := asked.choose(accepted.ID, "1", "once"); !errors.Is(err, a2a.ErrUnsupportedOperation) || code != "" {
		t.Errorf("answer to a cancelled request: %v with the code %q, want it refused", err, code)
	}
	runner.report(finished("end_turn", nil))

	events := asked.follow(accepted.ID)
	expected := []string{
		"turn.started", "approval.requested", "approval.requested", "approval.resolved", "approval.resolved", "turn.completed",
	}
	if !slices.Equal(types(events), expected) {
		t.Fatalf("event types = %v, want %v", types(events), expected)
	}
	of := func(kind string) []event {
		var of []event
		for _, event := range events {
			if event.Type == kind {
				of = append(of, event)
			}
		}
		return of
	}
	var request struct {
		ID       string
		ToolCall struct{ ID, Title string } `json:"tool_call"`
		Options  []struct{ ID, Kind, Name string }
	}
	first := of("approval.requested")[0].Data
	if err := json.Unmarshal([]byte(first), &request); err != nil || request.ID != "1" ||
		request.ToolCall.ID != "call-1" || request.ToolCall.Title != "rm -r build" ||
		len(request.Options) != 2 || request.Options[0].ID != "once" || request.Options[0].Kind != "allow_once" || request.Options[0].Name != "Once" {
		t.Errorf("unexpected approval.requested data %s: %v", first, err)
	}
	var resolved map[string]string
	selected := of("approval.resolved")[0].Data
	// Without an identity provider, the answer has no answered_by.
	if err := json.Unmarshal([]byte(selected), &resolved); err != nil || len(resolved) != 3 ||
		resolved["id"] != "2" || resolved["outcome"] != "selected" || resolved["option_id"] != "once" {
		t.Errorf("unexpected approval.resolved data %s: %v", selected, err)
	}

	// The record keeps each request with its outcome, and an ended turn has
	// no pending requests.
	record := asked.turn(accepted.ID)
	kept := items(t, record)
	if len(kept) != 2 || kept[0]["type"] != "approval" || kept[0]["id"] != "1" || kept[0]["outcome"] != "cancelled" ||
		kept[1]["id"] != "2" || kept[1]["outcome"] != "selected" || kept[1]["option_id"] != "once" || record.Approvals != nil {
		t.Errorf("turn items = %v, approvals = %s", kept, record.Approvals)
	}
}

func TestApprovalRefusals(t *testing.T) {
	t.Parallel()
	aviary := install(t)
	s := aviary.supervisor()
	session := s.session()
	accepted := s.send(session, "hello")
	runner := aviary.given(accepted.ID)
	runner.report(started("harness-session"))
	runner.report(asks("1", "rm -r build"))

	for name, test := range map[string]struct {
		turn, request, body string
		status              int
		code                string
	}{
		"unknown option":  {accepted.ID, "1", `{"option_id": "always"}`, http.StatusBadRequest, "invalid_request"},
		"no option":       {accepted.ID, "1", `{}`, http.StatusBadRequest, "invalid_request"},
		"unknown field":   {accepted.ID, "1", `{"option_id": "once", "id": "2"}`, http.StatusBadRequest, "invalid_request"},
		"no body":         {accepted.ID, "1", ``, http.StatusBadRequest, "invalid_request"},
		"unknown request": {accepted.ID, "2", `{"option_id": "once"}`, http.StatusNotFound, "not_found"},
		"unknown turn":    {"01a1e000-0000-7000-8000-000000000000", "1", `{"option_id": "once"}`, http.StatusNotFound, "not_found"},
		"invalid turn ID": {"turn", "1", `{"option_id": "once"}`, http.StatusNotFound, "not_found"},
	} {
		if status, reply := s.approve(test.turn, test.request, test.body); status != test.status || reply["code"] != test.code {
			t.Errorf("%s: got %d %v, want %d %s", name, status, reply, test.status, test.code)
		}
	}
	// None of them was accepted.
	if waiting := s.waiting(accepted.ID); !slices.Equal(waiting, []string{"1"}) {
		t.Errorf("pending approvals = %v, want [1]", waiting)
	}

	// An ended turn takes no answers.
	runner.lose()
	s.follow(accepted.ID)
	if status, reply := s.approve(accepted.ID, "1", `{"option_id": "once"}`); status != http.StatusConflict || reply["code"] != "turn_ended" {
		t.Errorf("answer after the turn ended = %d %v, want 409 turn_ended", status, reply)
	}
	if waiting := s.waiting(accepted.ID); len(waiting) != 0 {
		t.Errorf("pending approvals of an ended turn = %v, want none", waiting)
	}
}

// If the announcement of an answer is lost, the Supervisor that follows the
// turn finds the answer when it sweeps.
func TestApprovalWithoutAnnouncement(t *testing.T) {
	t.Parallel()
	aviary := install(t, func(config *driver.Config) { config.Sweep = 100 * time.Millisecond })
	s := aviary.supervisor()
	accepted := s.send(s.session(), "hello")
	runner := aviary.given(accepted.ID)
	runner.report(started("harness-session"))
	runner.report(asks("1", "rm -r build"))
	// Record the answer as the API does, without announcing it.
	answered, err := aviary.records.AnswerApproval(context.Background(), uuid.MustParse(accepted.ID), "1", "never", uuid.Nil)
	if err != nil || !answered {
		t.Fatalf("AnswerApproval = %t, %v", answered, err)
	}
	if id, option := runner.answer(); id != "1" || option != "never" {
		t.Errorf(`runner got option %q for request %q, want "never" for "1"`, option, id)
	}
	// The answer is delivered again on every sweep until the runner reports
	// it resolved.
	if id, option := runner.answer(); id != "1" || option != "never" {
		t.Errorf(`redelivered option %q for request %q, want "never" for "1"`, option, id)
	}
}

// The approval.resolved event and the turn's record name the user who
// answered.
func TestApprovalIsAnsweredBySomeone(t *testing.T) {
	t.Parallel()
	aviary := install(t)
	aviary.callers = api.Callers{
		Provider: tokens{
			"an-administrator": {Subject: "1", Groups: []string{"platform"}},
			"token-of-alice":   {Subject: "2", Username: "alice@example.com"},
			"token-of-carol":   {Subject: "3", Username: "carol@example.com"},
		},
		Admins: []string{"platform"},
	}
	s := aviary.supervisor()
	s.token = "an-administrator"
	project := s.project()
	agent := s.agent(project, `{"harness": "opencode"}`)
	s.create("/v1/projects/"+project+"/members", `{"user": "alice@example.com", "role": "user"}`)
	s.create("/v1/projects/"+project+"/members", `{"user": "carol@example.com", "role": "owner"}`)

	s.token = "token-of-carol"
	var carol me
	s.request(http.MethodGet, "/v1/me", "", &carol)
	s.token = "token-of-alice"
	accepted := s.send(s.create("/v1/agents/"+agent+"/sessions", ""), "hello")
	runner := aviary.given(accepted.ID)
	runner.report(started("harness-session"))
	runner.report(asks("1", "rm -r build"))
	runner.report(asks("2", "git push"))

	// Carol, an owner, answers both requests. The harness resolves the first
	// with Carol's answer and cancels the second, which then has no
	// answered_by.
	s.token = "token-of-carol"
	for _, request := range []string{"1", "2"} {
		if _, _, err := s.choose(accepted.ID, request, "once"); err != nil {
			t.Fatalf("the answer to request %s: %v", request, err)
		}
		runner.answer()
	}
	runner.report(answered("1", "selected", "once"))
	runner.report(answered("2", "cancelled", ""))
	runner.report(finished("end_turn", nil))

	var resolved []map[string]string
	for _, event := range s.follow(accepted.ID) {
		if event.Type == "approval.resolved" {
			var data map[string]string
			if err := json.Unmarshal([]byte(event.Data), &data); err != nil {
				t.Fatal(err)
			}
			resolved = append(resolved, data)
		}
	}
	if len(resolved) != 2 || resolved[0]["id"] != "1" || resolved[0]["outcome"] != "selected" || resolved[0]["option_id"] != "once" ||
		resolved[0]["answered_by"] != carol.ID || carol.ID == "" {
		t.Errorf("answers by user %s: approval.resolved events = %v", carol.ID, resolved)
	}
	if by, told := resolved[len(resolved)-1]["answered_by"]; told {
		t.Errorf("cancelled request has answered_by %v", by)
	}
	kept := items(t, s.turn(accepted.ID))
	if len(kept) != 2 || kept[0]["id"] != "1" || kept[0]["answered_by"] != carol.ID || kept[1]["answered_by"] != nil {
		t.Errorf("turn items = %v", kept)
	}
}
