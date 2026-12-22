package app

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/auth"
	"aviary/supervisor/internal/auth/authtest"
	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

func checkDelegation(t *testing.T, s *supervisor, task, parent, root *a2a.Task) store.Turn {
	t.Helper()
	id := func(task *a2a.Task) uuid.UUID {
		if task == nil {
			return uuid.Nil
		}
		return uuid.MustParse(string(task.ID))
	}
	turn, err := s.store.Turn(t.Context(), id(task))
	want := store.Delegation{Parent: id(parent), Root: id(root)}
	if err != nil || turn.Delegation != want {
		t.Fatalf("task %s: delegation %+v, want %+v: %v", task.ID, turn.Delegation, want, err)
	}
	return turn
}

func TestDelegationAcrossContexts(t *testing.T) {
	t.Parallel()
	actors := authtest.New(t)
	i := install(t, func(c *driver.Config) { c.SandboxAPI, c.MaxAgentDepth = sandboxURL, 2 })
	i.tokens = auth.NewSandboxes(actors.URL, actors.Keys, sandboxURL, actors.Client())
	s := i.supervisor()
	a, b := s.agent(), s.agent()
	direct := s.remote(a, a2a.TransportProtocolHTTPJSON)
	message := saying("", "start")
	message.Metadata = map[string]any{"parent_turn_id": uuid.NewString(), "root_turn_id": uuid.NewString()}
	first := tell(t, direct, message)
	checkDelegation(t, s, first, nil, nil)
	parent := s.service.TurnWith(t, string(first.ID))
	parent.Tell("started", started)
	token := actors.Token(t, "actor/"+atespace+"/"+parent.Sandbox, sandboxURL)
	child := tell(t, s.sandboxRemote(b, token), saying("", "open a new session"))
	checkDelegation(t, s, child, first, first)
	parent.Tell("finished", finished)
	eventually(t, "parent completes", func() bool { return task(t, direct, first.ID).Status.State == a2a.TaskStateCompleted })

	// Call back into the original session after the parent has ended.
	runner := s.service.TurnWith(t, string(child.ID))
	runner.Tell("started", started)
	actor := actors.Token(t, "actor/"+atespace+"/"+runner.Sandbox, sandboxURL)
	remote := s.remoteVia(a, a2a.TransportProtocolJSONRPC, fromSandbox{actor, httpClient.Transport})
	sent := saying(first.ContextID, "follow up")
	next := tell(t, remote, sent)
	checkDelegation(t, s, next, child, first)
	runner.Tell("finished", finished)

	// A new send from the same session has a new root. Retrying the
	// earlier send must still find the original task and its original root.
	independent := tell(t, s.remote(b, a2a.TransportProtocolHTTPJSON), saying(child.ContextID, "another request"))
	later := s.service.TurnWith(t, string(independent.ID))
	later.Tell("started", started)
	checkDelegation(t, s, independent, nil, nil)
	if retry := tell(t, remote, sent); retry.ID != next.ID {
		t.Fatal("duplicate delegated turn", retry.ID)
	}
	checkDelegation(t, s, next, child, first)
	other := tell(t, remote, saying(first.ContextID, "new follow up"))
	checkDelegation(t, s, other, independent, independent)
	later.Tell("finished", finished)
}

func TestDelegationLimitAndRetry(t *testing.T) {
	t.Parallel()
	actors := authtest.New(t)
	i := install(t, func(c *driver.Config) { c.SandboxAPI, c.MaxAgentDepth = sandboxURL, 2 })
	i.tokens = auth.NewSandboxes(actors.URL, actors.Keys, sandboxURL, actors.Client())
	s := i.supervisor()
	a, b := s.agent(), s.agent()
	first := tell(t, s.remote(a, a2a.TransportProtocolHTTPJSON), saying("", "start"))
	parent := i.service.TurnWith(t, string(first.ID))
	parent.Tell("started", started)
	token := actors.Token(t, "actor/"+atespace+"/"+parent.Sandbox, sandboxURL)
	client := s.sandboxRemote(b, token)
	message := saying("", "first")
	child := tell(t, client, message)
	for range 6 {
		tell(t, client, saying(child.ContextID, "more"))
	}
	for _, binding := range []a2a.TransportProtocol{a2a.TransportProtocolHTTPJSON, a2a.TransportProtocolJSONRPC} {
		remote := s.remoteVia(b, binding, fromSandbox{token, httpClient.Transport})
		if retry := tell(t, remote, message); retry.ID != child.ID {
			t.Fatal("duplicate", retry.ID)
		}
		_, err := remote.SendMessage(t.Context(), &a2a.SendMessageRequest{Message: saying(child.ContextID, "overflow"), Config: &a2a.SendMessageConfig{ReturnImmediately: true}})
		if !errors.Is(err, a2a.ErrServerError) || codeOf(err) != "delegation_limit" {
			t.Fatal("expected refusal", err)
		}
	}
	parent.Tell("finished", finished)
}

func TestDelegationWorkerLimitsAndAttribution(t *testing.T) {
	i, issuer := signingIn(t)
	i.service.Room(2)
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
	a.requestAs(alice, "POST", "/v1/providers", `{"name":"models","url":"https://models.example.com/v1"}`, &provider)
	agent := func(name string) string {
		var agent v1.Agent
		a.requestAs(alice, "POST", "/v1/agents", `{"name":"`+name+`","harness":"opencode","model":"a-model","provider":"`+provider.ID+`"}`, &agent)
		return agent.ID
	}
	parent, child := agent("parent"), agent("child")
	head := tell(t, a.remoteAs(parent, alice), saying("", "delegate"))
	running := i.service.Turn(t)
	if running.ID != string(head.ID) {
		t.Fatal("unexpected parent", running.ID)
	}
	running.Tell("started", started)
	actor := actors.Token(t, "actor/"+atespace+"/"+running.Sandbox, sandboxURL)
	remote := b.sandboxRemote(child, actor)
	for _, binding := range []a2a.TransportProtocol{a2a.TransportProtocolHTTPJSON, a2a.TransportProtocolJSONRPC} {
		client := b.remoteVia(child, binding, fromSandbox{actor, httpClient.Transport})
		timed, cancel := context.WithTimeout(t.Context(), time.Second)
		result, err := client.SendMessage(timed, &a2a.SendMessageRequest{Message: saying("", "blocking")})
		cancel()
		pending, readErr := b.store.NextTurns(t.Context(), 10)
		if !errors.Is(err, a2a.ErrServerError) || codeOf(err) != "sender_worker_full" || result != nil || readErr != nil || len(pending) != 0 {
			t.Fatalf("blocking delegation: result %v, error %v, pending %+v, read %v", result, err, pending, readErr)
		}
	}
	response, err := httpClient.Get(b.metrics + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || !strings.Contains(string(body), `aviary_messages_refused_total{reason="sender_worker_full"} 2`) {
		t.Fatal("missing worker refusal metric", err)
	}

	// Asynchronous delegation keeps the original sender and cannot borrow
	// the other user's place. It runs when the parent returns its own.
	sent := saying("", "asynchronous")
	queued := tell(t, remote, sent)
	if accepted := checkDelegation(t, a, queued, head, head); accepted.ExecutionID != uuid.Nil || accepted.Sender.Subject != "alice" {
		t.Fatal("wrong queued child", accepted)
	}
	// Losing the initial response and changing the wait mode must not
	// turn an accepted message into a refusal or wait on the parent's worker.
	timed, cancel := context.WithTimeout(t.Context(), time.Second)
	result, retryErr := remote.SendMessage(timed, &a2a.SendMessageRequest{Message: sent})
	cancel()
	if result != nil || codeOf(retryErr) != "task_response_busy" || !strings.Contains(retryErr.Error(), string(queued.ID)) {
		t.Fatalf("accepted delegation: %v, %v", result, retryErr)
	}
	other := tell(t, b.remoteAs(child, token("bob")), saying("", "independent"))
	probe := i.service.Turn(t)
	if probe.ID != string(other.ID) {
		t.Fatal("reserved place went to", probe.ID)
	}
	probe.Tell("started", started)
	pending, err := a.store.NextTurns(t.Context(), 10)
	if err != nil || len(pending) != 1 || pending[0].TurnID.String() != string(queued.ID) || pending[0].Sender.Subject != "alice" {
		t.Fatalf("pending %+v, %v", pending, err)
	}
	running.Tell("finished", finished)
	next := i.service.Turn(t)
	if next.ID != string(queued.ID) {
		t.Fatal("expected queued child", next.ID)
	}

	// Bob can see the delegated request but cannot approve it for Alice.
	next.Tell("started", started)
	next.Tell("approval.requested", asks)
	reader := b.remoteAs(child, token("bob"))
	eventually(t, "the child asks for approval", func() bool {
		return task(t, reader, queued.ID).Status.State == a2a.TaskStateInputRequired
	})
	if _, err := b.sendAs(token("bob"), child, answering(t, queued, "1", "once")); !errors.Is(err, a2a.ErrUnauthorized) {
		t.Fatalf("approval by another administrator: %v", err)
	}
	tell(t, b.remoteAs(child, alice), answering(t, queued, "1", "once"))
	if id, option := next.Answered(t); id != "1" || option != "once" {
		t.Fatal(id, option)
	}
	next.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
	next.Tell("finished", finished)
	probe.Tell("finished", finished)
	owner := a.remoteAs(child, alice)
	eventually(t, "child completed", func() bool { return task(t, owner, queued.ID).Status.State == a2a.TaskStateCompleted })

	root := checkDelegation(t, a, head, nil, nil)
	completed := checkDelegation(t, b, queued, head, head)
	if completed.GeneratedBytes == 0 || completed.Sender != root.Sender {
		t.Fatal("wrong child execution", completed)
	}
	want := store.Generation{
		Executions: 2, Events: int64(root.RecordedSeq + completed.RecordedSeq),
		Bytes: root.GeneratedBytes + completed.GeneratedBytes,
	}
	if got, err := b.store.RootGeneration(t.Context(), root.ID); err != nil || got != want {
		t.Fatalf("generation = %+v, %v, want %+v", got, err, want)
	}

	// With a third place the same default call waits for its child and
	// returns the completed Task. The child has no exemption from the cap.
	i.service.Room(3)
	head = tell(t, a.remoteAs(parent, alice), saying("", "delegate again"))
	running = i.service.Turn(t)
	if running.ID != string(head.ID) {
		t.Fatal("unexpected second parent", running.ID)
	}
	running.Tell("started", started)
	remote = b.sandboxRemote(child, actors.Token(t, "actor/"+atespace+"/"+running.Sandbox, sandboxURL))
	done := make(chan error, 1)
	go func() {
		result, err := remote.SendMessage(t.Context(), &a2a.SendMessageRequest{Message: saying("", "blocking")})
		if got, ok := result.(*a2a.Task); err == nil && (!ok || got.Status.State != a2a.TaskStateCompleted) {
			err = errors.New("blocking call returned before the child completed")
		}
		done <- err
	}()
	next = i.service.Turn(t)
	next.Tell("started", started)
	next.Tell("finished", finished)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(patience):
		t.Fatal("blocking call did not complete")
	}
	running.Tell("finished", finished)
}
