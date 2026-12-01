package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2aclient/agentcard"
	"github.com/a2aproject/a2a-go/v2/a2aext/structuredinput"
	"github.com/google/uuid"

	"aviary/supervisor/internal/api"
	"aviary/supervisor/internal/driver"
)

// bindings are the protocol bindings at which the agents are served.
var bindings = []a2a.TransportProtocol{a2a.TransportProtocolJSONRPC, a2a.TransportProtocolHTTPJSON}

// bearer sends requests with a bearer token, if it has one.
type bearer string

func (token bearer) RoundTrip(request *http.Request) (*http.Response, error) {
	if token != "" {
		request = request.Clone(request.Context())
		request.Header.Set("Authorization", "Bearer "+string(token))
	}
	return httpClient.Transport.RoundTrip(request)
}

// asking sends requests that ask for A2A extensions, by their URIs.
type asking struct {
	extensions string
	next       http.RoundTripper
}

func (a asking) RoundTrip(request *http.Request) (*http.Response, error) {
	request = request.Clone(request.Context())
	request.Header.Set("A2A-Extensions", a.extensions)
	return a.next.RoundTrip(request)
}

// remote returns an A2A client of the agent over the binding, which asks for
// the extensions, if any.
func (s *supervisor) remote(agent string, binding a2a.TransportProtocol, extensions ...string) *a2aclient.Client {
	s.t.Helper()
	client := &http.Client{Transport: bearer(s.token)}
	if len(extensions) > 0 {
		client.Transport = asking{strings.Join(extensions, ", "), client.Transport}
	}
	served := []*a2a.AgentInterface{a2a.NewAgentInterface(s.api+"/a2a/agents/"+agent, binding)}
	remote, err := a2aclient.NewFromEndpoints(context.Background(), served,
		a2aclient.WithJSONRPCTransport(client), a2aclient.WithRESTTransport(client))
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { remote.Destroy() })
	return remote
}

// saying returns a message with the text in the context, or in a new one if
// contextID is empty.
func saying(contextID, text string) *a2a.Message {
	message := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(text))
	message.ContextID = contextID
	return message
}

// tell sends the agent the message without waiting for its task to end, and
// returns the task.
func tell(t *testing.T, remote *a2aclient.Client, message *a2a.Message) *a2a.Task {
	t.Helper()
	result, err := remote.SendMessage(context.Background(), &a2a.SendMessageRequest{
		Message: message, Config: &a2a.SendMessageConfig{ReturnImmediately: true},
	})
	if err != nil {
		t.Fatalf("send %q: %v", message.Parts[0].Text(), err)
	}
	task, isTask := result.(*a2a.Task)
	if !isTask {
		t.Fatalf("send %q returned %T, want a task", message.Parts[0].Text(), result)
	}
	return task
}

// task reads a task.
func task(t *testing.T, remote *a2aclient.Client, id a2a.TaskID) *a2a.Task {
	t.Helper()
	read, err := remote.GetTask(context.Background(), &a2a.GetTaskRequest{ID: id})
	if err != nil {
		t.Fatalf("get task %s: %v", id, err)
	}
	return read
}

// texts returns the texts of the parts.
func texts(parts a2a.ContentParts) []string {
	texts := []string{}
	for _, part := range parts {
		texts = append(texts, part.Text())
	}
	return texts
}

// updates are the events of an A2A stream, read as they come.
type updates struct {
	t      *testing.T
	events chan a2a.Event
	// failed has the error that ended the stream, if one did.
	failed chan error
}

// receiving reads the events of the stream as they come.
func receiving(t *testing.T, stream iter.Seq2[a2a.Event, error]) *updates {
	u := &updates{t: t, events: make(chan a2a.Event, 64), failed: make(chan error, 1)}
	go func() {
		defer close(u.events)
		for event, err := range stream {
			if err != nil {
				u.failed <- err
				return
			}
			u.events <- event
		}
	}()
	return u
}

// next returns the stream's next event.
func (u *updates) next() a2a.Event {
	u.t.Helper()
	select {
	case event, more := <-u.events:
		if !more {
			select {
			case err := <-u.failed:
				u.t.Fatalf("the stream failed: %v", err)
			default:
				u.t.Fatal("the stream ended")
			}
		}
		return event
	case <-time.After(patience):
		u.t.Fatal("the stream neither sent an event nor ended")
	}
	return nil
}

// expect returns the stream's next event, which must be of the type.
func expect[E a2a.Event](u *updates) E {
	u.t.Helper()
	event := u.next()
	expected, is := event.(E)
	if !is {
		u.t.Fatalf("the stream sent %T %+v, want %T", event, event, expected)
	}
	return expected
}

// task returns the stream's next event, which must be a task.
func (u *updates) task() *a2a.Task {
	u.t.Helper()
	return expect[*a2a.Task](u)
}

// status returns the status of the stream's next event, which must be a
// status update.
func (u *updates) status() a2a.TaskStatus {
	u.t.Helper()
	return expect[*a2a.TaskStatusUpdateEvent](u).Status
}

// chunk returns the stream's next event, which must be an artifact update.
func (u *updates) chunk() *a2a.TaskArtifactUpdateEvent {
	u.t.Helper()
	return expect[*a2a.TaskArtifactUpdateEvent](u)
}

// rest returns the events that the stream sends until it ends.
func (u *updates) rest() []a2a.Event {
	u.t.Helper()
	var rest []a2a.Event
	for {
		select {
		case event, more := <-u.events:
			if !more {
				select {
				case err := <-u.failed:
					u.t.Fatalf("the stream failed: %v", err)
				default:
				}
				return rest
			}
			rest = append(rest, event)
		case <-time.After(patience):
			u.t.Fatal("the stream did not end")
		}
	}
}

// over waits for the stream to end, and returns the error that ended it, if
// one did.
func (u *updates) over() error {
	u.t.Helper()
	select {
	case event, more := <-u.events:
		if more {
			u.t.Fatalf("the stream sent %T %+v, want it to end", event, event)
		}
		select {
		case err := <-u.failed:
			return err
		default:
		}
	case <-time.After(patience):
		u.t.Fatal("the stream did not end")
	}
	return nil
}

// An agent's card names the agent, and the address and the bindings at which
// it is served.
func TestAgentCard(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	project := s.project()
	agent := s.agent(project, `{"slug": "release-notes", "name": "Release notes", "description": "Writes release notes.", "harness": "opencode"}`)
	address := s.api + "/a2a/agents/" + agent
	cards := agentcard.NewResolver(httpClient)

	card, err := cards.Resolve(context.Background(), address+a2aCardPath)
	if err != nil {
		t.Fatal(err)
	}
	if card.Name != "Release notes" || card.Description != "Writes release notes." || card.Version == "" {
		t.Errorf("card = %+v", card)
	}
	if len(card.SupportedInterfaces) != len(bindings) {
		t.Fatalf("card has the interfaces %+v, want one for each of %v", card.SupportedInterfaces, bindings)
	}
	for i, served := range card.SupportedInterfaces {
		if served.URL != address || served.ProtocolBinding != bindings[i] || served.ProtocolVersion != a2a.Version {
			t.Errorf("interface %d = %+v, want %s at %s", i, served, bindings[i], address)
		}
	}
	if len(card.Skills) != 1 || card.Skills[0].ID != "release-notes" || card.Skills[0].Name != "Release notes" ||
		card.Skills[0].Description != "Writes release notes." || len(card.Skills[0].Tags) == 0 {
		t.Errorf("skills = %+v", card.Skills)
	}
	// It takes text, data and files of any type, and answers with text and
	// data.
	if !card.Capabilities.Streaming || card.Capabilities.PushNotifications ||
		!slices.Equal(card.DefaultInputModes, []string{"text/plain", "application/json", "application/octet-stream"}) ||
		!slices.Equal(card.DefaultOutputModes, []string{"text/plain", "application/json"}) {
		t.Errorf("capabilities = %+v, modes in %v, out %v", card.Capabilities, card.DefaultInputModes, card.DefaultOutputModes)
	}
	// The agent asks for a person's approval as the Structured Input
	// extension has it.
	if draft, declared := structuredinput.DraftFromCard(card); !declared || draft != structuredinput.DefaultDraft {
		t.Errorf("extensions = %+v, want Structured Input", card.Capabilities.Extensions)
	}
	// It tells what it does with the activity extension.
	if !slices.ContainsFunc(card.Capabilities.Extensions, func(extension a2a.AgentExtension) bool {
		return extension.URI == activity && !extension.Required
	}) {
		t.Errorf("extensions = %+v, want the activity extension, not required", card.Capabilities.Extensions)
	}
	// It draws surfaces as the A2A extension of A2UI has it, with its
	// catalog.
	if drawing := slices.IndexFunc(card.Capabilities.Extensions, func(extension a2a.AgentExtension) bool {
		return extension.URI == "https://a2ui.org/a2a-extension/a2ui/v1.0"
	}); drawing < 0 || !reflect.DeepEqual(card.Capabilities.Extensions[drawing].Params["supportedCatalogIds"], []any{"urn:aviary:a2ui:v1"}) {
		t.Errorf("extensions = %+v, want A2UI with the agents' catalog", card.Capabilities.Extensions)
	}
	// The card that a client is served works: the client reaches the agent.
	if _, err := a2aclient.NewFromCard(context.Background(), card); err != nil {
		t.Errorf("client from the card: %v", err)
	}

	// A client that has the card is not sent it again.
	get := func(tag string) *http.Response {
		request, err := http.NewRequest("GET", address+a2aCardPath, nil)
		if err != nil {
			t.Fatal(err)
		}
		if tag != "" {
			request.Header.Set("If-None-Match", tag)
		}
		response, err := httpClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		return response
	}
	tag := get("").Header.Get("ETag")
	if again := get(tag); tag == "" || again.StatusCode != http.StatusNotModified {
		t.Errorf("GET the card with its ETag %q: status %d, want 304", tag, again.StatusCode)
	}

	// An agent without a name or a description is described by its slug.
	plain, err := cards.Resolve(context.Background(), s.api+"/a2a/agents/"+s.agent(project, `{"slug": "plain", "harness": "opencode"}`)+a2aCardPath)
	if err != nil || plain.Name != "plain" || plain.Description != "plain" {
		t.Errorf("card of an agent without a name = %+v: %v", plain, err)
	}

	// A deleted agent has no card.
	if status, _ := s.request("DELETE", "/v1/agents/"+agent, "", nil); status != http.StatusOK {
		t.Fatalf("DELETE agent: status %d, want 200", status)
	}
	if gone := get(""); gone.StatusCode != http.StatusNotFound {
		t.Errorf("GET the card of a deleted agent: status %d, want 404", gone.StatusCode)
	}
}

// The card names the address that the installation gives the API, whatever
// the address of the request.
func TestAgentCardNamesTheAddressOfTheInstallation(t *testing.T) {
	t.Parallel()
	aviary := install(t)
	aviary.address = "https://aviary.example.com"
	s := aviary.supervisor()
	agent := s.agent(s.project(), `{"harness": "opencode"}`)
	card, err := agentcard.NewResolver(httpClient).Resolve(context.Background(), s.api+"/a2a/agents/"+agent+a2aCardPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, served := range card.SupportedInterfaces {
		if served.URL != "https://aviary.example.com/a2a/agents/"+agent {
			t.Errorf("the card names the address %s", served.URL)
		}
	}
}

// a2aCardPath is the path of an agent's card below the agent's address.
const a2aCardPath = "/.well-known/agent-card.json"

// A message to an agent runs as a turn of a session: the turn is the task,
// and the session its context.
func TestTask(t *testing.T) {
	t.Parallel()
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			aviary := install(t)
			s := aviary.supervisor()
			remote := s.remote(s.agent(s.project(), `{"harness": "opencode"}`), binding)

			first := saying("", "hello")
			accepted := tell(t, remote, first)
			if state := accepted.Status.State; state != a2a.TaskStateSubmitted && state != a2a.TaskStateWorking {
				t.Errorf("accepted task is %s, want it submitted or working", state)
			}
			if accepted.ContextID == "" || len(accepted.History) != 1 || accepted.History[0].ID != first.ID ||
				accepted.History[0].Role != a2a.MessageRoleUser || accepted.History[0].Parts[0].Text() != "hello" {
				t.Errorf("accepted task = %+v, history %+v", accepted, accepted.History)
			}
			runner := aviary.given(string(accepted.ID))
			if runner.Text != "hello" {
				t.Errorf("the runner was given %q, want hello", runner.Text)
			}
			runner.report(started("harness-session-1"))
			runner.report(said("Hello "))
			runner.report(said("there"))
			// The task of a running turn has what the agent has said so far.
			if working := task(t, remote, accepted.ID); working.Status.State != a2a.TaskStateWorking || len(working.Artifacts) != 1 ||
				strings.Join(texts(working.Artifacts[0].Parts), "|") != "Hello there" {
				t.Errorf("task of the running turn is %s with the artifacts %+v", working.Status.State, working.Artifacts)
			}
			runner.report(finished("end_turn", nil))

			done := task(t, remote, accepted.ID)
			if done.Status.State != a2a.TaskStateCompleted || done.Status.Timestamp == nil || done.ContextID != accepted.ContextID {
				t.Errorf("task of the completed turn = %+v", done)
			}
			if len(done.Artifacts) != 1 || done.Artifacts[0].ID == "" || strings.Join(texts(done.Artifacts[0].Parts), "|") != "Hello there" {
				t.Errorf("artifacts = %+v", done.Artifacts)
			}
			if len(done.History) != 1 || done.History[0].ID != first.ID {
				t.Errorf("history = %+v", done.History)
			}

			// The next message in the context is the session's next turn. By
			// default, it is answered once the turn has ended.
			type answer struct {
				task a2a.SendMessageResult
				err  error
			}
			answered := make(chan answer, 1)
			none := 0
			go func() {
				result, err := remote.SendMessage(context.Background(), &a2a.SendMessageRequest{
					Message: saying(accepted.ContextID, "and then"), Config: &a2a.SendMessageConfig{HistoryLength: &none},
				})
				answered <- answer{result, err}
			}()
			var listed struct{ Turns []turn }
			eventually(t, soon, "the session has no second turn", func() bool {
				s.request("GET", "/v1/sessions/"+accepted.ContextID+"/turns", "", &listed)
				return len(listed.Turns) == 2
			})
			if second := listed.Turns[0]; second.Seq != 2 || second.Text != "and then" {
				t.Errorf("second turn = %+v", second)
			}
			select {
			case early := <-answered:
				t.Fatalf("the message was answered with %+v before its turn ended: %v", early.task, early.err)
			case <-time.After(50 * time.Millisecond):
			}
			s.run(listed.Turns[0].ID, "Done.")
			select {
			case late := <-answered:
				waited, isTask := late.task.(*a2a.Task)
				if late.err != nil || !isTask {
					t.Fatalf("the message was answered with %T: %v", late.task, late.err)
				}
				if waited.Status.State != a2a.TaskStateCompleted || waited.ContextID != accepted.ContextID ||
					string(waited.ID) != listed.Turns[0].ID || len(waited.Artifacts) != 1 || waited.Artifacts[0].Parts[0].Text() != "Done." {
					t.Errorf("task of the second turn = %+v, artifacts %+v", waited, waited.Artifacts)
				}
				if len(waited.History) != 0 {
					t.Errorf("task asked for without history has the history %+v", waited.History)
				}
			case <-time.After(patience):
				t.Fatal("the message was not answered after its turn ended")
			}
		})
	}
}

// A turn that did not complete is a task that says so.
func TestTaskOfATurnThatDidNotComplete(t *testing.T) {
	t.Parallel()
	aviary := install(t, func(config *driver.Config) {
		config.MaxQueuedTurns = 1
		config.MaxQueueWait = time.Second
	})
	aviary.service.Room(1)
	s := aviary.supervisor()
	remote := s.remote(s.agent(s.project(), `{"harness": "opencode"}`), a2a.TransportProtocolJSONRPC)

	running := tell(t, remote, saying("", "one"))
	runner := aviary.given(string(running.ID))
	// With no room for its sandbox, the second turn waits in the queue, and
	// the queue takes no third.
	waiting := tell(t, remote, saying("", "two"))
	if waiting.Status.State != a2a.TaskStateSubmitted {
		t.Errorf("task of the queued turn is %s", waiting.Status.State)
	}
	if _, err := remote.SendMessage(context.Background(), &a2a.SendMessageRequest{Message: saying("", "three")}); !errors.Is(err, a2a.ErrServerError) || codeOf(err) != "queue_full" {
		t.Errorf("send to a full queue: %v with the code %q, want a server error with queue_full", err, codeOf(err))
	}
	// A turn that waited too long was never worked on.
	eventually(t, patience, "the queued turn has not expired", func() bool {
		return task(t, remote, waiting.ID).Status.State == a2a.TaskStateRejected
	})
	if expired := task(t, remote, waiting.ID); expired.Status.Message == nil || expired.Status.Message.Parts[0].Text() == "" {
		t.Errorf("status of the expired turn's task = %+v", expired.Status)
	}

	runner.report(started("harness-session-1"))
	runner.report(said("Let me"))
	runner.report(failed("harness_error", "the model refused the request"))
	failed := task(t, remote, running.ID)
	if failed.Status.State != a2a.TaskStateFailed || failed.Status.Message == nil ||
		failed.Status.Message.Role != a2a.MessageRoleAgent || failed.Status.Message.Parts[0].Text() != "the model refused the request" {
		t.Errorf("status of the failed turn's task = %+v, message %+v", failed.Status, failed.Status.Message)
	}
	if again := task(t, remote, running.ID); again.Status.Message.ID == "" || again.Status.Message.ID != failed.Status.Message.ID {
		t.Errorf("status message has the ID %q, then %q", failed.Status.Message.ID, again.Status.Message.ID)
	}
	// What the agent said until then is kept.
	if len(failed.Artifacts) != 1 || failed.Artifacts[0].Parts[0].Text() != "Let me" {
		t.Errorf("artifacts of the failed turn's task = %+v", failed.Artifacts)
	}

	cancelled := tell(t, remote, saying(running.ContextID, "again"))
	runner = aviary.given(string(cancelled.ID))
	runner.report(started("harness-session-1"))
	if status, _ := s.request("POST", "/v1/turns/"+string(cancelled.ID)+"/cancel", "", nil); status != http.StatusAccepted {
		t.Fatalf("cancel the running turn: status %d, want 202", status)
	}
	runner.cancelled()
	runner.report(finished("cancelled", nil))
	if state := task(t, remote, cancelled.ID).Status.State; state != a2a.TaskStateCanceled {
		t.Errorf("task of the cancelled turn is %s", state)
	}
}

// Messages and tasks that an agent does not take are refused with the
// protocol's errors.
// codeOf returns the code with which a refusal over A2A names the error of
// the API under /v1 for it, or "" if it names none.
func codeOf(err error) string {
	var refusal *a2a.Error
	if !errors.As(err, &refusal) {
		return ""
	}
	named, _ := refusal.ErrorInfo().Value["metadata"].(map[string]string)
	return named["code"]
}

func TestRefusedA2ARequests(t *testing.T) {
	t.Parallel()
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			aviary := install(t)
			s := aviary.supervisor()
			project := s.project()
			agent, other := s.agent(project, `{"harness": "opencode"}`), s.agent(project, `{"harness": "opencode"}`)
			remote, another := s.remote(agent, binding), s.remote(other, binding)
			ctx := context.Background()

			busy := tell(t, remote, saying("", "hello"))
			foreign := tell(t, another, saying("", "hello"))
			ended := tell(t, remote, saying("", "hello"))
			s.run(string(ended.ID), "Hi.")
			if status, _ := s.request("DELETE", "/v1/sessions/"+ended.ContextID, "", nil); status != http.StatusOK {
				t.Fatalf("DELETE session: status %d, want 200", status)
			}

			unnamed, data := saying("", "hello"), saying("", "hello")
			unnamed.ID = ""
			data.Parts = a2a.ContentParts{a2a.NewDataPart(map[string]any{"text": "hello"})}
			toTask := func(id a2a.TaskID) *a2a.Message {
				message := saying("", "more")
				message.TaskID = id
				return message
			}
			for what, row := range map[string]struct {
				message *a2a.Message
				refusal error
			}{
				"a message in a context that does not exist": {saying("0193a8b0-0000-7000-8000-000000000001", "hello"), a2a.ErrInvalidParams},
				"a message in a malformed context":           {saying("the-first-one", "hello"), a2a.ErrInvalidParams},
				"a message in another agent's context":       {saying(foreign.ContextID, "hello"), a2a.ErrInvalidParams},
				"a message in a context with a running task": {saying(busy.ContextID, "hello"), a2a.ErrUnsupportedOperation},
				"a message in a context that has ended":      {saying(ended.ContextID, "hello"), a2a.ErrUnsupportedOperation},
				"a message without an ID":                    {unnamed, a2a.ErrInvalidParams},
				"a message without text":                     {saying("", ""), a2a.ErrInvalidParams},
				"a message with data":                        {data, a2a.ErrUnsupportedContentType},
				"a message to a task":                        {toTask(busy.ID), a2a.ErrUnsupportedOperation},
				"a message to a task that does not exist":    {toTask("0193a8b0-0000-7000-8000-000000000001"), a2a.ErrTaskNotFound},
				"a message to another agent's task":          {toTask(foreign.ID), a2a.ErrTaskNotFound},
			} {
				// A refusal that the API under /v1 has an error for names
				// that error's code.
				code := map[string]string{
					"a message in a context with a running task": "session_busy",
					"a message in a context that has ended":      "session_ended",
				}[what]
				// A message that is accepted after all is answered at once.
				at := &a2a.SendMessageConfig{ReturnImmediately: true}
				if _, err := remote.SendMessage(ctx, &a2a.SendMessageRequest{Message: row.message, Config: at}); !errors.Is(err, row.refusal) || codeOf(err) != code {
					t.Errorf("%s: %v with the code %q, want %v with %q", what, err, codeOf(err), row.refusal, code)
				}
				// A stream of it is refused in the same way.
				stream := receiving(t, remote.SendStreamingMessage(ctx, &a2a.SendMessageRequest{Message: row.message}))
				select {
				case err := <-stream.failed:
					if !errors.Is(err, row.refusal) {
						t.Errorf("a stream of %s: %v, want %v", what, err, row.refusal)
					}
				case event := <-stream.events:
					t.Errorf("a stream of %s began with %+v, want %v", what, event, row.refusal)
				case <-time.After(patience):
					t.Errorf("a stream of %s is silent, want %v", what, row.refusal)
				}
			}
			for what, id := range map[string]a2a.TaskID{
				"a task that does not exist": "0193a8b0-0000-7000-8000-000000000001",
				"a malformed task ID":        "the-first-one",
				"another agent's task":       foreign.ID,
			} {
				if _, err := remote.GetTask(ctx, &a2a.GetTaskRequest{ID: id}); !errors.Is(err, a2a.ErrTaskNotFound) {
					t.Errorf("get %s: %v, want %v", what, err, a2a.ErrTaskNotFound)
				}
			}
			// A task has a stream until it has ended.
			for what, row := range map[string]struct {
				id      a2a.TaskID
				refusal error
			}{
				"a task that has ended":      {ended.ID, a2a.ErrUnsupportedOperation},
				"a task that does not exist": {"0193a8b0-0000-7000-8000-000000000001", a2a.ErrTaskNotFound},
				"another agent's task":       {foreign.ID, a2a.ErrTaskNotFound},
			} {
				code := map[string]string{"a task that has ended": "turn_ended"}[what]
				if err := receiving(t, remote.SubscribeToTask(ctx, &a2a.SubscribeToTaskRequest{ID: row.id})).over(); !errors.Is(err, row.refusal) || codeOf(err) != code {
					t.Errorf("subscribe to %s: %v with the code %q, want %v with %q", what, err, codeOf(err), row.refusal, code)
				}
			}
			// The refused messages started nothing.
			aviary.given(string(busy.ID))
			aviary.given(string(foreign.ID))
			if given := aviary.service.Given(); len(given) != 3 {
				t.Errorf("runners were given %v, want the three turns that were accepted", given)
			}
		})
	}
}

// A request says which version of the protocol it speaks.
func TestA2AVersion(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	path := "/a2a/agents/" + s.agent(s.project(), `{"harness": "opencode"}`) + "/message:send"
	const message = `{"message": {"messageId": "m1", "role": "ROLE_USER", "parts": [{"text": "hello"}]}, "configuration": {"returnImmediately": true}}`
	for version, want := range map[string]int{"": http.StatusBadRequest, "0.3": http.StatusBadRequest, "1.0": http.StatusOK} {
		request, err := http.NewRequest("POST", s.api+path, strings.NewReader(message))
		if err != nil {
			t.Fatal(err)
		}
		if version != "" {
			request.Header.Set("A2A-Version", version)
		}
		response, err := httpClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(response.Body)
		response.Body.Close()
		if response.StatusCode != want || (want != http.StatusOK && !strings.Contains(string(body), "VERSION_NOT_SUPPORTED")) {
			t.Errorf("a message of version %q: status %d %s, want %d", version, response.StatusCode, body, want)
		}
	}
}

// A Supervisor that stops answers the messages that wait for their tasks to
// end with the tasks as they are.
func TestStoppingSupervisorAnswersWaitingMessages(t *testing.T) {
	t.Parallel()
	aviary := install(t)
	s := aviary.supervisor()
	agent := s.agent(s.project(), `{"harness": "opencode"}`)
	session := s.create("/v1/agents/"+agent+"/sessions", "")
	remote := s.remote(agent, a2a.TransportProtocolHTTPJSON)

	type answer struct {
		task a2a.SendMessageResult
		err  error
	}
	answered := make(chan answer, 1)
	go func() {
		result, err := remote.SendMessage(context.Background(), &a2a.SendMessageRequest{Message: saying(session, "hello")})
		answered <- answer{result, err}
	}()
	var listed struct{ Turns []turn }
	eventually(t, soon, "the session has no turn", func() bool {
		s.request("GET", "/v1/sessions/"+session+"/turns", "", &listed)
		return len(listed.Turns) == 1
	})
	aviary.given(listed.Turns[0].ID).report(started("harness-session-1"))
	s.stop()
	select {
	case got := <-answered:
		unfinished, isTask := got.task.(*a2a.Task)
		if got.err != nil || !isTask || unfinished.Status.State != a2a.TaskStateWorking || string(unfinished.ID) != listed.Turns[0].ID {
			t.Errorf("the waiting message was answered with %+v: %v", got.task, got.err)
		}
	case <-time.After(patience):
		t.Fatal("the waiting message was not answered")
	}
}

// A message that is sent for a stream is answered with its task, and then
// with what happens in the turn until it has ended.
func TestTaskStream(t *testing.T) {
	t.Parallel()
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			aviary := install(t)
			s := aviary.supervisor()
			remote := s.remote(s.agent(s.project(), `{"harness": "opencode"}`), binding)

			sent := saying("", "hello")
			stream := receiving(t, remote.SendStreamingMessage(context.Background(), &a2a.SendMessageRequest{Message: sent}))
			accepted := stream.task()
			if state := accepted.Status.State; (state != a2a.TaskStateSubmitted && state != a2a.TaskStateWorking) || accepted.ContextID == "" ||
				len(accepted.History) != 1 || accepted.History[0].ID != sent.ID || len(accepted.Artifacts) != 0 {
				t.Errorf("the stream began with the task %+v, history %+v", accepted, accepted.History)
			}
			runner := aviary.given(string(accepted.ID))
			runner.report(started("harness-session-1"))
			if working := stream.status(); working.State != a2a.TaskStateWorking || working.Timestamp == nil {
				t.Errorf("status of the started turn = %+v", working)
			}

			// The first chunk of what the agent says makes the response
			// artifact, and the later ones are appended to it.
			runner.report(said("Let me "))
			first := stream.chunk()
			if first.Append || first.LastChunk || first.TaskID != accepted.ID || first.ContextID != accepted.ContextID ||
				first.Artifact.ID != "response" || first.Artifact.Name != "response" || !slices.Equal(texts(first.Artifact.Parts), []string{"Let me "}) {
				t.Errorf("first chunk = %+v, artifact %+v", first, first.Artifact)
			}
			runner.report(said("look."))
			if next := stream.chunk(); !next.Append || next.Artifact.ID != first.Artifact.ID || !slices.Equal(texts(next.Artifact.Parts), []string{"look."}) {
				t.Errorf("second chunk = %+v, artifact %+v", next, next.Artifact)
			}
			// What the agent says after it did something else is another
			// message, which begins with a blank line.
			runner.report(message{"tool.call", map[string]string{"id": "t1", "title": "ls"}})
			runner.report(said("Two files."))
			if after := stream.chunk(); !after.Append || !slices.Equal(texts(after.Artifact.Parts), []string{"\n\nTwo files."}) {
				t.Errorf("chunk of the next message = %+v, artifact %+v", after, after.Artifact)
			}

			runner.report(finished("end_turn", nil))
			if done := stream.status(); done.State != a2a.TaskStateCompleted || done.Timestamp == nil {
				t.Errorf("last status = %+v", done)
			}
			if err := stream.over(); err != nil {
				t.Errorf("the stream of the completed turn ended with %v", err)
			}
			// The chunks amount to the artifact of the task.
			if read := task(t, remote, accepted.ID); len(read.Artifacts) != 1 || read.Artifacts[0].ID != first.Artifact.ID ||
				strings.Join(texts(read.Artifacts[0].Parts), "") != "Let me look.\n\nTwo files." {
				t.Errorf("artifacts of the task = %+v", read.Artifacts)
			}
		})
	}
}

// A subscriber to a task gets the task as it is, and then what happens in its
// turn, as the stream of the task's message does.
func TestSubscribedTask(t *testing.T) {
	t.Parallel()
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			aviary := install(t)
			s := aviary.supervisor()
			remote := s.remote(s.agent(s.project(), `{"harness": "opencode"}`), binding)
			ctx := context.Background()

			accepted := tell(t, remote, saying("", "hello"))
			runner := aviary.given(string(accepted.ID))
			runner.report(started("harness-session-1"))
			runner.report(said("Let me "))
			stream := receiving(t, remote.SubscribeToTask(ctx, &a2a.SubscribeToTaskRequest{ID: accepted.ID}))
			if current := stream.task(); current.ID != accepted.ID || current.Status.State != a2a.TaskStateWorking || len(current.History) != 1 ||
				len(current.Artifacts) != 1 || !slices.Equal(texts(current.Artifacts[0].Parts), []string{"Let me "}) {
				t.Errorf("the stream began with the task %+v, artifacts %+v", current, current.Artifacts)
			}
			runner.report(said("look."))
			if next := stream.chunk(); !next.Append || next.Artifact.ID != "response" || !slices.Equal(texts(next.Artifact.Parts), []string{"look."}) {
				t.Errorf("chunk = %+v, artifact %+v", next, next.Artifact)
			}

			// Every subscriber gets what happens from then on.
			late := receiving(t, remote.SubscribeToTask(ctx, &a2a.SubscribeToTaskRequest{ID: accepted.ID}))
			if current := late.task(); len(current.Artifacts) != 1 || !slices.Equal(texts(current.Artifacts[0].Parts), []string{"Let me look."}) {
				t.Errorf("the later stream began with the artifacts %+v", current.Artifacts)
			}
			runner.report(failed("harness_error", "the model refused the request"))
			for _, stream := range []*updates{stream, late} {
				if last := stream.status(); last.State != a2a.TaskStateFailed || last.Message == nil || last.Message.Parts[0].Text() != "the model refused the request" {
					t.Errorf("last status = %+v, message %+v", last, last.Message)
				}
				if err := stream.over(); err != nil {
					t.Errorf("the stream of the failed turn ended with %v", err)
				}
			}
		})
	}
}

// When the event log loses events of a turn, they follow again from the
// first, and so does what the agent said: its first chunk replaces what the
// task has.
func TestStreamOfATurnWhoseEventsTheLogLost(t *testing.T) {
	t.Parallel()
	aviary := install(t)
	s := aviary.supervisor()
	remote := s.remote(s.agent(s.project(), `{"harness": "opencode"}`), a2a.TransportProtocolJSONRPC)

	stream := receiving(t, remote.SendStreamingMessage(context.Background(), &a2a.SendMessageRequest{Message: saying("", "hello")}))
	accepted := stream.task()
	runner := aviary.given(string(accepted.ID))
	runner.report(started("harness-session-1"))
	runner.report(said("one "))
	if working, first := stream.status(), stream.chunk(); working.State != a2a.TaskStateWorking || first.Append {
		t.Errorf("the stream went on with the status %+v and the chunk %+v", working, first)
	}

	if err := aviary.log.Expire(context.Background(), uuid.MustParse(string(accepted.ID)), 0); err != nil {
		t.Fatal(err)
	}
	runner.report(said("two"))
	if again := stream.status(); again.State != a2a.TaskStateWorking {
		t.Errorf("status of the turn whose events follow again = %+v", again)
	}
	if replaced := stream.chunk(); replaced.Append || !slices.Equal(texts(replaced.Artifact.Parts), []string{"one "}) {
		t.Errorf("first chunk again = %+v, artifact %+v", replaced, replaced.Artifact)
	}
	if next := stream.chunk(); !next.Append || !slices.Equal(texts(next.Artifact.Parts), []string{"two"}) {
		t.Errorf("next chunk = %+v, artifact %+v", next, next.Artifact)
	}
	runner.report(finished("end_turn", nil))
	if done := stream.status(); done.State != a2a.TaskStateCompleted {
		t.Errorf("last status = %+v", done)
	}
	if err := stream.over(); err != nil {
		t.Errorf("the stream ended with %v", err)
	}
}

// A Supervisor that stops ends its streams. The tasks go on, and a client
// subscribes to them again at another Supervisor.
func TestStoppingSupervisorEndsStreams(t *testing.T) {
	t.Parallel()
	// The other Supervisor finds the turn when it sweeps.
	aviary := install(t, func(config *driver.Config) { config.Sweep = 100 * time.Millisecond })
	stopping := aviary.supervisor()
	agent := stopping.agent(stopping.project(), `{"harness": "opencode"}`)
	ctx := context.Background()

	stream := receiving(t, stopping.remote(agent, a2a.TransportProtocolHTTPJSON).SendStreamingMessage(ctx, &a2a.SendMessageRequest{Message: saying("", "hello")}))
	accepted := stream.task()
	runner := aviary.given(string(accepted.ID))
	runner.report(started("harness-session-1"))
	runner.report(said("one "))
	if working, first := stream.status(), stream.chunk(); working.State != a2a.TaskStateWorking || first.Append {
		t.Errorf("the stream went on with the status %+v and the chunk %+v", working, first)
	}
	// Started after the dispatch, so that the stopping Supervisor follows
	// the turn.
	other := aviary.supervisor()
	stopping.stop()
	if err := stream.over(); err != nil {
		t.Errorf("the stream of the stopped Supervisor ended with %v", err)
	}

	again := receiving(t, other.remote(agent, a2a.TransportProtocolHTTPJSON).SubscribeToTask(ctx, &a2a.SubscribeToTaskRequest{ID: accepted.ID}))
	if current := again.task(); current.Status.State != a2a.TaskStateWorking || len(current.Artifacts) != 1 ||
		!slices.Equal(texts(current.Artifacts[0].Parts), []string{"one "}) {
		t.Errorf("the stream of the other Supervisor began with the task %+v, artifacts %+v", current, current.Artifacts)
	}
	runner.report(said("two"))
	runner.report(finished("end_turn", nil))
	if next := again.chunk(); !next.Append || !slices.Equal(texts(next.Artifact.Parts), []string{"two"}) {
		t.Errorf("chunk = %+v, artifact %+v", next, next.Artifact)
	}
	if done := again.status(); done.State != a2a.TaskStateCompleted {
		t.Errorf("last status = %+v", done)
	}
	if err := again.over(); err != nil {
		t.Errorf("the stream ended with %v", err)
	}
}

// A task is cancelled by cancelling its turn: a queued turn ends at once,
// and a running one once its harness has stopped.
func TestCancelledTask(t *testing.T) {
	t.Parallel()
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			aviary := install(t)
			aviary.service.Room(1)
			s := aviary.supervisor()
			project := s.project()
			agent, other := s.agent(project, `{"harness": "opencode"}`), s.agent(project, `{"harness": "opencode"}`)
			remote := s.remote(agent, binding)
			ctx := context.Background()

			running := tell(t, remote, saying("", "one"))
			runner := aviary.given(string(running.ID))
			runner.report(started("harness-session-1"))
			runner.report(said("Let me"))
			// With no room for its sandbox, the second turn waits in the queue.
			// It ends at once, and so does its stream.
			queued := tell(t, remote, saying("", "two"))
			waiting := receiving(t, remote.SubscribeToTask(ctx, &a2a.SubscribeToTaskRequest{ID: queued.ID}))
			if submitted := waiting.task(); submitted.Status.State != a2a.TaskStateSubmitted {
				t.Errorf("the stream of the queued task began with the status %+v", submitted.Status)
			}
			if cancelled, err := remote.CancelTask(ctx, &a2a.CancelTaskRequest{ID: queued.ID}); err != nil ||
				cancelled.ID != queued.ID || cancelled.Status.State != a2a.TaskStateCanceled || len(cancelled.History) != 1 {
				t.Errorf("cancel the queued task: %+v, %v", cancelled, err)
			}
			if last := waiting.status(); last.State != a2a.TaskStateCanceled {
				t.Errorf("last status of the queued task's stream = %+v", last)
			}
			if err := waiting.over(); err != nil {
				t.Errorf("the stream of the queued task ended with %v", err)
			}

			// The request to cancel a running task is answered once the turn
			// has ended, and the task's streams end with it.
			stream := receiving(t, remote.SubscribeToTask(ctx, &a2a.SubscribeToTaskRequest{ID: running.ID}))
			stream.task()
			type answer struct {
				task *a2a.Task
				err  error
			}
			answered := make(chan answer, 1)
			go func() {
				cancelled, err := remote.CancelTask(ctx, &a2a.CancelTaskRequest{ID: running.ID})
				answered <- answer{cancelled, err}
			}()
			runner.cancelled()
			select {
			case early := <-answered:
				t.Fatalf("the request was answered with %+v before the turn ended: %v", early.task, early.err)
			case <-time.After(50 * time.Millisecond):
			}
			runner.report(finished("cancelled", nil))
			select {
			case late := <-answered:
				if late.err != nil || late.task.ID != running.ID || late.task.Status.State != a2a.TaskStateCanceled ||
					len(late.task.Artifacts) != 1 || late.task.Artifacts[0].Parts[0].Text() != "Let me" {
					t.Errorf("cancel the running task: %+v, %v", late.task, late.err)
				}
			case <-time.After(patience):
				t.Fatal("the request was not answered after the turn ended")
			}
			if last := stream.status(); last.State != a2a.TaskStateCanceled {
				t.Errorf("last status of the cancelled task's stream = %+v", last)
			}
			if err := stream.over(); err != nil {
				t.Errorf("the stream of the cancelled task ended with %v", err)
			}

			// A cancelled task stays cancelled, and a task that ended
			// otherwise cannot be cancelled.
			if again, err := remote.CancelTask(ctx, &a2a.CancelTaskRequest{ID: running.ID}); err != nil || again.Status.State != a2a.TaskStateCanceled {
				t.Errorf("cancel the cancelled task: %+v, %v", again, err)
			}
			done := tell(t, remote, saying(running.ContextID, "three"))
			s.run(string(done.ID), "Done.")
			foreign := tell(t, s.remote(other, binding), saying("", "hello"))
			for what, row := range map[string]struct {
				id      a2a.TaskID
				refusal error
			}{
				"a completed task":           {done.ID, a2a.ErrTaskNotCancelable},
				"a task that does not exist": {"0193a8b0-0000-7000-8000-000000000001", a2a.ErrTaskNotFound},
				"another agent's task":       {foreign.ID, a2a.ErrTaskNotFound},
			} {
				code := map[string]string{"a completed task": "turn_ended"}[what]
				if _, err := remote.CancelTask(ctx, &a2a.CancelTaskRequest{ID: row.id}); !errors.Is(err, row.refusal) || codeOf(err) != code {
					t.Errorf("cancel %s: %v with the code %q, want %v with %q", what, err, codeOf(err), row.refusal, code)
				}
			}
			if state := task(t, remote, done.ID).Status.State; state != a2a.TaskStateCompleted {
				t.Errorf("the completed task is %s after the request to cancel it", state)
			}
		})
	}
}

// The tasks of a context are listed newest first, a page at a time: all of
// them, or those in a state or with a status after a time.
func TestListedTasks(t *testing.T) {
	t.Parallel()
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			aviary := install(t)
			s := aviary.supervisor()
			project := s.project()
			agent, other := s.agent(project, `{"harness": "opencode"}`), s.agent(project, `{"harness": "opencode"}`)
			remote := s.remote(agent, binding)
			ctx := context.Background()

			// Three completed turns, a failed one and a running one.
			first := tell(t, remote, saying("", "one"))
			s.run(string(first.ID), "One.")
			within := first.ContextID
			second := tell(t, remote, saying(within, "two"))
			s.run(string(second.ID), "Two.")
			third := tell(t, remote, saying(within, "three"))
			s.run(string(third.ID), "Three.")
			fourth := tell(t, remote, saying(within, "four"))
			runner := aviary.given(string(fourth.ID))
			runner.report(started("harness-session"))
			runner.report(failed("harness_error", "the model refused the request"))
			fifth := tell(t, remote, saying(within, "five"))
			runner = aviary.given(string(fifth.ID))
			runner.report(started("harness-session"))
			runner.report(said("Five"))

			list := func(request a2a.ListTasksRequest) *a2a.ListTasksResponse {
				t.Helper()
				if request.ContextID == "" {
					request.ContextID = within
				}
				listed, err := remote.ListTasks(ctx, &request)
				if err != nil {
					t.Fatalf("list %+v: %v", request, err)
				}
				if listed.Tasks == nil {
					t.Errorf("list %+v: tasks is null, want a list", request)
				}
				return listed
			}
			ids := func(tasks ...*a2a.Task) []a2a.TaskID {
				ids := []a2a.TaskID{}
				for _, task := range tasks {
					ids = append(ids, task.ID)
				}
				return ids
			}
			// is reports whether the page has the tasks, of total in all,
			// and whether another follows it.
			is := func(page *a2a.ListTasksResponse, total int, more bool, tasks ...*a2a.Task) bool {
				return slices.Equal(ids(page.Tasks...), ids(tasks...)) && page.TotalSize == total && (page.NextPageToken != "") == more
			}

			// By default, the tasks have their history and no artifacts.
			all := list(a2a.ListTasksRequest{})
			if !is(all, 5, false, fifth, fourth, third, second, first) || all.PageSize != 50 {
				t.Errorf("tasks = %v of %d in pages of %d, next %q", ids(all.Tasks...), all.TotalSize, all.PageSize, all.NextPageToken)
			}
			for _, listed := range all.Tasks {
				if listed.ContextID != within || len(listed.History) != 1 || listed.Artifacts != nil || listed.Status.Timestamp == nil {
					t.Errorf("listed task = %+v, history %+v", listed, listed.History)
				}
			}
			if states := []a2a.TaskState{all.Tasks[0].Status.State, all.Tasks[1].Status.State, all.Tasks[2].Status.State}; !slices.Equal(states,
				[]a2a.TaskState{a2a.TaskStateWorking, a2a.TaskStateFailed, a2a.TaskStateCompleted}) {
				t.Errorf("states of the newest tasks = %v", states)
			}
			none := 0
			with := list(a2a.ListTasksRequest{IncludeArtifacts: true, HistoryLength: &none, PageSize: 2})
			if !is(with, 5, true, fifth, fourth) || with.PageSize != 2 || len(with.Tasks[0].History) != 0 ||
				len(with.Tasks[0].Artifacts) != 1 || with.Tasks[0].Artifacts[0].Parts[0].Text() != "Five" || len(with.Tasks[1].Artifacts) != 0 {
				t.Errorf("tasks with artifacts = %v of %d, artifacts %+v, history %+v", ids(with.Tasks...), with.TotalSize, with.Tasks[0].Artifacts, with.Tasks[0].History)
			}

			// A page names the next one, until the last.
			next := list(a2a.ListTasksRequest{PageSize: 2, PageToken: with.NextPageToken, IncludeArtifacts: true})
			if !is(next, 5, true, third, second) || next.Tasks[0].Artifacts[0].Parts[0].Text() != "Three." {
				t.Errorf("second page = %v of %d, next %q", ids(next.Tasks...), next.TotalSize, next.NextPageToken)
			}
			if last := list(a2a.ListTasksRequest{PageSize: 2, PageToken: next.NextPageToken}); !is(last, 5, false, first) {
				t.Errorf("last page = %v of %d, next %q", ids(last.Tasks...), last.TotalSize, last.NextPageToken)
			}
			if exact := list(a2a.ListTasksRequest{PageSize: 5}); !is(exact, 5, false, fifth, fourth, third, second, first) {
				t.Errorf("page of all the tasks = %v of %d, next %q", ids(exact.Tasks...), exact.TotalSize, exact.NextPageToken)
			}

			// The tasks in a state are counted and paged alone.
			completed := list(a2a.ListTasksRequest{Status: a2a.TaskStateCompleted, PageSize: 2})
			if !is(completed, 3, true, third, second) {
				t.Errorf("completed tasks = %v of %d, next %q", ids(completed.Tasks...), completed.TotalSize, completed.NextPageToken)
			}
			if rest := list(a2a.ListTasksRequest{Status: a2a.TaskStateCompleted, PageSize: 2, PageToken: completed.NextPageToken}); !is(rest, 3, false, first) {
				t.Errorf("completed tasks of the second page = %v of %d, next %q", ids(rest.Tasks...), rest.TotalSize, rest.NextPageToken)
			}
			if exact := list(a2a.ListTasksRequest{Status: a2a.TaskStateCompleted, PageSize: 3}); !is(exact, 3, false, third, second, first) {
				t.Errorf("page of all the completed tasks = %v of %d, next %q", ids(exact.Tasks...), exact.TotalSize, exact.NextPageToken)
			}
			if working := list(a2a.ListTasksRequest{Status: a2a.TaskStateWorking}); !is(working, 1, false, fifth) {
				t.Errorf("working tasks = %v of %d", ids(working.Tasks...), working.TotalSize)
			}
			if submitted := list(a2a.ListTasksRequest{Status: a2a.TaskStateSubmitted}); !is(submitted, 0, false) {
				t.Errorf("submitted tasks = %v of %d", ids(submitted.Tasks...), submitted.TotalSize)
			}

			// So are the tasks whose status is later than a time, which is
			// one that a status told.
			since := all.Tasks[3].Status.Timestamp
			if later := list(a2a.ListTasksRequest{StatusTimestampAfter: since, PageSize: 2}); !is(later, 3, true, fifth, fourth) {
				t.Errorf("tasks after the second = %v of %d, next %q", ids(later.Tasks...), later.TotalSize, later.NextPageToken)
			}
			if later := list(a2a.ListTasksRequest{StatusTimestampAfter: since, Status: a2a.TaskStateCompleted}); !is(later, 1, false, third) {
				t.Errorf("completed tasks after the second = %v of %d", ids(later.Tasks...), later.TotalSize)
			}
			if latest := list(a2a.ListTasksRequest{StatusTimestampAfter: all.Tasks[0].Status.Timestamp}); !is(latest, 0, false) {
				t.Errorf("tasks after the newest = %v of %d", ids(latest.Tasks...), latest.TotalSize)
			}

			// A context that is not the agent's has no tasks.
			foreign := tell(t, s.remote(other, binding), saying("", "hello"))
			for what, context := range map[string]string{
				"another agent's context":       foreign.ContextID,
				"a context that does not exist": "0193a8b0-0000-7000-8000-000000000001",
				"a malformed context":           "the-first-one",
			} {
				if listed := list(a2a.ListTasksRequest{ContextID: context}); !is(listed, 0, false) {
					t.Errorf("tasks of %s = %v of %d", what, ids(listed.Tasks...), listed.TotalSize)
				}
			}
			for what, row := range map[string]struct {
				request a2a.ListTasksRequest
				refusal error
			}{
				"the tasks of every context": {a2a.ListTasksRequest{}, a2a.ErrUnsupportedOperation},
				"a page of 101 tasks":        {a2a.ListTasksRequest{ContextID: within, PageSize: 101}, a2a.ErrInvalidParams},
				"a page of -1 tasks":         {a2a.ListTasksRequest{ContextID: within, PageSize: -1}, a2a.ErrInvalidParams},
				"a malformed page token":     {a2a.ListTasksRequest{ContextID: within, PageToken: "the-next-one"}, a2a.ErrInvalidParams},
				"the page before the first":  {a2a.ListTasksRequest{ContextID: within, PageToken: "0"}, a2a.ErrInvalidParams},
			} {
				if _, err := remote.ListTasks(ctx, &row.request); !errors.Is(err, row.refusal) {
					t.Errorf("list %s: %v, want %v", what, err, row.refusal)
				}
			}
		})
	}
}

// A turn whose harness asks a person for an approval is a task that requires
// input. Its streams end there, and a message to the task answers the
// request: with a structured input, or with the ID or the name of an option.
func TestTaskThatWaitsForAnApproval(t *testing.T) {
	t.Parallel()
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			aviary := install(t)
			s := aviary.supervisor()
			remote := s.remote(s.agent(s.project(), `{"harness": "opencode"}`), binding)
			ctx := context.Background()

			accepted := tell(t, remote, saying("", "clean up"))
			runner := aviary.given(string(accepted.ID))
			runner.report(started("harness-session-1"))
			runner.report(said("Let me clean up."))
			stream := receiving(t, remote.SubscribeToTask(ctx, &a2a.SubscribeToTaskRequest{ID: accepted.ID}))
			working := stream.task()
			if working.Status.State != a2a.TaskStateWorking {
				t.Fatalf("the stream began with the status %+v", working.Status)
			}

			// The stream ends where the task waits for a person.
			runner.report(asks("1", "rm -r build"))
			asked := stream.status()
			if asked.State != a2a.TaskStateInputRequired || asked.Message == nil {
				t.Fatalf("status of the task whose harness asks = %+v", asked)
			}
			if err := stream.over(); err != nil {
				t.Errorf("the stream of the task that waits ended with %v", err)
			}
			waiting := task(t, remote, accepted.ID)
			request, err := structuredinput.PendingRequest(waiting)
			if err != nil || request == nil || request.ID != "1" {
				t.Fatalf("the task that waits asks for %+v: %v", request, err)
			}
			message := waiting.Status.Message
			if waiting.Status.Timestamp == nil || !waiting.Status.Timestamp.After(*working.Status.Timestamp) || message.ID == "" || message.ID != asked.Message.ID ||
				message.Role != a2a.MessageRoleAgent || !slices.Contains(message.Extensions, structuredinput.URI) ||
				!strings.Contains(message.Parts[0].Text(), "rm -r build") || !strings.Contains(message.Parts[0].Text(), "Once, Never") {
				t.Errorf("status of the task that waits = %+v, message %+v, text %q", waiting.Status, message, message.Parts[0].Text())
			}
			if call, isData := message.Parts[1].Data().(map[string]any); !isData || call["toolCall"].(map[string]any)["title"] != "rm -r build" {
				t.Errorf("the status message tells the tool call as %+v", message.Parts[1].Data())
			}
			if option := request.Schema.Properties["option"]; len(request.Schema.Required) != 1 || option == nil || len(option.OneOf) != 2 ||
				*option.OneOf[0].Const != "once" || option.OneOf[0].Title != "Once" || *option.OneOf[1].Const != "never" {
				t.Errorf("schema of the answer = %+v", request.Schema)
			}
			// What the agent said until then is the task's.
			if len(waiting.Artifacts) != 1 || waiting.Artifacts[0].Parts[0].Text() != "Let me clean up." {
				t.Errorf("artifacts of the task that waits = %+v", waiting.Artifacts)
			}
			// A stream of a task that waits is the task alone.
			late := receiving(t, remote.SubscribeToTask(ctx, &a2a.SubscribeToTaskRequest{ID: accepted.ID}))
			if current := late.task(); current.Status.State != a2a.TaskStateInputRequired {
				t.Errorf("the stream of the task that waits began with the status %+v", current.Status)
			}
			if err := late.over(); err != nil {
				t.Errorf("the stream of the task that waits ended with %v", err)
			}
			// The task is listed as one that requires input, since it asked.
			for what, row := range map[string]struct {
				request a2a.ListTasksRequest
				listed  int
			}{
				"tasks that require input":            {a2a.ListTasksRequest{Status: a2a.TaskStateInputRequired}, 1},
				"working tasks":                       {a2a.ListTasksRequest{Status: a2a.TaskStateWorking}, 0},
				"tasks after the turn started":        {a2a.ListTasksRequest{StatusTimestampAfter: working.Status.Timestamp}, 1},
				"tasks after the harness asked":       {a2a.ListTasksRequest{StatusTimestampAfter: waiting.Status.Timestamp}, 0},
				"tasks, with or without their status": {a2a.ListTasksRequest{}, 1},
			} {
				row.request.ContextID = accepted.ContextID
				listed, err := remote.ListTasks(ctx, &row.request)
				if err != nil || len(listed.Tasks) != row.listed || listed.TotalSize != row.listed {
					t.Errorf("%s: %d of %d, %v; want %d", what, len(listed.Tasks), listed.TotalSize, err, row.listed)
				}
				if err == nil && len(listed.Tasks) == 1 && listed.Tasks[0].Status.State != a2a.TaskStateInputRequired {
					t.Errorf("%s: the task is listed as %s", what, listed.Tasks[0].Status.State)
				}
			}

			// An answer that chooses none of the options is not taken, and the
			// task asks again.
			reply := func(data any) *a2a.Message {
				t.Helper()
				reply, err := structuredinput.NewResponse(waiting, request, data)
				if err != nil {
					t.Fatal(err)
				}
				return reply
			}
			typed := func(text string) *a2a.Message {
				typed := saying(accepted.ContextID, text)
				typed.TaskID = accepted.ID
				return typed
			}
			other, err := structuredinput.NewResponse(waiting, &structuredinput.Request{ID: "2"}, map[string]any{"option": "once"})
			if err != nil {
				t.Fatal(err)
			}
			for what, refused := range map[string]*a2a.Message{
				"text that is no option":         typed("maybe"),
				"an option that was not offered": reply(map[string]any{"option": "always"}),
				"an input without an option":     reply(map[string]any{"choice": "once"}),
				"an answer to another request":   other,
			} {
				result, err := remote.SendMessage(ctx, &a2a.SendMessageRequest{Message: refused})
				again, isTask := result.(*a2a.Task)
				if err != nil || !isTask || again.Status.State != a2a.TaskStateInputRequired || again.Status.Message == nil ||
					!strings.Contains(again.Status.Message.Parts[0].Text(), "The answer was not taken") {
					t.Errorf("%s was answered with %+v: %v", what, result, err)
					continue
				}
				if pending, err := structuredinput.PendingRequest(again); err != nil || pending == nil || pending.ID != "1" {
					t.Errorf("%s: the task asks again for %+v: %v", what, pending, err)
				}
			}
			if invalid, err := remote.SendMessage(ctx, &a2a.SendMessageRequest{Message: reply(map[string]any{"choice": "once"})}); err != nil {
				t.Error(err)
			} else if told, err := structuredinput.ParseValidationOutput(invalid.(*a2a.Task).Status.Message); err != nil || told == nil || told.Valid {
				t.Errorf("an input that the schema refuses is told as %+v: %v", told, err)
			}
			elsewhere := typed("once")
			elsewhere.ContextID = "0193a8b0-0000-7000-8000-000000000001"
			if _, err := remote.SendMessage(ctx, &a2a.SendMessageRequest{Message: elsewhere}); !errors.Is(err, a2a.ErrInvalidParams) {
				t.Errorf("an answer in another context: %v, want %v", err, a2a.ErrInvalidParams)
			}

			// A structured input answers the request. The response waits
			// until the turn has ended or asks again.
			type answer struct {
				task a2a.SendMessageResult
				err  error
			}
			sent := make(chan answer, 1)
			go func() {
				result, err := remote.SendMessage(ctx, &a2a.SendMessageRequest{Message: reply(map[string]any{"option": "once"})})
				sent <- answer{result, err}
			}()
			if id, option := runner.answer(); id != "1" || option != "once" {
				t.Errorf("the harness was answered %s to the request %s, want once to 1", option, id)
			}
			// The request has its answer, so the task waits for none.
			if _, err := remote.SendMessage(ctx, &a2a.SendMessageRequest{Message: typed("never")}); !errors.Is(err, a2a.ErrUnsupportedOperation) {
				t.Errorf("a second answer: %v, want %v", err, a2a.ErrUnsupportedOperation)
			}
			runner.report(answered("1", "selected", "once"))
			if state := task(t, remote, accepted.ID).Status.State; state != a2a.TaskStateWorking {
				t.Errorf("the task whose request is answered is %s", state)
			}
			select {
			case early := <-sent:
				t.Fatalf("the answer was answered with %+v before the turn ended or asked again: %v", early.task, early.err)
			case <-time.After(50 * time.Millisecond):
			}
			runner.report(asks("2", "rm -r dist"))
			select {
			case got := <-sent:
				again, isTask := got.task.(*a2a.Task)
				if got.err != nil || !isTask || again.Status.State != a2a.TaskStateInputRequired {
					t.Fatalf("the answer was answered with %+v: %v", got.task, got.err)
				}
				if next, err := structuredinput.PendingRequest(again); err != nil || next == nil || next.ID != "2" {
					t.Errorf("the task asks next for %+v: %v", next, err)
				}
			case <-time.After(patience):
				t.Fatal("the answer was not answered after the harness asked again")
			}

			// The name of an option answers too, and the stream of the
			// answer goes on with the task.
			following := receiving(t, remote.SendStreamingMessage(ctx, &a2a.SendMessageRequest{Message: typed(" never ")}))
			if current := following.task(); current.ID != accepted.ID || current.Status.State != a2a.TaskStateWorking || len(current.Artifacts) != 1 {
				t.Errorf("the stream of the answer began with the task %+v", current)
			}
			if id, option := runner.answer(); id != "2" || option != "never" {
				t.Errorf("the harness was answered %s to the request %s, want never to 2", option, id)
			}
			runner.report(answered("2", "selected", "never"))
			runner.report(said("Kept."))
			if next := following.chunk(); !next.Append || !slices.Equal(texts(next.Artifact.Parts), []string{"\n\nKept."}) {
				t.Errorf("chunk = %+v, artifact %+v", next, next.Artifact)
			}
			runner.report(finished("end_turn", nil))
			if done := following.status(); done.State != a2a.TaskStateCompleted {
				t.Errorf("last status = %+v", done)
			}
			if err := following.over(); err != nil {
				t.Errorf("the stream of the answer ended with %v", err)
			}
			// A task that has ended takes no answer.
			if _, err := remote.SendMessage(ctx, &a2a.SendMessageRequest{Message: typed("once")}); !errors.Is(err, a2a.ErrUnsupportedOperation) || codeOf(err) != "turn_ended" {
				t.Errorf("an answer to the task that has ended: %v with the code %q, want %v with turn_ended", err, codeOf(err), a2a.ErrUnsupportedOperation)
			}
		})
	}
}

// A task that waits for an approval is cancelled as any other.
func TestCancelledTaskThatWaitsForAnApproval(t *testing.T) {
	t.Parallel()
	aviary := install(t)
	s := aviary.supervisor()
	remote := s.remote(s.agent(s.project(), `{"harness": "opencode"}`), a2a.TransportProtocolJSONRPC)
	ctx := context.Background()

	accepted := tell(t, remote, saying("", "clean up"))
	runner := aviary.given(string(accepted.ID))
	runner.report(started("harness-session-1"))
	runner.report(asks("1", "rm -r build"))
	cancelled := make(chan *a2a.Task, 1)
	go func() {
		task, err := remote.CancelTask(ctx, &a2a.CancelTaskRequest{ID: accepted.ID})
		if err != nil {
			t.Error(err)
		}
		cancelled <- task
	}()
	runner.cancelled()
	runner.report(answered("1", "cancelled", ""))
	runner.report(finished("cancelled", nil))
	select {
	case task := <-cancelled:
		if task == nil || task.Status.State != a2a.TaskStateCanceled {
			t.Errorf("the cancelled task = %+v", task)
		}
	case <-time.After(patience):
		t.Fatal("the request to cancel was not answered")
	}
}

// A turn's runner is told whether the sender of the turn's message shows the
// surfaces that the agent draws. The clients of the API's own messages do,
// and the sender of a message over A2A does not.
func TestWhoShowsSurfaces(t *testing.T) {
	t.Parallel()
	aviary := install(t)
	s := aviary.supervisor()
	agent := s.agent(s.project(), `{"harness": "opencode"}`)
	if sent := s.send(s.create("/v1/agents/"+agent+"/sessions", ""), "hello"); !aviary.given(sent.ID).Surfaces {
		t.Error("the runner of a message to the session was told that its sender shows no surfaces")
	}
	accepted := tell(t, s.remote(agent, a2a.TransportProtocolJSONRPC), saying("", "hello"))
	if aviary.given(string(accepted.ID)).Surfaces {
		t.Error("the runner of a message over A2A was told that its sender shows surfaces")
	}
}

// A request that is larger than a message over A2A may be is not read.
func TestMessageThatIsTooLarge(t *testing.T) {
	t.Parallel()
	aviary := install(t, func(config *driver.Config) { config.MaxMessageBytes = 4096 })
	s := aviary.supervisor()
	agent := s.agent(s.project(), `{"harness": "opencode"}`)
	at := &a2a.SendMessageConfig{ReturnImmediately: true}
	for _, binding := range bindings {
		remote := s.remote(agent, binding)
		fits, err := remote.SendMessage(context.Background(), &a2a.SendMessageRequest{Message: saying("", strings.Repeat("a", 2048)), Config: at})
		if accepted, isTask := fits.(*a2a.Task); err != nil || !isTask {
			t.Fatalf("%s: a message of 2048 bytes: %+v, %v", binding, fits, err)
		} else {
			aviary.given(string(accepted.ID))
		}
		_, err = remote.SendMessage(context.Background(), &a2a.SendMessageRequest{Message: saying("", strings.Repeat("a", 8192)), Config: at})
		if !errors.Is(err, a2a.ErrParseError) {
			t.Errorf("%s: a message of 8192 bytes: %v, want %v", binding, err, a2a.ErrParseError)
		}
	}
	if given := aviary.service.Given(); len(given) != len(bindings) {
		t.Errorf("runners were given %v, want the messages that fit", given)
	}
}

// A message over A2A carries files: it has them in it, names attachments of
// its context by their addresses, or names files elsewhere, which the agent
// is given as links.
func TestMessageWithFiles(t *testing.T) {
	t.Parallel()
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			attachments, _ := attaching(t)
			aviary := install(t, attachments, func(config *driver.Config) { config.MaxMessageBytes = 4 << 20 })
			s := aviary.supervisor()
			agent := s.agent(s.project(), `{"harness": "opencode"}`)
			remote := s.remote(agent, binding)
			ctx := context.Background()
			at := &a2a.SendMessageConfig{ReturnImmediately: true}
			in := func(name, mediaType, content string) *a2a.Part {
				part := a2a.NewRawPart([]byte(content))
				part.Filename, part.MediaType = name, mediaType
				return part
			}
			named := func(address, name, mediaType string) *a2a.Part {
				part := a2a.NewFileURLPart(a2a.URL(address), mediaType)
				part.Filename = name
				return part
			}
			served := s.api + "/v1/attachments/"

			// The files that a message has in it become attachments of its
			// session, which the sandbox has before the turn. Its text parts
			// are one text.
			elsewhere := named("https://files.example.com/reports/q3.pdf?version=2", "Third quarter.pdf", "application/pdf")
			accepted := tell(t, remote, a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("look"),
				in("notes.txt", "text/plain; charset=utf-8", "to do"), in("", "", "\x00\x01"), elsewhere, a2a.NewTextPart("closely")))
			runner := aviary.given(string(accepted.ID))
			if got, want := aviary.service.Home(runner.Sandbox).Files(), map[string]string{"1/notes.txt": "to do", "1/file": "\x00\x01"}; !maps.Equal(got, want) {
				t.Errorf("files of the home when the runner has the turn = %q, want %q", got, want)
			}
			if told := []string{"1/notes.txt", "1/file"}; runner.Text != "look\n\nclosely" || !slices.Equal(runner.Files, told) ||
				len(runner.Links) != 1 || runner.Links[0].URL != string(elsewhere.URL()) || runner.Links[0].Name != "Third quarter.pdf" {
				t.Errorf("the runner is told of the text %q, the files %q and the links %+v", runner.Text, runner.Files, runner.Links)
			}
			// The task tells its message with the files where they are read.
			sent := accepted.History[0].Parts
			if len(sent) != 4 || sent[0].Text() != "look\n\nclosely" ||
				!strings.HasPrefix(string(sent[1].URL()), served) || sent[1].Filename != "notes.txt" || sent[1].MediaType != "text/plain" ||
				!strings.HasPrefix(string(sent[2].URL()), served) || sent[2].Filename != "file" || sent[2].MediaType != "application/octet-stream" ||
				sent[3].URL() != elsewhere.URL() || sent[3].Filename != "Third quarter.pdf" || sent[3].MediaType != "application/pdf" {
				t.Fatalf("the task tells its message as %+v", sent)
			}
			notes := strings.TrimPrefix(string(sent[1].URL()), served)
			if status, _, content := s.download(notes); status != http.StatusOK || content != "to do" {
				t.Errorf("the address of the message's file serves %d %q", status, content)
			}
			if read := task(t, remote, accepted.ID).History[0].Parts; len(read) != 4 || read[1].URL() != sent[1].URL() {
				t.Errorf("the task that is read tells its message as %+v", read)
			}
			runner.report(started("harness-session"))
			runner.report(finished("end_turn", nil))

			// A message names an attachment of its context by the address at
			// which the attachment is read, or by the address's path alone,
			// and may carry only files.
			uploaded, pathed := s.attach(accepted.ContextID, "more.txt", "more"), s.attach(accepted.ContextID, "last.txt", "last")
			next := a2a.NewMessage(a2a.MessageRoleUser, named(served+uploaded.ID, "", ""), named("/v1/attachments/"+pathed.ID, "", ""))
			next.ContextID = accepted.ContextID
			second := tell(t, remote, next)
			runner = aviary.given(string(second.ID))
			if told := []string{"2/more.txt", "2/last.txt"}; runner.Text != "" || !slices.Equal(runner.Files, told) || len(runner.Links) != 0 {
				t.Errorf("the runner is told of the text %q, the files %q and the links %+v", runner.Text, runner.Files, runner.Links)
			}
			if sent := second.History[0].Parts; len(sent) != 2 || string(sent[0].URL()) != served+uploaded.ID || sent[0].Filename != "more.txt" ||
				string(sent[1].URL()) != served+pathed.ID || sent[1].Filename != "last.txt" {
				t.Errorf("the task tells its message as %+v", sent)
			}
			runner.report(started("harness-session"))
			runner.report(finished("end_turn", nil))

			// What an agent does not take is refused, and starts nothing.
			another := tell(t, remote, saying("", "hello"))
			aviary.given(string(another.ID))
			foreign := s.attach(another.ContextID, "theirs.txt", "theirs")
			many := make([]*a2a.Part, 33)
			for i := range many {
				many[i] = named(fmt.Sprintf("https://files.example.com/%d.txt", i), "", "")
			}
			here := func(parts ...*a2a.Part) *a2a.Message {
				message := a2a.NewMessage(a2a.MessageRoleUser, parts...)
				message.ContextID = accepted.ContextID
				return message
			}
			for what, row := range map[string]struct {
				message *a2a.Message
				refusal error
			}{
				"more files than a message carries":                {here(in("a", "", "a"), in("b", "", "b"), in("c", "", "c"), in("d", "", "d")), a2a.ErrInvalidParams},
				"a file that is too large":                         {a2a.NewMessage(a2a.MessageRoleUser, in("large", "", strings.Repeat("a", 1<<20+1))), a2a.ErrInvalidParams},
				"more files elsewhere than a message names":        {here(many...), a2a.ErrInvalidParams},
				"a file at an address that is not http or https":   {here(named("ftp://files.example.com/a.txt", "", "")), a2a.ErrInvalidParams},
				"a file of this machine":                           {here(named("file:///etc/passwd", "", "")), a2a.ErrInvalidParams},
				"a file at an address without a host":              {here(named("https:a.txt", "", "")), a2a.ErrInvalidParams},
				"text that is too long":                            {here(a2a.NewTextPart(strings.Repeat("a", 1<<20+1))), a2a.ErrInvalidParams},
				"an attachment in a message that starts a context": {a2a.NewMessage(a2a.MessageRoleUser, named(served+uploaded.ID, "", "")), a2a.ErrInvalidParams},
				"an attachment that a message carries already":     {here(named(served+uploaded.ID, "", "")), a2a.ErrInvalidParams},
				"an attachment of another context":                 {here(named(served+foreign.ID, "", "")), a2a.ErrInvalidParams},
				"an attachment that does not exist":                {here(named(served+"0193a8b0-0000-7000-8000-000000000001", "", "")), a2a.ErrInvalidParams},
				"an attachment with the nil ID":                    {here(named(served+uuid.Nil.String(), "", "")), a2a.ErrInvalidParams},
				"a malformed address of an attachment":             {here(named(served+"the-first-one", "", "")), a2a.ErrInvalidParams},
				"a malformed path of an attachment":                {here(named("/v1/attachments/the-first-one", "", "")), a2a.ErrInvalidParams},
				"a path that is not an attachment's":               {here(named("/v1/sessions/"+accepted.ContextID, "", "")), a2a.ErrInvalidParams},
				"a message without parts":                          {here(), a2a.ErrInvalidParams},
				"data":                                             {here(a2a.NewDataPart(map[string]any{"text": "hello"})), a2a.ErrUnsupportedContentType},
			} {
				code := map[string]string{
					"more files than a message carries":                "too_many_attachments",
					"a file that is too large":                         "attachment_too_large",
					"an attachment in a message that starts a context": "unknown_attachment",
					"an attachment that a message carries already":     "unknown_attachment",
					"an attachment of another context":                 "unknown_attachment",
					"an attachment that does not exist":                "unknown_attachment",
					"an attachment with the nil ID":                    "unknown_attachment",
				}[what]
				if _, err := remote.SendMessage(ctx, &a2a.SendMessageRequest{Message: row.message, Config: at}); !errors.Is(err, row.refusal) || codeOf(err) != code {
					t.Errorf("%s: %v with the code %q, want %v with %q", what, err, codeOf(err), row.refusal, code)
				}
			}
			if given := aviary.service.Given(); len(given) != 3 {
				t.Errorf("runners were given %v, want the three turns that were accepted", given)
			}
			var listed struct{ Sessions []struct{ ID string } }
			if status, _ := s.request("GET", "/v1/agents/"+agent+"/sessions", "", &listed); status != http.StatusOK || len(listed.Sessions) != 2 {
				t.Errorf("the agent has the sessions %+v, want the two that the accepted messages started", listed.Sessions)
			}
		})
	}

	// An installation that takes no files in messages takes those elsewhere.
	aviary := install(t)
	s := aviary.supervisor()
	remote := s.remote(s.agent(s.project(), `{"harness": "opencode"}`), a2a.TransportProtocolJSONRPC)
	at := &a2a.SendMessageConfig{ReturnImmediately: true}
	in := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewRawPart([]byte("to do")))
	if _, err := remote.SendMessage(context.Background(), &a2a.SendMessageRequest{Message: in, Config: at}); !errors.Is(err, a2a.ErrUnsupportedContentType) || codeOf(err) != "attachments_disabled" {
		t.Errorf("a file in a message to an installation that takes none: %v with the code %q, want %v with attachments_disabled", err, codeOf(err), a2a.ErrUnsupportedContentType)
	}
	elsewhere := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewFileURLPart("https://files.example.com/a.txt", ""))
	if _, err := remote.SendMessage(context.Background(), &a2a.SendMessageRequest{Message: elsewhere, Config: at}); err != nil {
		t.Errorf("a file elsewhere in a message to an installation that takes no files: %v", err)
	}
}

// showing returns a message whose sender says, as the A2A extension of A2UI
// has it, that it shows the catalogs.
func showing(message *a2a.Message, version string, catalogs ...any) *a2a.Message {
	message.Metadata = map[string]any{"a2uiRendererCapabilities": map[string]any{version: map[string]any{"supportedCatalogIds": catalogs}}}
	return message
}

// An agent draws surfaces for a sender that shows them, which a message over
// A2A says in its metadata. A task tells each A2UI message of a surface as a
// part of a message of the agent: in its stream as the agent draws, and in
// its history.
func TestSurfacesOverA2A(t *testing.T) {
	t.Parallel()
	const basic, agents = "https://a2ui.org/specification/v1_0/catalogs/basic/catalog.json", "urn:aviary:a2ui:v1"
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			aviary := install(t)
			s := aviary.supervisor()
			remote := s.remote(s.agent(s.project(), `{"harness": "opencode"}`), binding)
			ctx := context.Background()
			// a2ui reports whether the part carries the A2UI message.
			a2ui := func(part *a2a.Part, message map[string]any) bool {
				return part.MediaType == "application/a2ui+json" && part.Metadata["mimeType"] == "application/a2ui+json" && reflect.DeepEqual(part.Data(), message)
			}

			stream := receiving(t, remote.SendStreamingMessage(ctx, &a2a.SendMessageRequest{Message: showing(saying("", "chart it"), "1.0", basic, agents)}))
			accepted := stream.task()
			runner := aviary.given(string(accepted.ID))
			if !runner.Surfaces {
				t.Error("the runner was told that the sender shows no surfaces")
			}
			runner.report(started("harness-session-1"))
			stream.status()
			created := map[string]any{"version": "1.0", "createSurface": map[string]any{"surfaceId": "figures", "catalogId": agents}}
			changed := map[string]any{"version": "1.0", "updateDataModel": map[string]any{"surfaceId": "figures", "path": "/runs", "value": 3.0}}
			runner.report(drew("figures", created))
			first := stream.status()
			if first.State != a2a.TaskStateWorking || first.Message == nil || first.Message.Role != a2a.MessageRoleAgent || first.Message.ID == "" ||
				!slices.Contains(first.Message.Extensions, "https://a2ui.org/a2a-extension/a2ui/v1.0") ||
				len(first.Message.Parts) != 1 || !a2ui(first.Message.Parts[0], created) {
				t.Fatalf("status of the task whose agent drew = %+v, message %+v", first, first.Message)
			}
			runner.report(said("Here."))
			stream.chunk()
			runner.report(drew("figures", changed))
			if second := stream.status(); second.Message == nil || second.Message.ID == first.Message.ID ||
				len(second.Message.Parts) != 1 || !a2ui(second.Message.Parts[0], changed) {
				t.Errorf("status of the task whose agent drew again = %+v, message %+v", second, second.Message)
			}

			// The task has the surface in its history: while its turn runs,
			// and afterwards.
			drawn := func(read *a2a.Task) *a2a.Message {
				t.Helper()
				if len(read.History) != 2 || read.History[0].Role != a2a.MessageRoleUser || read.History[1].Role != a2a.MessageRoleAgent ||
					len(read.History[1].Parts) != 2 || !a2ui(read.History[1].Parts[0], created) || !a2ui(read.History[1].Parts[1], changed) {
					t.Fatalf("history of the task = %+v", read.History)
				}
				return read.History[1]
			}
			working := drawn(task(t, remote, accepted.ID))
			runner.report(finished("end_turn", nil))
			if done := stream.status(); done.State != a2a.TaskStateCompleted {
				t.Errorf("last status = %+v", done)
			}
			if err := stream.over(); err != nil {
				t.Errorf("the stream ended with %v", err)
			}
			done := task(t, remote, accepted.ID)
			if kept := drawn(done); kept.ID == "" || kept.ID != working.ID || len(done.Artifacts) != 1 || done.Artifacts[0].Parts[0].Text() != "Here." {
				t.Errorf("the task that ended has the surface message %q, then %q, and the artifacts %+v", working.ID, kept.ID, done.Artifacts)
			}

			// A sender that does not say that it shows the agents' catalog
			// with A2UI 1.0 shows no surfaces.
			for what, message := range map[string]*a2a.Message{
				"a sender that says nothing":           saying("", "hello"),
				"a sender that shows another catalog":  showing(saying("", "hello"), "1.0", basic),
				"a sender that shows no catalog":       showing(saying("", "hello"), "1.0"),
				"a sender that shows it with A2UI 0.9": showing(saying("", "hello"), "0.9", agents),
			} {
				if aviary.given(string(tell(t, remote, message).ID)).Surfaces {
					t.Errorf("the runner of %s was told that the sender shows surfaces", what)
				}
			}
			malformed := saying("", "hello")
			malformed.Metadata = map[string]any{"a2uiRendererCapabilities": "all"}
			if aviary.given(string(tell(t, remote, malformed).ID)).Surfaces {
				t.Error("the runner of a sender whose capabilities are not an object was told that the sender shows surfaces")
			}
		})
	}
}

// acting returns the part that reports a person's action on a surface, as
// the A2A extension of A2UI has it.
func acting(action map[string]any) *a2a.Part {
	part := a2a.NewDataPart(map[string]any{"version": "1.0", "action": action})
	part.SetMeta("mimeType", "application/a2ui+json")
	return part
}

// A turn whose agent waits on a surface is a task that requires input. Its
// streams end there, and a message to the task answers on the surface: in
// words, or with the action of a button and the surface's data.
func TestTaskThatWaitsOnASurface(t *testing.T) {
	t.Parallel()
	const agents = "urn:aviary:a2ui:v1"
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			aviary := install(t)
			s := aviary.supervisor()
			remote := s.remote(s.agent(s.project(), `{"harness": "opencode"}`), binding)
			ctx := context.Background()

			stream := receiving(t, remote.SendStreamingMessage(ctx, &a2a.SendMessageRequest{Message: showing(saying("", "write to Kim"), "1.0", agents)}))
			accepted := stream.task()
			runner := aviary.given(string(accepted.ID))
			runner.report(started("harness-session-1"))
			working := stream.status()
			created := map[string]any{"version": "1.0", "createSurface": map[string]any{"surfaceId": "mail", "catalogId": agents}}
			runner.report(drew("mail", created))
			stream.status()

			// The stream ends where the task waits on the surface.
			runner.report(waitsOn("mail", "1"))
			asked := stream.status()
			if asked.State != a2a.TaskStateInputRequired || asked.Message == nil || len(asked.Message.Parts) != 2 ||
				!strings.Contains(asked.Message.Parts[0].Text(), `surface "mail"`) ||
				!reflect.DeepEqual(asked.Message.Parts[1].Data(), map[string]any{"surface": map[string]any{"id": "mail"}}) {
				t.Fatalf("status of the task that waits on a surface = %+v, message %+v", asked, asked.Message)
			}
			if err := stream.over(); err != nil {
				t.Errorf("the stream of the task that waits ended with %v", err)
			}
			waiting := task(t, remote, accepted.ID)
			if waiting.Status.State != a2a.TaskStateInputRequired || !waiting.Status.Timestamp.After(*working.Timestamp) ||
				waiting.Status.Message.ID != asked.Message.ID || len(waiting.History) != 2 {
				t.Errorf("the task that waits on a surface = %+v, history %+v", waiting.Status, waiting.History)
			}

			// A message that answers nothing on the surface is not taken, and
			// the task asks again.
			to := func(metadata map[string]any, parts ...*a2a.Part) *a2a.Message {
				message := a2a.NewMessage(a2a.MessageRoleUser, parts...)
				message.TaskID, message.Metadata = accepted.ID, metadata
				return message
			}
			pressed := func(surface, name string) map[string]any {
				return map[string]any{
					"name": name, "surfaceId": surface, "sourceComponentId": "send", "timestamp": "2026-12-01T10:00:00Z",
					"context": map[string]any{"body": "Hi Kim"}, "userMessage": "Send it now",
				}
			}
			for what, row := range map[string]struct {
				message *a2a.Message
				why     string
			}{
				"an action on another surface":       {to(nil, acting(pressed("chart", "send_now"))), "another surface"},
				"an action without a name":           {to(nil, acting(pressed("mail", ""))), "no name"},
				"two actions":                        {to(nil, acting(pressed("mail", "send_now")), acting(pressed("mail", "send_later"))), "more than one action"},
				"neither text nor an action":         {to(nil, a2a.NewDataPart(map[string]any{"body": "Hi Kim"})), "neither text nor an action"},
				"an action whose context is a list":  {to(nil, acting(map[string]any{"name": "send_now", "surfaceId": "mail", "context": []any{1}})), "not an object"},
				"an option of an approval, as input": {to(nil, a2a.NewDataPart(map[string]any{"option": "once"})), "neither text nor an action"},
			} {
				// An answer that is taken after all gets its response only
				// once the turn has gone on.
				within, cancel := context.WithTimeout(ctx, patience)
				result, err := remote.SendMessage(within, &a2a.SendMessageRequest{Message: row.message})
				cancel()
				again, isTask := result.(*a2a.Task)
				if err != nil || !isTask || again.Status.State != a2a.TaskStateInputRequired || again.Status.Message == nil ||
					!strings.Contains(again.Status.Message.Parts[0].Text(), "The answer was not taken") ||
					!strings.Contains(again.Status.Message.Parts[0].Text(), row.why) || !again.Status.Timestamp.Equal(*waiting.Status.Timestamp) {
					t.Errorf("%s was answered with %+v: %v", what, result, err)
				}
			}

			// The action of a button answers, with what the button says and
			// the data of the surface. The response waits until the turn has
			// ended or waits again.
			type answer struct {
				task a2a.SendMessageResult
				err  error
			}
			sent := make(chan answer, 1)
			go func() {
				model := map[string]any{"a2uiRendererDataModel": map[string]any{"version": "1.0", "surfaces": map[string]any{
					"mail": map[string]any{"body": "Hi Kim"}, "chart": map[string]any{"range": "week"},
				}}}
				result, err := remote.SendMessage(ctx, &a2a.SendMessageRequest{Message: to(model, acting(pressed("mail", "send_now")))})
				sent <- answer{result, err}
			}()
			request, heard := runner.heard()
			if want := `{"text": "Send it now", "action": {"name": "send_now", "context": {"body": "Hi Kim"}}, "data": {"body": "Hi Kim"}}`; request != "1" || !sameJSON(t, heard, want) {
				t.Errorf("the agent heard %s on the request %s, want %s on 1", heard, request, want)
			}
			runner.report(answeredOn("mail", "1", map[string]any{
				"text": "Send it now", "action": map[string]any{"name": "send_now", "context": map[string]any{"body": "Hi Kim"}}, "data": map[string]any{"body": "Hi Kim"},
			}))
			runner.report(waitsOn("mail", "2"))
			select {
			case got := <-sent:
				again, isTask := got.task.(*a2a.Task)
				if got.err != nil || !isTask || again.Status.State != a2a.TaskStateInputRequired {
					t.Fatalf("the answer was answered with %+v: %v", got.task, got.err)
				}
			case <-time.After(patience):
				t.Fatal("the answer was not answered after the agent waited again")
			}

			// A button that says nothing answers with the name of its action.
			tell(t, remote, to(nil, acting(map[string]any{"name": "send_later", "surfaceId": "mail"})))
			if request, heard := runner.heard(); request != "2" || !sameJSON(t, heard, `{"text": "send_later", "action": {"name": "send_later"}}`) {
				t.Errorf("the agent heard %s on the request %s, want the name of the action on 2", heard, request)
			}
			runner.report(answeredOn("mail", "2", map[string]any{"text": "send_later", "action": map[string]any{"name": "send_later"}}))
			runner.report(waitsOn("mail", "3"))

			// Words answer too, and the stream of the answer goes on with the
			// task.
			following := receiving(t, remote.SendStreamingMessage(ctx, &a2a.SendMessageRequest{Message: to(nil, a2a.NewTextPart(" Shorter, please. "))}))
			if current := following.task(); current.ID != accepted.ID || current.Status.State != a2a.TaskStateWorking {
				t.Errorf("the stream of the answer began with the task %+v", current)
			}
			if request, heard := runner.heard(); request != "3" || !sameJSON(t, heard, `{"text": "Shorter, please."}`) {
				t.Errorf("the agent heard %s on the request %s, want the words on 3", heard, request)
			}
			runner.report(answeredOn("mail", "3", map[string]any{"text": "Shorter, please."}))
			runner.report(said("Sent."))
			following.chunk()
			runner.report(finished("end_turn", nil))
			if done := following.status(); done.State != a2a.TaskStateCompleted {
				t.Errorf("last status = %+v", done)
			}
			if err := following.over(); err != nil {
				t.Errorf("the stream of the answer ended with %v", err)
			}

			// The task's history has the surface as the person left it, and
			// the answers, each the same message however often it is read.
			history := task(t, remote, accepted.ID).History
			if len(history) != 5 || history[1].Role != a2a.MessageRoleAgent || len(history[1].Parts) != 2 ||
				history[2].Role != a2a.MessageRoleUser || history[2].Parts[0].Text() != "Send it now" || len(history[2].Parts) != 2 ||
				history[3].Role != a2a.MessageRoleUser || history[3].Parts[0].Text() != "send_later" || len(history[3].Parts) != 2 ||
				history[4].Role != a2a.MessageRoleUser || len(history[4].Parts) != 1 || history[4].Parts[0].Text() != "Shorter, please." ||
				history[2].ID == "" || history[2].ID == history[3].ID || history[3].ID == history[4].ID {
				t.Fatalf("history of the task = %+v", history)
			}
			if again := task(t, remote, accepted.ID).History; len(again) != 5 || again[2].ID != history[2].ID || again[4].ID != history[4].ID {
				t.Errorf("the answers of the task that is read again = %+v, want the messages %s and %s", again, history[2].ID, history[4].ID)
			}
			left := map[string]any{"version": "1.0", "updateDataModel": map[string]any{"surfaceId": "mail", "path": "/", "value": map[string]any{"body": "Hi Kim"}}}
			if !reflect.DeepEqual(history[1].Parts[1].Data(), left) {
				t.Errorf("the surface was left as %+v, want %+v", history[1].Parts[1].Data(), left)
			}
			acted := map[string]any{"version": "1.0", "action": map[string]any{"name": "send_now", "surfaceId": "mail", "context": map[string]any{"body": "Hi Kim"}}}
			if part := history[2].Parts[1]; part.MediaType != "application/a2ui+json" || !reflect.DeepEqual(part.Data(), acted) {
				t.Errorf("the answer's action is told as %+v, want %+v", part.Data(), acted)
			}
		})
	}
}

// A message whose turn comes to wait for a person is answered with the task
// as it is then, which requires input: for an approval, or on a surface.
func TestMessageIsAnsweredWithTheTaskThatRequiresInput(t *testing.T) {
	t.Parallel()
	const agents = "urn:aviary:a2ui:v1"
	for what, asking := range map[string][]message{
		"an approval": {asks("1", "rm -r build")},
		"a surface": {
			drew("mail", map[string]any{"version": "1.0", "createSurface": map[string]any{"surfaceId": "mail", "catalogId": agents}}),
			waitsOn("mail", "1"),
		},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			aviary := install(t)
			s := aviary.supervisor()
			remote := s.remote(s.agent(s.project(), `{"harness": "opencode"}`), a2a.TransportProtocolJSONRPC)
			type answer struct {
				result a2a.SendMessageResult
				err    error
			}
			sent := make(chan answer, 1)
			go func() {
				result, err := remote.SendMessage(context.Background(), &a2a.SendMessageRequest{Message: showing(saying("", "write to Kim"), "1.0", agents)})
				sent <- answer{result, err}
			}()
			runner := &runner{Turn: aviary.service.Turn(t), installation: aviary}
			runner.report(started("harness-session"))
			for _, event := range asking {
				runner.report(event)
			}
			select {
			case got := <-sent:
				waiting, isTask := got.result.(*a2a.Task)
				if got.err != nil || !isTask || string(waiting.ID) != runner.ID || waiting.Status.State != a2a.TaskStateInputRequired ||
					waiting.Status.Message == nil || len(waiting.History) == 0 {
					t.Errorf("the message was answered with %+v, %v; want the task that requires input", got.result, got.err)
				}
			case <-time.After(patience):
				t.Error("the message was not answered when its task came to require input")
			}
		})
	}
}

// A task with several requests that wait asks for the oldest first. The
// answers that a member gives over A2A are the member's: the turn's events
// name who answered an approval request and who answered on a surface, and
// so does its record.
func TestAnswersOverA2AAreTheirSenders(t *testing.T) {
	t.Parallel()
	const agents = "urn:aviary:a2ui:v1"
	aviary := install(t)
	aviary.callers = api.Callers{
		Provider: tokens{
			"an-administrator": {Subject: "1", Groups: []string{"platform"}},
			"token-of-carol":   {Subject: "3", Username: "carol@example.com"},
		},
		Admins: []string{"platform"},
	}
	s := aviary.supervisor()
	s.token = "an-administrator"
	project := s.project()
	agent := s.agent(project, `{"harness": "opencode"}`)
	s.create("/v1/projects/"+project+"/members", `{"user": "carol@example.com", "role": "owner"}`)
	s.token = "token-of-carol"
	var carol me
	s.request(http.MethodGet, "/v1/me", "", &carol)
	remote := s.remote(agent, a2a.TransportProtocolJSONRPC)

	accepted := tell(t, remote, showing(saying("", "write to Kim"), "1.0", agents))
	runner := aviary.given(string(accepted.ID))
	runner.report(started("harness-session"))
	watching := s.watch(string(accepted.ID))
	runner.report(asks("1", "rm -r build"))
	runner.report(drew("mail", map[string]any{"version": "1.0", "createSurface": map[string]any{"surfaceId": "mail", "catalogId": agents}}))
	runner.report(waitsOn("mail", "2"))
	waiting := task(t, remote, accepted.ID)
	if pending, err := structuredinput.PendingRequest(waiting); err != nil || pending == nil || pending.ID != "1" {
		t.Fatalf("the task with two requests that wait asks for %+v, %v; want the approval that was asked first", pending, err)
	}
	to := func(text string) *a2a.Message {
		message := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(text))
		message.TaskID = accepted.ID
		return message
	}
	// Once the approval has its answer, the task asks on the surface.
	if asks := tell(t, remote, to("once")).Status.Message; asks == nil || !strings.Contains(asks.Parts[0].Text(), `surface "mail"`) {
		t.Fatalf("the task whose approval is answered asks with %+v, want the surface mail", asks)
	}
	runner.answer()
	runner.report(answered("1", "selected", "once"))
	tell(t, remote, to("Send it now"))
	runner.heard()
	runner.report(answeredOn("mail", "2", map[string]any{"text": "Send it now"}))
	runner.report(finished("end_turn", nil))

	by := map[string]any{}
	for _, event := range watching() {
		var data map[string]any
		if err := json.Unmarshal([]byte(event.Data), &data); err != nil {
			t.Fatal(err)
		}
		switch event.Type {
		case "approval.resolved":
			by[event.Type] = data["answered_by"]
		case "surface.answered":
			by[event.Type] = data["by"]
		}
	}
	if carol.ID == "" || by["approval.resolved"] != carol.ID || by["surface.answered"] != carol.ID {
		t.Errorf("the events name those who answered as %v, want user %s for both", by, carol.ID)
	}
	for _, item := range items(t, s.turn(string(accepted.ID))) {
		if item["type"] == "answer" && item["by"] != carol.ID {
			t.Errorf("the answer on the surface is recorded as %v, want it by user %s", item, carol.ID)
		}
	}
}

// An answer that names a request answers that request, whichever of the
// task's requests waits the longest: a structured input by the ID of an
// approval request, and an action by its surface. An answer that names none
// is for the oldest, and one that names a request which does not wait is
// not taken.
func TestAnswerToTheRequestThatItNames(t *testing.T) {
	t.Parallel()
	const agents = "urn:aviary:a2ui:v1"
	aviary := install(t)
	s := aviary.supervisor()
	remote := s.remote(s.agent(s.project(), `{"harness": "opencode"}`), a2a.TransportProtocolJSONRPC)

	accepted := tell(t, remote, showing(saying("", "clean up"), "1.0", agents))
	runner := aviary.given(string(accepted.ID))
	runner.report(started("harness-session"))
	runner.report(asks("1", "rm -r build"))
	runner.report(asks("2", "git push"))
	runner.report(drew("mail", map[string]any{"version": "1.0", "createSurface": map[string]any{"surfaceId": "mail", "catalogId": agents}}))
	runner.report(waitsOn("mail", "3"))
	to := func(parts ...*a2a.Part) *a2a.Message {
		message := a2a.NewMessage(a2a.MessageRoleUser, parts...)
		message.TaskID = accepted.ID
		return message
	}
	input := func(request, option string) *a2a.Part {
		part, err := structuredinput.NewResponsePart(request, map[string]any{"option": option})
		if err != nil {
			t.Fatal(err)
		}
		return part
	}

	// The second approval request, by its ID, and the surface, by the
	// action of its button, while the first request still waits.
	if asks, _ := structuredinput.PendingRequest(tell(t, remote, to(input("2", "never")))); asks == nil || asks.ID != "1" {
		t.Fatalf("after the answer to the second request, the task asks for %+v, want the first", asks)
	}
	if request, option := runner.answer(); request != "2" || option != "never" {
		t.Errorf("the harness got the answer %s to the request %s, want never to 2", option, request)
	}
	runner.report(answered("2", "selected", "never"))
	tell(t, remote, to(acting(map[string]any{"name": "send_now", "surfaceId": "mail"})))
	if request, heard := runner.heard(); request != "3" || !sameJSON(t, heard, `{"text": "send_now", "action": {"name": "send_now"}}`) {
		t.Errorf("the agent heard %s on the request %s, want the action on 3", heard, request)
	}
	runner.report(answeredOn("mail", "3", map[string]any{"text": "send_now", "action": map[string]any{"name": "send_now"}}))

	// An answer for a request that does not wait is not taken: the first
	// still waits, and says why.
	for what, message := range map[string]*a2a.Message{
		"an input for a request that has its answer": to(input("2", "once")),
		"an input for a request that is not one":     to(input("9", "once")),
		"an action on a surface that does not wait":  to(acting(map[string]any{"name": "send_now", "surfaceId": "chart"})),
	} {
		again := tell(t, remote, message)
		if asks, _ := structuredinput.PendingRequest(again); asks == nil || asks.ID != "1" ||
			!strings.Contains(again.Status.Message.Parts[0].Text(), "The answer was not taken") {
			t.Errorf("%s was answered with %+v, want the first request asked again", what, again.Status.Message)
		}
	}

	// An answer that names no request is for the oldest.
	tell(t, remote, to(a2a.NewTextPart("once")))
	if request, option := runner.answer(); request != "1" || option != "once" {
		t.Errorf("the harness got the answer %s to the request %s, want once to 1", option, request)
	}
}

// A button of a surface that the agent did not wait on outlasts its turn. A
// message that reports the button's action, and refers to the surface's
// task, is the next message of the context, and its turn's runner gets the
// action.
func TestActionOnTheSurfaceOfAnEndedTask(t *testing.T) {
	t.Parallel()
	const agents = "urn:aviary:a2ui:v1"
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			aviary := install(t)
			s := aviary.supervisor()
			agent := s.agent(s.project(), `{"harness": "opencode"}`)
			remote := s.remote(agent, binding)
			ctx := context.Background()
			at := &a2a.SendMessageConfig{ReturnImmediately: true}

			first := tell(t, remote, showing(saying("", "how do the trials do?"), "1.0", agents))
			runner := aviary.given(string(first.ID))
			runner.report(started("harness-session"))
			runner.report(drew("churn", map[string]any{"version": "1.0", "createSurface": map[string]any{"surfaceId": "churn", "catalogId": agents}}))
			runner.report(finished("end_turn", nil))
			elsewhere := tell(t, remote, saying("", "hello"))
			s.run(string(elsewhere.ID), "Hi.")

			pressed := func(name, surface string, context any) map[string]any {
				return map[string]any{
					"name": name, "surfaceId": surface, "sourceComponentId": "win", "timestamp": "2026-12-01T10:00:00Z",
					"context": context, "userMessage": "Win them back",
				}
			}
			trial := map[string]any{"segment": "trial"}
			// reporting returns a message of the context that refers to the
			// tasks and has the parts.
			reporting := func(tasks []a2a.TaskID, parts ...*a2a.Part) *a2a.Message {
				message := showing(a2a.NewMessage(a2a.MessageRoleUser, parts...), "1.0", agents)
				message.ContextID, message.ReferenceTasks = first.ContextID, tasks
				return message
			}
			one := []a2a.TaskID{first.ID}
			lone := reporting(one, acting(pressed("win_back", "churn", trial)))
			lone.ContextID = ""
			for what, message := range map[string]*a2a.Message{
				"an action that refers to no task":                reporting(nil, acting(pressed("win_back", "churn", trial))),
				"an action that refers to two tasks":              reporting([]a2a.TaskID{first.ID, elsewhere.ID}, acting(pressed("win_back", "churn", trial))),
				"an action on a surface of another context":       reporting([]a2a.TaskID{elsewhere.ID}, acting(pressed("win_back", "churn", trial))),
				"an action that refers to a task that is not one": reporting([]a2a.TaskID{"the-first-one"}, acting(pressed("win_back", "churn", trial))),
				"an action without a name":                        reporting(one, acting(pressed("", "churn", trial))),
				"an action without a surface":                     reporting(one, acting(pressed("win_back", "", trial))),
				"an action whose context is a list":               reporting(one, acting(pressed("win_back", "churn", []any{1}))),
				"two actions":                                     reporting(one, acting(pressed("win_back", "churn", trial)), acting(pressed("remind", "churn", trial))),
				"an action in a message that starts a context":    lone,
			} {
				if _, err := remote.SendMessage(ctx, &a2a.SendMessageRequest{Message: message, Config: at}); !errors.Is(err, a2a.ErrInvalidParams) {
					t.Errorf("%s: %v, want %v", what, err, a2a.ErrInvalidParams)
				}
			}
			// A refused message starts no session.
			var listed struct{ Sessions []struct{ ID string } }
			if status, _ := s.request("GET", "/v1/agents/"+agent+"/sessions", "", &listed); status != http.StatusOK || len(listed.Sessions) != 2 {
				t.Errorf("the agent has the sessions %+v, want the two that the accepted messages started", listed.Sessions)
			}

			// The action is the turn's, with the data of the surface as the
			// message's metadata has it, and the turn's text is what the
			// button says.
			message := reporting(one, acting(pressed("win_back", "churn", trial)))
			message.Metadata["a2uiRendererDataModel"] = map[string]any{"version": "1.0", "surfaces": map[string]any{"churn": map[string]any{"rows": []any{1.0, 2.0}}}}
			second := tell(t, remote, message)
			runner = aviary.given(string(second.ID))
			carried := `{"turn": "` + string(first.ID) + `", "surface": "churn", "name": "win_back", "context": {"segment": "trial"}, "data": {"rows": [1, 2]}}`
			if runner.Text != "Win them back" || !runner.Surfaces || !sameJSON(t, string(runner.Action), carried) {
				t.Errorf("the runner got the text %q and the action %s, want %s", runner.Text, runner.Action, carried)
			}
			// The task tells its message with the action, and the task that
			// the message refers to.
			sent := second.History[0]
			told := map[string]any{"version": "1.0", "action": map[string]any{"name": "win_back", "surfaceId": "churn", "context": trial}}
			if len(sent.Parts) != 2 || sent.Parts[0].Text() != "Win them back" || sent.Parts[1].MediaType != "application/a2ui+json" ||
				!reflect.DeepEqual(sent.Parts[1].Data(), told) || !slices.Equal(sent.ReferenceTasks, one) {
				t.Errorf("the task tells its message as %+v, referring to %v", sent.Parts, sent.ReferenceTasks)
			}
			runner.report(started("harness-session"))
			runner.report(finished("end_turn", nil))

			// A message with text of its own keeps it. Its part says what it
			// is as A2A 1.0 has it, and its action has no context.
			bare := a2a.NewDataPart(map[string]any{"version": "1.0", "action": map[string]any{"name": "remind", "surfaceId": "churn"}})
			bare.MediaType = "application/a2ui+json"
			worded := tell(t, remote, reporting(one, a2a.NewTextPart("Only the trials."), bare))
			if runner = aviary.given(string(worded.ID)); runner.Text != "Only the trials." || len(runner.Action) == 0 {
				t.Errorf("the runner got the text %q and the action %s", runner.Text, runner.Action)
			}
			told = map[string]any{"version": "1.0", "action": map[string]any{"name": "remind", "surfaceId": "churn", "context": map[string]any{}}}
			if sent := worded.History[0].Parts; len(sent) != 2 || !reflect.DeepEqual(sent[1].Data(), told) {
				t.Errorf("the task tells its message as %+v, want the action %+v", sent, told)
			}
			runner.report(started("harness-session"))
			runner.report(finished("end_turn", nil))

			// The text of a message of an action alone, whose button says
			// nothing, is the action's name.
			named := tell(t, remote, reporting(one, bare))
			if runner := aviary.given(string(named.ID)); runner.Text != "remind" {
				t.Errorf("the runner got the text %q, want the name of the action", runner.Text)
			}
			if given := aviary.service.Given(); len(given) != 5 {
				t.Errorf("runners were given %v, want the five turns that were accepted", given)
			}
		})
	}
}
