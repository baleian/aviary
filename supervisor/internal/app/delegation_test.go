package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/auth"
	"aviary/supervisor/internal/auth/authtest"
	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/sandbox/runnertest"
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

	// Each session lists what its own agent began, by the calling turn, also
	// in a session that was open before.
	again := tell(t, s.sandboxRemote(b, actor), saying("", "another session"))
	called := func(session, query string) [][3]string {
		t.Helper()
		var listed v1.Calls
		if status := s.request("GET", "/v1/sessions/"+session+"/calls"+query, "", &listed); status != http.StatusOK {
			t.Fatalf("GET the calls of %s: status %d", session, status)
		}
		calls := [][3]string{}
		for _, call := range listed.Calls {
			calls = append(calls, [3]string{call.Turn.ParentTurn, call.Turn.ID, call.Session.ID})
		}
		return calls
	}
	of := func(caller, call *a2a.Task) [3]string {
		return [3]string{string(caller.ID), string(call.ID), call.ContextID}
	}
	if got, want := called(first.ContextID, ""), [][3]string{of(first, child)}; !slices.Equal(got, want) {
		t.Errorf("the calls of the first session = %v, want %v", got, want)
	}
	if got, want := called(child.ContextID, ""), [][3]string{of(child, again), of(child, next)}; !slices.Equal(got, want) {
		t.Errorf("the calls of the session that it called = %v, want %v", got, want)
	}
	if got, want := called(child.ContextID, "?limit=1&before="+string(again.ID)), [][3]string{of(child, next)}; !slices.Equal(got, want) {
		t.Errorf("the next page of them = %v, want %v", got, want)
	}
	if got := called(again.ContextID, ""); len(got) != 0 {
		t.Errorf("the calls of an agent that made none = %v", got)
	}
	var listed v1.Turns
	if status := s.request("GET", "/v1/sessions/"+first.ContextID+"/turns", "", &listed); status != http.StatusOK || len(listed.Turns) != 2 {
		t.Fatalf("GET the turns of the first session: status %d, %+v", status, listed.Turns)
	}
	if got := listed.Turns[0]; got.ParentTurn != string(child.ID) || got.ParentSession != child.ContextID {
		t.Errorf("the turn that an agent began is from %q in %q, want %s in %s", got.ParentTurn, got.ParentSession, child.ID, child.ContextID)
	}
	if got := listed.Turns[1]; got.ParentTurn != "" || got.ParentSession != "" {
		t.Errorf("the turn that a client began is from %q in %q", got.ParentTurn, got.ParentSession)
	}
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

	// The session that called can be deleted before the turn that it began.
	eventually(t, "the session that called ends", func() bool {
		return s.request("DELETE", "/v1/sessions/"+child.ContextID, "", nil) == http.StatusOK
	})
	if status := s.request("DELETE", "/v1/sessions/"+child.ContextID+"/record", "", nil); status != http.StatusNoContent {
		t.Fatalf("DELETE the record of the session that called: status %d", status)
	}
	listed = v1.Turns{}
	if status := s.request("GET", "/v1/sessions/"+first.ContextID+"/turns?turn="+string(next.ID), "", &listed); status != http.StatusOK || len(listed.Turns) != 1 ||
		listed.Turns[0].ParentTurn != string(child.ID) || listed.Turns[0].ParentSession != "" {
		t.Errorf("the turn from a deleted session: status %d, %+v, want its parent turn alone", status, listed.Turns)
	}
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
	for range 62 {
		tell(t, client, saying(child.ContextID, "more"))
	}
	itself, later := s.sandboxRemote(a, token), saying(first.ContextID, "later")
	next := tell(t, itself, later)
	for _, binding := range []a2a.TransportProtocol{a2a.TransportProtocolHTTPJSON, a2a.TransportProtocolJSONRPC} {
		remote := s.remoteVia(b, binding, fromSandbox{token, httpClient.Transport})
		if retry := tell(t, remote, message); retry.ID != child.ID {
			t.Fatal("duplicate", retry.ID)
		}
		_, err := remote.SendMessage(t.Context(), &a2a.SendMessageRequest{Message: saying(child.ContextID, "overflow"), Config: &a2a.SendMessageConfig{ReturnImmediately: true}})
		if !errors.Is(err, a2a.ErrServerError) || codeOf(err) != "delegation_limit" || !strings.Contains(err.Error(), "64 tasks that have not ended") {
			t.Fatal("expected refusal", err)
		}
		// Its own next turn starts once this one has ended.
		waits(t, s.remoteVia(a, binding, fromSandbox{token, httpClient.Transport}), later, func(_ *a2a.Task, err error) {
			if codeOf(err) != "task_response_busy" || !strings.Contains(err.Error(), string(next.ID)) {
				t.Fatal("a turn waits for the next one of its session", err)
			}
		})
	}
	if _, err := itself.CancelTask(t.Context(), &a2a.CancelTaskRequest{ID: next.ID}); err != nil {
		t.Fatal(err)
	}
	waits(t, itself, saying(first.ContextID, "myself"), func(_ *a2a.Task, err error) {
		if codeOf(err) != "delegation_deadlock" {
			t.Fatal("a turn waits for a new one of its session", err)
		}
	})
	parent.Tell("finished", finished)
}

// A later turn of the session that began a task did not begin it, but would
// hold the only place while it waits for it.
func TestRetryThatWaitsInTheOnlyPlace(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	i.service.Room(2)
	actors := authtest.New(t)
	i.config.SandboxAPI, i.config.MaxAgentDepth = sandboxURL, 2
	i.tokens = auth.NewSandboxes(actors.URL, actors.Keys, sandboxURL, actors.Client())
	s := i.supervisor()
	alice := issuer.TokenWith(t, map[string]any{"sub": "alice", "groups": []string{"aviary-admins"}})
	parent, child := s.delegationAgents(alice)
	direct := s.remoteAs(parent, alice)
	first := tell(t, direct, saying("", "one"))
	running := i.service.TurnWith(t, string(first.ID))
	running.Tell("started", started)
	client := s.sandboxRemote(child, actors.Token(t, "actor/"+atespace+"/"+running.Sandbox, sandboxURL))
	message := saying("", "work")
	queued := tell(t, client, message)
	// The task stays in the queue, as if others were before it.
	hold := func(until string) {
		storetest.Exec(t, i.database, "update sessions set sandbox_sleep_lease_until = "+until+" where id = $1", queued.ContextID)
	}
	hold("now() + interval '1 minute'")
	second := tell(t, direct, saying(first.ContextID, "two"))
	running.Tell("finished", finished)
	next := i.service.TurnWith(t, string(second.ID))
	next.Tell("started", started)
	eventually(t, "the second turn runs", func() bool { return task(t, direct, second.ID).Status.State == a2a.TaskStateWorking })
	hold("null")
	waits(t, client, message, func(_ *a2a.Task, err error) {
		if codeOf(err) != "task_response_busy" || !strings.Contains(err.Error(), string(queued.ID)) {
			t.Fatal("it waits in the only place", err)
		}
	})
	next.Tell("finished", finished)
	i.service.TurnWith(t, string(queued.ID)).Tell("started", started)
}

// waits sends the message as an agent that waits for the outcome does, both
// ways in turn, and has each checked.
func waits(t *testing.T, client *a2aclient.Client, message *a2a.Message, check func(*a2a.Task, error)) {
	t.Helper()
	timed, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	result, err := client.SendMessage(timed, &a2a.SendMessageRequest{Message: message})
	answered, _ := result.(*a2a.Task)
	check(answered, err)
	var last error
	for event, err := range client.SendStreamingMessage(timed, &a2a.SendMessageRequest{Message: message}) {
		if err == nil {
			t.Fatalf("a stream began with %v", event)
		}
		last = err
	}
	check(nil, last)
}

func (s *supervisor) delegationAgents(token string) (string, string) {
	s.t.Helper()
	var provider v1.Provider
	s.requestAs(token, "POST", "/v1/providers", `{"name":"models","url":"https://models.example.com/v1"}`, &provider)
	agent := func(name string) string {
		var agent v1.Agent
		s.requestAs(token, "POST", "/v1/agents", `{"name":"`+name+`","harness":"opencode","model":"a-model","provider":"`+provider.ID+`"}`, &agent)
		return agent.ID
	}
	return agent("parent"), agent("child")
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
	parent, child := a.delegationAgents(alice)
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
		waits(t, client, saying("", "blocking"), func(result *a2a.Task, err error) {
			pending, readErr := b.store.NextTurns(t.Context(), 10, 0)
			if !errors.Is(err, a2a.ErrServerError) || codeOf(err) != "delegation_deadlock" || !strings.Contains(err.Error(), "returnImmediately") ||
				result != nil || readErr != nil || len(pending) != 0 {
				t.Fatalf("blocking delegation: result %v, error %v, pending %+v, read %v", result, err, pending, readErr)
			}
		})
	}
	response, err := httpClient.Get(b.metrics + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || !strings.Contains(string(body), `aviary_messages_refused_total{reason="delegation_deadlock"} 4`) {
		t.Fatal("missing refusal metric", err)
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
	pending, err := a.store.NextTurns(t.Context(), 10, 0)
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

// Turns that all wait for another one would hold every place for good. The
// last to ask is refused, does the work itself, and so frees the place in
// which the others' tasks run one after the other.
func TestDelegationsThatWaitForPlaces(t *testing.T) {
	t.Parallel()
	for _, signedIn := range []bool{true, false} {
		t.Run(fmt.Sprintf("signed in %t", signedIn), func(t *testing.T) {
			t.Parallel()
			const places = 4
			i := install(t)
			i.service.Room(places)
			actors := authtest.New(t)
			i.config.SandboxAPI, i.config.MaxAgentDepth = sandboxURL, 2
			i.tokens = auth.NewSandboxes(actors.URL, actors.Keys, sandboxURL, actors.Client())
			people := []string{"", ""}
			if signedIn {
				issuer := signInTo(t, i)
				for n, name := range []string{"alice", "bob"} {
					people[n] = issuer.TokenWith(t, map[string]any{"sub": name, "groups": []string{"aviary-admins"}})
				}
			}
			second := *i
			second.store = storetest.Open(t, i.database)
			supervisors := []*supervisor{i.supervisor(), second.supervisor()}
			parent, child := supervisors[0].delegationAgents(people[0])
			remote := func(who string) *a2aclient.Client {
				if who == "" {
					return supervisors[0].remote(parent, a2a.TransportProtocolHTTPJSON)
				}
				return supervisors[0].remoteAs(parent, who)
			}
			callers := make([]*runnertest.Turn, places)
			for n := range callers {
				callers[n] = i.service.TurnWith(t, string(tell(t, remote(people[n%2]), saying("", "delegate")).ID))
				callers[n].Tell("started", started)
			}
			type outcome struct {
				caller int
				state  a2a.TaskState
				err    error
			}
			outcomes := make(chan outcome, places)
			for n, caller := range callers {
				client := supervisors[n%2].sandboxRemote(child, actors.Token(t, "actor/"+atespace+"/"+caller.Sandbox, sandboxURL))
				go func() {
					got := outcome{caller: n}
					if n%2 == 0 {
						result, err := client.SendMessage(t.Context(), &a2a.SendMessageRequest{Message: saying("", "work")})
						if task, ok := result.(*a2a.Task); ok {
							got.state = task.Status.State
						}
						got.err = err
					} else {
						for event, err := range client.SendStreamingMessage(t.Context(), &a2a.SendMessageRequest{Message: saying("", "work")}) {
							if status, ok := event.(*a2a.TaskStatusUpdateEvent); ok {
								got.state = status.Status.State
							}
							got.err = err
						}
					}
					outcomes <- got
				}()
			}
			var refused outcome
			select {
			case refused = <-outcomes:
			case <-time.After(patience):
				t.Fatal("all four wait for each other")
			}
			if codeOf(refused.err) != "delegation_deadlock" {
				t.Fatalf("the first outcome: %+v", refused)
			}
			callers[refused.caller].Tell("finished", finished)
			for range places - 1 {
				given := i.service.Turn(t)
				for given.Text != "work" {
					given = i.service.Turn(t)
				}
				given.Tell("started", started)
				given.Tell("finished", finished)
				select {
				case got := <-outcomes:
					if got.err != nil || got.state != a2a.TaskStateCompleted {
						t.Fatalf("a call that waited: %+v", got)
					}
					callers[got.caller].Tell("finished", finished)
				case <-time.After(patience):
					t.Fatal("a call that waited did not end")
				}
			}
		})
	}
}

func TestDelegationDuringBackgroundWork(t *testing.T) {
	t.Run("running", func(t *testing.T) { overlappingDelegation(t, false) })
	t.Run("queued", func(t *testing.T) { overlappingDelegation(t, true) })
}

func overlappingDelegation(t *testing.T, queued bool) {
	t.Parallel()
	actors := authtest.New(t)
	i, issuer := signingIn(t)
	if queued {
		i.service.Room(2)
	} else {
		i.service.Room(3)
	}
	i.config.SandboxAPI, i.config.MaxAgentDepth = sandboxURL, 2
	i.tokens = auth.NewSandboxes(actors.URL, actors.Keys, sandboxURL, actors.Client())
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	output := make(chan string, 1)
	i.service.SessionControl = func(w http.ResponseWriter, req *http.Request, op string, _ json.RawMessage) {
		if op != "session_events" {
			w.WriteHeader(204)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		select {
		case data := <-output:
			fmt.Fprint(w, data)
			w.(http.Flusher).Flush()
		case <-req.Context().Done():
		}
		<-req.Context().Done()
	}
	s := i.supervisor()
	alice := issuer.TokenWith(t, map[string]any{"sub": "alice", "groups": []string{"aviary-admins"}})
	a, b := s.delegationAgents(alice)
	direct := s.remoteAs(a, alice)
	first := tell(t, direct, saying("", "start"))
	parent := i.service.TurnWith(t, string(first.ID))
	parent.Tell("started", map[string]any{"harness_session_id": "s", "session_stream": pos})
	token := actors.Token(t, "actor/"+atespace+"/"+parent.Sandbox, sandboxURL)
	message := saying("", "delegate")
	child := tell(t, s.sandboxRemote(b, token), message)
	if !queued {
		runner := i.service.TurnWith(t, string(child.ID))
		runner.Tell("started", started)
		defer runner.Tell("finished", finished)
	}
	output <- fmt.Sprintf("id: 1\nevent: subagent.update\ndata: "+`{"harness_id":%q,"session_id":"s","work":{"start":1,"turn_id":%q},"data":{"sessionId":"A","state":{"state":"running"}}}`+"\n\n", pos.Harness, first.ID)
	pos.Through = 1
	parent.Tell("finished", map[string]any{"stop_reason": "end_turn", "session_stream": pos})
	eventually(t, "parent completes", func() bool { return task(t, direct, first.ID).Status.State == a2a.TaskStateCompleted })
	second := tell(t, direct, saying(first.ContextID, "continue"))
	next := i.service.TurnWith(t, string(second.ID))
	next.Tell("started", map[string]any{"harness_session_id": "s", "session_stream": pos})
	defer next.Tell("finished", map[string]any{"stop_reason": "end_turn", "session_stream": pos})
	for _, binding := range []a2a.TransportProtocol{a2a.TransportProtocolHTTPJSON, a2a.TransportProtocolJSONRPC} {
		t.Run(string(binding), func(t *testing.T) {
			client := s.remoteVia(b, binding, fromSandbox{token, httpClient.Transport})
			if got := task(t, client, child.ID); got.ID != child.ID {
				t.Fatal(got)
			}
			sub := receiving(t, client.SubscribeToTask(t.Context(), &a2a.SubscribeToTaskRequest{ID: child.ID}))
			if got := expect[*a2a.Task](sub); got.ID != child.ID {
				t.Fatal(got)
			}
			if retry := tell(t, client, message); retry.ID != child.ID {
				t.Fatal("duplicate delegation", retry.ID)
			}
			_, err := client.SendMessage(t.Context(), &a2a.SendMessageRequest{Message: saying(child.ContextID, "another turn"), Config: &a2a.SendMessageConfig{ReturnImmediately: true}})
			if codeOf(err) != "delegation_limit" {
				t.Fatal("ambiguous delegation", err)
			}
			if !queued {
				return
			}
			// This parent's foreground and background work share its only
			// place. A synchronous retry cannot wait for the queued child.
			timed, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			result, err := client.SendMessage(timed, &a2a.SendMessageRequest{Message: message})
			if result != nil || codeOf(err) != "task_response_busy" || !strings.Contains(err.Error(), string(child.ID)) {
				t.Fatalf("blocking retry: %v, %v", result, err)
			}
		})
	}
	if !queued {
		return
	}
	pending, err := s.store.NextTurns(t.Context(), 10, 0)
	if err != nil || len(pending) != 1 || pending[0].TurnID.String() != string(child.ID) {
		t.Fatal("expected just the original child", pending, err)
	}
	client := s.sandboxRemote(b, token)
	if _, err := client.CancelTask(t.Context(), &a2a.CancelTaskRequest{ID: child.ID}); err != nil {
		t.Fatal(err)
	}
	result, err := client.SendMessage(t.Context(), &a2a.SendMessageRequest{Message: message})
	if got, ok := result.(*a2a.Task); err != nil || !ok || got.ID != child.ID || got.Status.State != a2a.TaskStateCanceled {
		t.Fatal("retry after cancellation", result, err)
	}
}
