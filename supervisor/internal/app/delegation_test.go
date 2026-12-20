package app

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/auth"
	"aviary/supervisor/internal/auth/authtest"
	"aviary/supervisor/internal/store/storetest"
)

func TestSynchronousDelegationAtWorkerLimit(t *testing.T) {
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
	next.Tell("started", started)
	next.Tell("finished", finished)
	probe.Tell("finished", finished)
	owner := a.remoteAs(child, alice)
	eventually(t, "child completed", func() bool { return task(t, owner, queued.ID).Status.State == a2a.TaskStateCompleted })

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
