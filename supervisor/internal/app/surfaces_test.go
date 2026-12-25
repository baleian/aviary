package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/sandbox"
)

// a2uiExtension is the URI of the A2A extension of A2UI 1.0.
const a2uiExtension = "https://a2ui.org/a2a-extension/a2ui/v1.0"

// shown are the A2UI renderer capabilities of a client that shows the
// surfaces that agents draw.
var shown = map[string]any{"1.0": map[string]any{"supportedCatalogIds": []any{"urn:aviary:a2ui:v1"}}}

// showing returns a message with the text in the context, or in a new one if
// contextID is empty, whose sender shows the surfaces that agents draw.
func showing(contextID, text string) *a2a.Message {
	message := saying(contextID, text)
	message.Metadata = map[string]any{"a2uiRendererCapabilities": shown}
	return message
}

// An agent draws surfaces only where it may, as its card says, and only in a
// turn whose message comes from a client that shows them.
func TestWhoDrawsSurfaces(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	drawer := s.agent(`"a2ui": true`)
	plain := s.agent()
	var read v1.Agent
	if status := s.request("GET", "/v1/agents/"+drawer, "", &read); status != http.StatusOK || !read.A2UI {
		t.Errorf("the agent that draws = %+v, status %d", read, status)
	}
	declares := func(agent string) bool {
		var card a2a.AgentCard
		if status := s.request("GET", "/a2a/agents/"+agent+"/.well-known/agent-card.json", "", &card); status != http.StatusOK {
			t.Fatalf("card: status %d", status)
		}
		for _, extension := range card.Capabilities.Extensions {
			if extension.URI == a2uiExtension {
				catalogs, _ := extension.Params["supportedCatalogIds"].([]any)
				return slices.Equal(catalogs, []any{"urn:aviary:a2ui:v1"})
			}
		}
		return false
	}
	if !declares(drawer) || declares(plain) {
		t.Errorf("the cards declare A2UI: %t for the agent that draws, %t for the other", declares(drawer), declares(plain))
	}

	inPart := saying("", "a chart")
	data := a2a.NewDataPart(map[string]any{"note": "a part of the client's"})
	data.Metadata = map[string]any{"a2uiRendererCapabilities": shown}
	inPart.Parts = append(inPart.Parts, data)
	another := saying("", "a chart")
	another.Metadata = map[string]any{"a2uiRendererCapabilities": map[string]any{
		"1.0": map[string]any{"supportedCatalogIds": []any{"https://a2ui.org/specification/v1_0/catalogs/basic/catalog.json"}},
	}}
	for _, test := range []struct {
		name    string
		agent   string
		message *a2a.Message
		draws   bool
	}{
		{"a client that shows surfaces", drawer, showing("", "a chart"), true},
		{"a client that does not say", drawer, saying("", "a chart"), false},
		{"a client that says in a data part", drawer, inPart, true},
		{"a client that shows another catalog", drawer, another, false},
		{"an agent that does not draw", plain, showing("", "a chart"), false},
	} {
		remote := s.remote(test.agent, a2a.TransportProtocolHTTPJSON)
		sent := tell(t, remote, test.message)
		given := s.service.TurnWith(t, string(sent.ID))
		if given.Surfaces != test.draws {
			t.Errorf("%s: the harness draws %t, want %t", test.name, given.Surfaces, test.draws)
		}
		given.Tell("started", started)
		given.Tell("finished", finished)
	}

	// An agent that is replaced without it no longer draws.
	body := `{"name": "an agent", "model": "a-model", "provider": "` + read.Provider + `"}`
	var replaced v1.Agent
	if status := s.request("PUT", "/v1/agents/"+drawer, body, &replaced); status != http.StatusOK || replaced.A2UI || declares(drawer) {
		t.Errorf("the agent replaced without a2ui = %+v, status %d", replaced, status)
	}
}

// What an agent draws reaches a caller of the activity extension, as the
// turn's events and as an item of the turn's record.
func TestTheSurfacesOfATurn(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	remote := s.remote(s.agent(`"a2ui": true`), a2a.TransportProtocolHTTPJSON, activity)
	stream := receiving(t, remote.SendStreamingMessage(t.Context(), &a2a.SendMessageRequest{Message: showing("", "a chart")}))
	first := expect[*a2a.Task](stream)
	given := s.service.TurnWith(t, string(first.ID))
	given.Tell("started", started)
	expect[*a2a.TaskStatusUpdateEvent](stream)
	created := map[string]any{"version": "1.0", "createSurface": map[string]any{
		"surfaceId": "runs", "catalogId": "urn:aviary:a2ui:v1",
		"components": []any{map[string]any{"id": "root", "component": "Stat", "label": "Runs", "value": 3}},
	}}
	given.Tell("surface.update", map[string]any{"id": "runs", "message": created})
	// The stream tells the message as the A2A extension of A2UI has it.
	told := expect[*a2a.TaskStatusUpdateEvent](stream)
	if toldIn(t, told.Metadata) != "surface.update" || told.Status.State != a2a.TaskStateWorking || !drawsIn(told.Status.Message, created) {
		t.Errorf("the event of the stream = %+v, telling %q", told.Status, toldIn(t, told.Metadata))
	}
	given.Tell("finished", finished)
	expect[*a2a.TaskStatusUpdateEvent](stream)
	stream.ended()

	read := task(t, remote, first.ID)
	record, _ := read.Metadata[activity].(map[string]any)
	items, _ := record["items"].([]any)
	encoded, _ := json.Marshal(items)
	want, _ := json.Marshal([]any{map[string]any{"type": "surface", "id": "runs", "messages": []any{created}}})
	if string(encoded) != string(want) {
		t.Errorf("the turn's items = %s, want %s", encoded, want)
	}
	// The task's history has a message of the agent with the surface.
	if history := read.History; len(history) != 2 || history[1].Role != a2a.MessageRoleAgent || !drawsIn(history[1], created) {
		t.Errorf("the task's history = %+v", history)
	}
}

// drawsIn reports whether the message draws on a surface with the A2UI
// messages, as the A2A extension of A2UI has it: a part of the A2UI type with
// a list of them.
func drawsIn(message *a2a.Message, messages ...any) bool {
	if message == nil || len(message.Parts) != 1 {
		return false
	}
	part := message.Parts[0]
	encoded, _ := json.Marshal(part.Data())
	want, _ := json.Marshal(messages)
	return part.MediaType == "application/a2ui+json" && part.Metadata["mimeType"] == "application/a2ui+json" &&
		string(encoded) == string(want)
}

// created is the A2UI message with which an agent draws a surface for a mail.
var created = map[string]any{"version": "1.0", "createSurface": map[string]any{
	"surfaceId": "mail", "catalogId": "urn:aviary:a2ui:v1",
	"components": []any{map[string]any{"id": "root", "component": "TextField", "label": "Body", "value": map[string]any{"path": "/body"}}},
}}

// acting returns a part that reports the action of a button on the surface,
// as the A2A extension of A2UI has it.
func acting(surface, name string, context map[string]any) *a2a.Part {
	part := a2a.NewDataPart([]any{map[string]any{"version": "1.0", "action": map[string]any{
		"name": name, "surfaceId": surface, "sourceComponentId": "send",
		"timestamp": "2026-12-14T09:00:00Z", "context": context,
	}}})
	part.MediaType = "application/a2ui+json"
	return part
}

// A call that waits on a surface holds its turn: the task requires input on
// the surface, its sandbox sleeps soon, and a person's answer reaches the
// call, which wakes the sandbox, and the turn goes on.
func TestSurfacesThatWait(t *testing.T) {
	t.Parallel()
	aviary := install(t, func(config *driver.Config) { config.SurfaceAwake = 100 * time.Millisecond })
	// The snapshot keeps the turn.
	aviary.service.KeepProcesses()
	s := aviary.supervisor()
	remote := s.remote(s.agent(`"a2ui": true`), a2a.TransportProtocolHTTPJSON, activity)
	waiting := sending(t, remote, showing("", "draft a mail"))
	given := s.service.Turn(t)
	given.Tell("started", started)
	given.Tell("surface.update", map[string]any{"id": "mail", "message": created})
	given.Tell("surface.waiting", map[string]string{"id": "mail", "request": "1"})

	asked := waiting()
	status := asked.Status
	if status.State != a2a.TaskStateInputRequired || status.Message == nil || len(status.Message.Parts) != 2 ||
		!strings.Contains(status.Message.Parts[0].Text(), `"mail"`) {
		t.Fatalf("status of the waiting task = %+v", status)
	}
	target := map[string]any{"id": "mail", "request": "1"}
	if data, _ := status.Message.Parts[1].Data().(map[string]any); !reflect.DeepEqual(data, map[string]any{"surface": target}) {
		t.Errorf("the status names the surface as %v", status.Message.Parts[1].Data())
	}
	record, _ := asked.Metadata[activity].(map[string]any)
	if surfaces, _ := record["surfaces"].([]any); !slices.Equal(surfaces, []any{"mail"}) {
		t.Errorf("the record's surfaces that wait = %v", record["surfaces"])
	}
	if !reflect.DeepEqual(record["surface_requests"], []any{target}) {
		t.Errorf("the record's surface requests = %v", record["surface_requests"])
	}
	// The list of the session's turns says so too.
	var listed v1.Turns
	s.request("GET", "/v1/sessions/"+asked.ContextID+"/turns", "", &listed)
	if len(listed.Turns) != 1 || !listed.Turns[0].Waiting || !slices.Equal(listed.Turns[0].Surfaces, []string{"mail"}) ||
		!slices.Equal(listed.Turns[0].SurfaceRequests, []v1.SurfaceRequest{{ID: "mail", Request: "1"}}) {
		t.Errorf("the listed turns = %+v", listed.Turns)
	}
	var session v1.Session
	if s.request("GET", "/v1/sessions/"+asked.ContextID, "", &session); !reflect.DeepEqual(session.WaitingFor, &v1.WaitingFor{Kind: v1.WaitingForSurface}) {
		t.Errorf("the session waits for %+v", session.WaitingFor)
	}
	eventually(t, "the sandbox of the waiting turn sleeps", func() bool {
		return s.service.State(given.Sandbox) == sandbox.Asleep
	})

	// A message without text or an action of the surface is asked again.
	for _, wrong := range []*a2a.Message{
		a2a.NewMessageForTask(a2a.MessageRoleUser, asked, a2a.NewDataPart(map[string]any{"note": 1})),
		a2a.NewMessageForTask(a2a.MessageRoleUser, asked, acting("other", "send", nil)),
	} {
		again := sending(t, remote, wrong)()
		if again.Status.State != a2a.TaskStateInputRequired || !strings.Contains(again.Status.Message.Parts[0].Text(), "not taken") {
			t.Errorf("status after a wrong answer = %+v", again.Status)
		}
	}

	// A button's action, with the surface's data as the person left it.
	answer := a2a.NewMessageForTask(a2a.MessageRoleUser, asked, a2a.NewTextPart("Send"), acting("mail", "send", map[string]any{"body": "Hi, Kim"}))
	answer.Metadata = map[string]any{"a2uiRendererDataModel": map[string]any{
		"version": "1.0", "surfaces": map[string]any{"mail": map[string]any{"body": "Hi, Kim"}},
	}}
	ended := sending(t, remote, answer)
	request, reply := given.Replied(t)
	want := `{"text":"Send","action":{"name":"send","context":{"body":"Hi, Kim"}},"data":{"body":"Hi, Kim"}}`
	if request != "1" || string(reply) != want {
		t.Errorf("the call was given %s for request %q, want %s", reply, request, want)
	}
	if state := s.service.State(given.Sandbox); state != sandbox.Running {
		t.Errorf("sandbox state after the answer = %s", state)
	}
	given.Tell("surface.answered", map[string]any{
		"id": "mail", "request": "1", "text": "Send",
		"action": map[string]any{"name": "send", "context": map[string]any{"body": "Hi, Kim"}}, "data": map[string]any{"body": "Hi, Kim"},
	})
	given.Tell("message.delta", map[string]string{"text": "Sent."})
	given.Tell("finished", finished)
	done := ended()
	if done.Status.State != a2a.TaskStateCompleted || said(done) != "Sent." {
		t.Errorf("task after the answer = %+v, says %q", done.Status, said(done))
	}
	// The record has the answer, and the task's history the message that
	// gave it.
	read := task(t, remote, asked.ID)
	record, _ = read.Metadata[activity].(map[string]any)
	items, _ := record["items"].([]any)
	if len(items) != 3 {
		t.Fatalf("the turn's items = %v", items)
	}
	if answered, _ := items[1].(map[string]any); answered["type"] != "answer" || answered["text"] != "Send" || answered["surface"] != "mail" {
		t.Errorf("the item of the answer = %v", items[1])
	}
	if !slices.ContainsFunc(read.History, func(message *a2a.Message) bool { return message.ID == answer.ID }) {
		t.Errorf("the task's history = %+v, want the answer", read.History)
	}
}

func TestSurfaceRendererInDataPart(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	remote := s.remote(s.agent(`"a2ui": true`), a2a.TransportProtocolHTTPJSON, activity)
	first := tell(t, remote, showing("", "draft a mail"))
	id := uuid.MustParse(string(first.ID))
	given := s.service.TurnWith(t, string(first.ID))
	given.Tell("started", started)
	given.Tell("approval.requested", asks)
	given.Tell("surface.update", map[string]any{"id": "mail", "message": created})
	given.Tell("surface.waiting", map[string]string{"id": "mail", "request": "2"})
	eventually(t, "both questions are open", func() bool {
		open, err := s.store.OpenTurnRequests(t.Context(), id)
		return err == nil && len(open) == 2 && open[0].Waiting() && open[1].Waiting()
	})
	for _, n := range []int{1, 2} {
		message := a2a.NewMessageForTask(a2a.MessageRoleUser, first, a2a.NewTextPart("Allow once"))
		for i := range n {
			message.Parts = append(message.Parts, a2a.NewDataPart(map[string]any{"note": i}))
		}
		message.Parts[n].SetMeta("a2uiRendererCapabilities", shown)
		_, err := remote.SendMessage(t.Context(), &a2a.SendMessageRequest{
			Message: message, Config: &a2a.SendMessageConfig{ReturnImmediately: true},
		})
		if !errors.Is(err, a2a.ErrUnsupportedOperation) {
			t.Errorf("%d data parts: got %v, want a refusal", n, err)
		}
		open, err := s.store.OpenTurnRequests(t.Context(), id)
		if err != nil || len(open) != 2 || !open[0].Waiting() || !open[1].Waiting() {
			t.Fatalf("%d data parts: open requests = %+v, %v", n, open, err)
		}
	}
	answer := answering(t, first, "1", "no")
	answer.Parts[0].SetMeta("a2uiRendererCapabilities", shown)
	tell(t, remote, answer)
	if request, option := given.Answered(t); request != "1" || option != "no" {
		t.Fatalf("approval %q got %q", request, option)
	}
	given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "no"})
	given.Tell("surface.cancelled", map[string]string{"id": "mail", "request": "2"})
	given.Tell("finished", finished)
}

func TestSurfaceButtonAfterAnotherSurfaceOpens(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	remote := s.remote(s.agent(`"a2ui": true`), a2a.TransportProtocolHTTPJSON, activity)
	first := tell(t, remote, showing("", "draft a mail"))
	given := s.service.TurnWith(t, string(first.ID))
	given.Tell("started", started)
	given.Tell("surface.update", map[string]any{"id": "mail", "message": created})
	given.Tell("surface.waiting", map[string]string{"id": "mail", "request": "1"})
	given.Tell("surface.cancelled", map[string]string{"id": "mail", "request": "1"})
	given.Tell("surface.update", map[string]any{"id": "review", "message": map[string]any{
		"version": "1.0", "createSurface": map[string]any{"surfaceId": "review", "catalogId": "urn:aviary:a2ui:v1"},
	}})
	given.Tell("surface.waiting", map[string]string{"id": "review", "request": "2"})
	id := uuid.MustParse(string(first.ID))
	eventually(t, "only the new surface is waiting", func() bool {
		open, err := s.store.OpenTurnRequests(t.Context(), id)
		return err == nil && len(open) == 1 && open[0].ID == "2" && open[0].Waiting()
	})
	stale := a2a.NewMessageForTask(a2a.MessageRoleUser, first, a2a.NewTextPart("Send"),
		a2a.NewDataPart(map[string]any{"surface": map[string]any{"id": "mail", "request": "1"}}),
		acting("mail", "send", nil))
	var refused bool
	for event, err := range remote.SendStreamingMessage(t.Context(), &a2a.SendMessageRequest{Message: stale}) {
		if event != nil || !errors.Is(err, a2a.ErrUnsupportedOperation) {
			t.Fatalf("stale button returned %T, %v", event, err)
		}
		refused = true
	}
	open, err := s.store.OpenTurnRequests(t.Context(), id)
	if !refused || given.AnswerCount() != 0 || err != nil || len(open) != 1 || open[0].ID != "2" || !open[0].Waiting() {
		t.Fatalf("refused = %t, answers = %d, open = %+v, %v", refused, given.AnswerCount(), open, err)
	}
	given.Tell("surface.cancelled", map[string]string{"id": "review", "request": "2"})
	given.Tell("finished", finished)
}

func TestSurfaceReplyWithPendingApproval(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	remote := s.remote(s.agent(`"a2ui": true`), a2a.TransportProtocolHTTPJSON, activity)
	first := tell(t, remote, showing("", "draft a mail"))
	id := uuid.MustParse(string(first.ID))
	given := s.service.TurnWith(t, string(first.ID))
	given.Tell("started", started)
	given.Tell("approval.requested", asks)
	given.Tell("surface.update", map[string]any{"id": "mail", "message": created})
	wait := func(request string) {
		t.Helper()
		given.Tell("surface.waiting", map[string]string{"id": "mail", "request": request})
		eventually(t, "both questions are open", func() bool {
			open, err := s.store.OpenTurnRequests(t.Context(), id)
			return err == nil && len(open) == 2 && open[0].Waiting() && open[1].Waiting() && open[1].ID == request
		})
	}
	reply := func(request string, parts ...*a2a.Part) *a2a.Message {
		target := a2a.NewDataPart(map[string]any{"surface": map[string]any{"id": "mail", "request": request}})
		return a2a.NewMessageForTask(a2a.MessageRoleUser, first, append(parts, target)...)
	}
	wait("2")
	// The text is also the name of an option on the older approval.
	text := reply("2", a2a.NewTextPart("Allow once"))
	tell(t, remote, text)
	open, err := s.store.OpenTurnRequests(t.Context(), id)
	if err != nil || len(open) != 2 || !open[0].Waiting() || open[1].AnswerMessageID != text.ID {
		t.Fatalf("surface text went to the wrong request: %+v, %v", open, err)
	}
	eventually(t, "the runner received the reply", func() bool { return given.AnswerCount() > 0 })
	given.Tell("surface.answered", map[string]string{"id": "mail", "request": "2", "text": "Allow once"})
	wait("3")
	// A sweep can redeliver the reply until the runner confirms it.
	// At request 3 the previous resolution has been recorded.
	for range given.AnswerCount() {
		if request, body := given.Replied(t); request != "2" || string(body) != `{"text":"Allow once"}` {
			t.Fatalf("request %q got %s", request, body)
		}
	}
	tell(t, remote, text) // An identical retry still belongs to request 2.
	for _, stale := range []*a2a.Message{
		reply("2", a2a.NewTextPart("Reject")),
		reply("2", acting("mail", "send", nil)),
	} {
		_, err := remote.SendMessage(t.Context(), &a2a.SendMessageRequest{
			Message: stale, Config: &a2a.SendMessageConfig{ReturnImmediately: true},
		})
		if !errors.Is(err, a2a.ErrUnsupportedOperation) {
			t.Fatalf("stale answer: %v", err)
		}
	}
	tell(t, remote, reply("3", acting("mail", "send", nil)))
	if request, body := given.Replied(t); request != "3" || string(body) != `{"text":"send","action":{"name":"send"}}` {
		t.Fatalf("request %q got %s", request, body)
	}
	given.Tell("surface.answered", map[string]any{"id": "mail", "request": "3", "text": "send", "action": map[string]string{"name": "send"}})
	tell(t, remote, a2a.NewMessageForTask(a2a.MessageRoleUser, first, a2a.NewTextPart("Reject")))
	if request, option := given.Answered(t); request != "1" || option != "no" {
		t.Fatalf("approval %q got %q", request, option)
	}
	given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "no"})
	given.Tell("finished", finished)
}

// A stream ends where a call waits on a surface, and tells the wait.
func TestSurfacesThatWaitInStreams(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	remote := s.remote(s.agent(`"a2ui": true`), a2a.TransportProtocolHTTPJSON, activity)
	stream := receiving(t, remote.SendStreamingMessage(t.Context(), &a2a.SendMessageRequest{Message: showing("", "draft a mail")}))
	first := expect[*a2a.Task](stream)
	given := s.service.TurnWith(t, string(first.ID))
	given.Tell("started", started)
	expect[*a2a.TaskStatusUpdateEvent](stream)
	given.Tell("surface.update", map[string]any{"id": "mail", "message": created})
	expect[*a2a.TaskStatusUpdateEvent](stream)
	given.Tell("surface.waiting", map[string]string{"id": "mail", "request": "1"})
	asking := expect[*a2a.TaskStatusUpdateEvent](stream)
	if asking.Status.State != a2a.TaskStateInputRequired || toldIn(t, asking.Metadata) != "surface.waiting" {
		t.Errorf("status = %+v, telling %q", asking.Status, toldIn(t, asking.Metadata))
	}
	stream.ended()

	answer := a2a.NewMessageForTask(a2a.MessageRoleUser, first, a2a.NewTextPart("Make it shorter."))
	resumed := receiving(t, remote.SendStreamingMessage(t.Context(), &a2a.SendMessageRequest{Message: answer}))
	if task := expect[*a2a.Task](resumed); task.Status.State != a2a.TaskStateWorking {
		t.Errorf("task after the answer = %+v", task.Status)
	}
	if request, reply := given.Replied(t); request != "1" || string(reply) != `{"text":"Make it shorter."}` {
		t.Errorf("the call was given %s for request %q", reply, request)
	}
	given.Tell("surface.answered", map[string]string{"id": "mail", "request": "1", "text": "Make it shorter."})
	if answered := expect[*a2a.TaskStatusUpdateEvent](resumed); toldIn(t, answered.Metadata) != "surface.answered" {
		t.Errorf("event after the answer tells %q", toldIn(t, answered.Metadata))
	}
	given.Tell("finished", finished)
	if last := expect[*a2a.TaskStatusUpdateEvent](resumed); last.Status.State != a2a.TaskStateCompleted {
		t.Errorf("last status = %+v", last.Status)
	}
	resumed.ended()
}

// A button of a surface that its agent did not wait on outlasts the turn:
// a message that reports its action on the surface of an ended task of the
// context is the context's next, whose agent is told of the action after the
// message's text.
func TestButtonsAfterTheirTurn(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent := s.agent(`"a2ui": true`)
	remote := s.remote(agent, a2a.TransportProtocolHTTPJSON)
	// draw runs a turn of the context that draws the surface, waiting on it
	// if waits, and returns its task.
	draw := func(contextID, surface string, waits bool) *a2a.Task {
		t.Helper()
		sent := tell(t, remote, showing(contextID, "draw "+surface))
		given := s.service.TurnWith(t, string(sent.ID))
		given.Tell("started", started)
		given.Tell("surface.update", map[string]any{"id": surface, "message": map[string]any{
			"version": "1.0", "createSurface": map[string]any{"surfaceId": surface, "catalogId": "urn:aviary:a2ui:v1"},
		}})
		if waits {
			given.Tell("surface.waiting", map[string]string{"id": surface, "request": "1"})
			given.Tell("surface.cancelled", map[string]string{"id": surface, "request": "1"})
		}
		given.Tell("finished", finished)
		eventually(t, "the turn ends", func() bool { return task(t, remote, sent.ID).Status.State == a2a.TaskStateCompleted })
		return sent
	}
	churn := draw("", "churn", false)
	form := draw(churn.ContextID, "form", true)
	other := draw("", "elsewhere", false)

	pressing := func(on *a2a.Task, surface string) *a2a.Message {
		message := showing(churn.ContextID, "Win back the trials")
		message.Parts = append(message.Parts, acting(surface, "win_back", map[string]any{"segment": "trial"}))
		message.ReferenceTasks = []a2a.TaskID{on.ID}
		return message
	}
	large := pressing(churn, "churn")
	large.Metadata["a2uiRendererDataModel"] = map[string]any{"version": "1.0", "surfaces": map[string]any{"churn": map[string]any{"name": strings.Repeat("x", 9000)}}}
	pressed := tell(t, remote, large)
	given := s.service.TurnWith(t, string(pressed.ID))
	if string(given.Action) != `{"surface":"churn","name":"win_back","context":{"segment":"trial"}}` || given.Text != "Win back the trials" ||
		len(given.Prompt) != 1 {
		t.Errorf("the turn of the press has the action %s and the prompt %s", given.Action, given.Prompt)
	}
	given.Tell("started", started)
	given.Tell("finished", finished)
	eventually(t, "the turn ends", func() bool { return task(t, remote, pressed.ID).Status.State == a2a.TaskStateCompleted })

	path := "/v1/sessions/" + churn.ContextID + "/turns"
	var history v1.Turns
	if s.request("GET", path, "", &history) != 200 || len(history.Turns) != 3 {
		t.Fatal("session history")
	}
	card := history.Turns[0]
	var preview a2a.Message
	if err := json.Unmarshal(card.Message, &preview); err != nil || !slices.Equal(preview.ReferenceTasks, large.ReferenceTasks) ||
		preview.Metadata["a2uiRendererDataModel"] != nil || len(card.Excerpts) != 1 || card.Excerpts[0].Field != "message" {
		t.Fatal("missing edit target or unbounded preview", err, preview.ReferenceTasks, len(card.Message))
	}
	var full a2a.Message
	url := path + "/" + card.ID + "/source?item=0&field=message&generation=1&end=" + strconv.FormatInt(card.Excerpts[0].End, 10)
	if s.request("GET", url, "", &full) != 200 || !slices.Equal(full.ReferenceTasks, large.ReferenceTasks) ||
		!reflect.DeepEqual(full.Metadata["a2uiRendererDataModel"], large.Metadata["a2uiRendererDataModel"]) {
		t.Fatal("lost surface data")
	}

	twice := pressing(churn, "churn")
	twice.Parts = append(twice.Parts, acting("churn", "again", nil))
	alone := pressing(churn, "churn")
	alone.ReferenceTasks = nil
	for name, message := range map[string]*a2a.Message{
		"two actions":                          twice,
		"no task named":                        alone,
		"a surface that its task waited on":    pressing(form, "form"),
		"a surface that its task did not draw": pressing(churn, "form"),
		"a task of another context":            pressing(other, "elsewhere"),
	} {
		if _, err := remote.SendMessage(t.Context(), &a2a.SendMessageRequest{Message: message}); !errors.Is(err, a2a.ErrInvalidParams) {
			t.Errorf("%s: %v, want InvalidParamsError", name, err)
		}
	}
}
