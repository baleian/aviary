package app

import (
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/coder/websocket"
	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/auth"
	"aviary/supervisor/internal/auth/authtest"
	"aviary/supervisor/internal/sandbox/runnertest"
	"aviary/supervisor/internal/store/storetest"
)

// Both Supervisors admit through their own connection pools. Keep the head
// of each session running so dispatch cannot make room during the test.
func TestQueueSharedAcrossSupervisors(t *testing.T) {
	t.Parallel()
	const capacity = 500
	i, issuer := signingIn(t)
	i.config.MaxQueuedTurns, i.config.MaxQueuedTurnsPerSender = capacity, capacity
	actors := authtest.New(t)
	i.config.SandboxAPI, i.config.MaxAgentDepth = sandboxURL, 2
	i.tokens = auth.NewSandboxes(actors.URL, actors.Keys, sandboxURL, actors.Client())
	second := *i
	second.store = storetest.Open(t, i.database)
	a, b := i.supervisor(), second.supervisor()
	token := func(subject string) string {
		return issuer.TokenWith(t, map[string]any{"sub": subject, "groups": []string{"aviary-admins"}})
	}
	alice := token("alice")
	var provider v1.Provider
	var agent v1.Agent
	a.requestAs(alice, "POST", "/v1/providers", `{"name":"models","url":"https://models.example.com/v1"}`, &provider)
	a.requestAs(alice, "POST", "/v1/agents", `{"name":"worker","harness":"opencode","model":"a-model","provider":"`+provider.ID+`"}`, &agent)
	clients := []*a2aclient.Client{
		a.remoteAs(agent.ID, alice),
		b.remoteVia(agent.ID, a2a.TransportProtocolJSONRPC, bearing{token("alice"), httpClient.Transport}),
	}
	var heads [8]*a2a.Task
	for j := range heads {
		heads[j] = tell(t, clients[j%2], saying("", "hold"))
		i.service.TurnWith(t, string(heads[j].ID)).Tell("started", started)
	}
	first := i.service.TurnWith(t, string(heads[0].ID))
	first.Tell("approval.requested", asks)
	eventually(t, "approval requested", func() bool {
		return task(t, clients[0], heads[0].ID).Status.State == a2a.TaskStateInputRequired
	})

	refuse := func(c *a2aclient.Client, code string) {
		t.Helper()
		_, err := c.SendMessage(t.Context(), &a2a.SendMessageRequest{
			Message: saying("", "another session"), Config: &a2a.SendMessageConfig{ReturnImmediately: true},
		})
		if !errors.Is(err, a2a.ErrServerError) || codeOf(err) != code {
			t.Fatalf("send: %v, want %s", err, code)
		}
	}
	// Each sender can queue behind a running turn in their own session.
	others := []string{"bob", "cal", "dan", "eve"}
	var sessions []string
	for _, user := range others {
		head := tell(t, a.remoteAs(agent.ID, token(user)), saying("", "hold"))
		i.service.TurnWith(t, string(head.ID)).Tell("started", started)
		sessions = append(sessions, head.ContextID)
	}
	for j := range capacity - 8 {
		tell(t, clients[j%2], saying(heads[j%len(heads)].ContextID, "wait"))
	}
	for _, c := range clients {
		refuse(c, "sender_queue_full")
		// A stream must surface the same refusal before its first Task.
		var failure error
		for event, err := range c.SendStreamingMessage(t.Context(), &a2a.SendMessageRequest{
			Message: saying(heads[0].ContextID, "wait"),
		}) {
			if event != nil {
				t.Fatalf("event on refused stream: %v", event)
			}
			failure = err
		}
		if !errors.Is(failure, a2a.ErrServerError) || codeOf(failure) != "sender_queue_full" {
			t.Fatalf("stream: %v", failure)
		}
	}
	// An agent calling on Alice's behalf cannot use the remaining places.
	actor := actors.Token(t, "actor/"+atespace+"/"+first.Sandbox, sandboxURL)
	refuse(b.sandboxRemote(agent.ID, actor), "sender_queue_full")

	// Other owners can still use the reserved places.
	var last *a2a.Task
	for j, user := range others {
		s := []*supervisor{a, b}[j%2]
		remote := s.remoteAs(agent.ID, token(user))
		for range 2 {
			last = tell(t, remote, saying(sessions[j], "next"))
		}
	}
	for _, c := range clients {
		refuse(c, "queue_full")
	}

	// Answers and cancellations still get through a full queue.
	tell(t, clients[1], answering(t, heads[0], "1", "once"))
	if id, option := first.Answered(t); id != "1" || option != "once" {
		t.Fatalf("answer: %s, %s", id, option)
	}
	if x, err := clients[0].CancelTask(t.Context(), &a2a.CancelTaskRequest{ID: last.ID}); err != nil || x.Status.State != a2a.TaskStateCanceled {
		t.Fatalf("cancel queued task: %+v, %v", x, err)
	}
	refuse(clients[1], "sender_queue_full")
	tell(t, a.remoteAs(agent.ID, token("eve")), saying(last.ContextID, "again"))

	response, err := httpClient.Get(a.metrics + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		`aviary_messages_refused_total{reason="queue_full"} 1`,
		`aviary_messages_refused_total{reason="sender_queue_full"} 2`,
	} {
		if !strings.Contains(string(body), line+"\n") {
			t.Errorf("first Supervisor metrics lack %s", line)
		}
	}
}

// A turn that waits is told why, and its sender which of their sessions are
// at work, and with what.
func TestWhatAQueuedTurnWaitsFor(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	i.config.MaxActiveSessionsPerSender, i.config.Idle = 2, time.Hour
	i.service.Room(4)
	s := i.supervisor()
	token := func(subject string) string {
		return issuer.TokenWith(t, map[string]any{"sub": subject, "groups": []string{"aviary-admins"}})
	}
	alice, bob := token("alice"), token("bob")
	agent, _ := s.delegationAgents(alice)
	begin := func(who, context, text string) (*a2a.Task, *runnertest.Turn) {
		t.Helper()
		sent := tell(t, s.remoteAs(agent, who), saying(context, text))
		given := i.service.TurnWith(t, string(sent.ID))
		given.Tell("started", started)
		return sent, given
	}
	why := func(who string, task *a2a.Task) (got v1.Queued) {
		t.Helper()
		if status, _ := s.requestAs(who, "GET", "/v1/sessions/"+task.ContextID+"/turns/"+string(task.ID)+"/queue", "", &got); status != http.StatusOK {
			t.Fatal("status", status)
		}
		return got
	}
	first, running := begin(alice, "", "keep working")
	shelled, given := begin(alice, "", "leave me files")
	given.Tell("finished", finished)
	eventually(t, "the turn ends", func() bool {
		return task(t, s.remoteAs(agent, alice), shelled.ID).Status.State == a2a.TaskStateCompleted
	})
	terminal, answer, err := websocket.Dial(t.Context(), s.api+"/v1/sessions/"+shelled.ContextID+"/exec?command=cat&stdin=true", &websocket.DialOptions{
		Subprotocols: []string{execProtocol}, HTTPHeader: http.Header{"Authorization": {"Bearer " + alice}},
	})
	if err != nil {
		t.Fatal(answer, err)
	}
	defer terminal.CloseNow()

	// Two places are free, but not for a third session of hers.
	third := tell(t, s.remoteAs(agent, alice), saying("", "one more"))
	atWork := []v1.ActiveSession{
		{ID: first.ContextID, AgentID: agent, Space: "default", Title: "keep working", At: []string{v1.AtTurn}},
		{ID: shelled.ContextID, AgentID: agent, Space: "default", Title: "leave me files", At: []string{v1.AtWorkspace}},
	}
	if got := why(alice, third); got.WaitsFor != v1.WaitsForSender || got.Limit != 2 || !reflect.DeepEqual(got.Sessions, atWork) {
		t.Fatalf("her third session: %+v", got)
	}
	if got := why(bob, third); got.WaitsFor != v1.WaitsForSender || got.Limit != 2 || got.Sessions != nil {
		t.Fatalf("what someone else is told: %+v", got)
	}
	if status, _ := s.requestAs(alice, "GET", "/v1/sessions/"+third.ContextID+"/turns/"+string(first.ID)+"/queue", "", nil); status != http.StatusNotFound {
		t.Fatal("a turn of another session", status)
	}
	next := tell(t, s.remoteAs(agent, alice), saying(first.ContextID, "and then"))
	if got := why(alice, next); got.WaitsFor != v1.WaitsForTurn || got.Sessions != nil {
		t.Fatalf("behind a turn of its session: %+v", got)
	}
	begin(bob, "", "work")
	_, last := begin(token("cal"), "", "work")
	full := tell(t, s.remoteAs(agent, token("dan")), saying("", "work"))
	if got := why(token("dan"), full); got.WaitsFor != v1.WaitsForWorker || got.Limit != 0 {
		t.Fatalf("with all workers full: %+v", got)
	}
	last.Tell("finished", finished)
	i.service.TurnWith(t, string(full.ID)).Tell("started", started)
	if got := why(token("dan"), full); !reflect.DeepEqual(got, v1.Queued{}) {
		t.Fatalf("once it runs: %+v", got)
	}

	// The place that the terminal gives back is hers.
	if err := terminal.Close(websocket.StatusNormalClosure, ""); err != nil {
		t.Fatal(err)
	}
	i.service.TurnWith(t, string(third.ID)).Tell("started", started)
	var refusal v1.Error
	if status, _ := s.requestAs(alice, "GET", "/v1/sessions/"+shelled.ContextID+"/workspace", "", &refusal); status != http.StatusServiceUnavailable || refusal.Code != "sender_worker_full" {
		t.Fatalf("the files of a third session: status %d, %+v", status, refusal)
	}
	running.Tell("finished", finished)
	i.service.TurnWith(t, string(next.ID)).Tell("started", started)
}

func TestSubmissionAcrossSupervisors(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	token := func(subject string) string {
		return issuer.TokenWith(t, map[string]any{"sub": subject, "groups": []string{"aviary-admins"}})
	}
	second := *i
	second.store = storetest.Open(t, i.database)
	a, b := i.supervisor(), second.supervisor()
	alice := token("alice")
	var provider v1.Provider
	var agent v1.Agent
	a.requestAs(alice, "POST", "/v1/providers", `{"name":"models","url":"https://models.example.com/v1"}`, &provider)
	a.requestAs(alice, "POST", "/v1/agents", `{"name":"worker","harness":"opencode","model":"a-model","provider":"`+provider.ID+`"}`, &agent)
	clients := []*a2aclient.Client{a.remoteAs(agent.ID, alice), b.remoteVia(agent.ID, a2a.TransportProtocolJSONRPC, bearing{token("alice"), httpClient.Transport})}
	var session string
	for range 2 {
		type response struct {
			result a2a.SendMessageResult
			err    error
		}
		responses := make(chan response, len(clients))
		start := make(chan struct{})
		for _, client := range clients {
			go func() {
				msg := saying(session, "hello")
				msg.ID = "same"
				<-start
				result, err := client.SendMessage(t.Context(), &a2a.SendMessageRequest{Message: msg, Config: &a2a.SendMessageConfig{ReturnImmediately: true}})
				responses <- response{result, err}
			}()
		}
		close(start)
		var first *a2a.Task
		for range clients {
			sent := <-responses
			task, ok := sent.result.(*a2a.Task)
			if sent.err != nil || !ok {
				t.Fatal(sent.err, sent.result)
			}
			if first != nil && (task.ID != first.ID || task.ContextID != first.ContextID) {
				t.Fatal(task, first)
			}
			first = task
		}
		if session == "" {
			session = first.ContextID
		} else if first.ContextID != session {
			t.Fatal(first)
		}
		runner := i.service.TurnWith(t, string(first.ID))
		runner.Tell("started", started)
		runner.Tell("finished", finished)
		eventually(t, "one completion", func() bool { return task(t, clients[0], first.ID).Status.State == a2a.TaskStateCompleted })
	}
	turns, err := i.store.Turns(t.Context(), uuid.MustParse(session), 100, 10)
	if err != nil || len(turns) != 2 {
		t.Fatal(turns, err)
	}
	other := saying(session, "changed")
	other.ID = "same"
	for _, client := range clients {
		_, err := client.SendMessage(t.Context(), &a2a.SendMessageRequest{Message: other, Config: &a2a.SendMessageConfig{ReturnImmediately: true}})
		if !errors.Is(err, a2a.ErrInvalidParams) || codeOf(err) != "message_id_conflict" {
			t.Fatal(err)
		}
	}
	bob := token("bob")
	if _, err := b.sendAs(bob, agent.ID, other); !errors.Is(err, a2a.ErrUnauthorized) {
		t.Fatal("another administrator reused the message ID in Alice's session", err)
	}
	otherSession := saying("", "changed")
	otherSession.ID = "same"
	if task := tell(t, b.remoteAs(agent.ID, bob), otherSession); task.ContextID == session {
		t.Fatal(task)
	}
	revoked := issuer.TokenWith(t, map[string]any{"sub": "alice"})
	other.Parts = []*a2a.Part{a2a.NewTextPart("hello")}
	if _, err := a.sendAs(revoked, agent.ID, other); err == nil {
		t.Fatal("accepted after revocation")
	}
}
