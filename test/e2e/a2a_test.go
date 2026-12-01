package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2aclient/agentcard"
)

// asAdministrator sends requests as the administrator does, with the
// administrator's token if the installation authenticates requests.
type asAdministrator struct{}

func (asAdministrator) RoundTrip(request *http.Request) (*http.Response, error) {
	if identity {
		given, err := token(administrator)
		if err != nil {
			return nil, err
		}
		request = request.Clone(request.Context())
		request.Header.Set("Authorization", "Bearer "+given)
	}
	return client.Transport.RoundTrip(request)
}

// activity is the URI of the extension with which an agent tells a turn as
// Aviary records it.
const activity = "https://github.com/baleian/aviary/blob/main/docs/src/content/docs/reference/extensions/activity/v1.md"

// asking sends requests as the administrator does, and asks for A2A
// extensions by their URIs.
type asking string

func (extensions asking) RoundTrip(request *http.Request) (*http.Response, error) {
	request = request.Clone(request.Context())
	request.Header.Set("A2A-Extensions", string(extensions))
	return asAdministrator{}.RoundTrip(request)
}

// reaching returns a client of the agent over the binding, which sends as
// the administrator and asks for the extensions, if any.
func reaching(t *testing.T, served agent, binding a2a.TransportProtocol, extensions ...string) *a2aclient.Client {
	t.Helper()
	authorized := &http.Client{Transport: asAdministrator{}}
	if len(extensions) > 0 {
		authorized.Transport = asking(strings.Join(extensions, ", "))
	}
	at := []*a2a.AgentInterface{a2a.NewAgentInterface(apiURL+"/a2a/agents/"+served.id, binding)}
	reached, err := a2aclient.NewFromEndpoints(ctx, at, a2aclient.WithJSONRPCTransport(authorized), a2aclient.WithRESTTransport(authorized))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reached.Destroy() })
	return reached
}

// told sends the message and returns the task that answers it.
func told(t *testing.T, to *a2aclient.Client, message *a2a.Message) *a2a.Task {
	t.Helper()
	result, err := to.SendMessage(ctx, &a2a.SendMessageRequest{Message: message})
	if err != nil {
		t.Fatalf("send a message: %v", err)
	}
	task, isTask := result.(*a2a.Task)
	if !isTask || task.ContextID == "" {
		t.Fatalf("the message was answered with %+v, want a task in a context", result)
	}
	return task
}

// saidIn returns the text of the task's artifacts.
func saidIn(task *a2a.Task) string {
	var said strings.Builder
	for _, artifact := range task.Artifacts {
		for _, part := range artifact.Parts {
			said.WriteString(part.Text())
		}
	}
	return said.String()
}

// An agent is an agent of the A2A protocol. A client of the protocol finds
// it by its card, sends it a message and gets the task of the message's
// turn, and the next message in the task's context continues the session:
// its stream tells what the agent says as its task has it afterwards. A
// client that asks for the activity extension is also told what the agent
// does, and gets the turn as the API returns it.
func overA2A(t *testing.T) {
	served := newAgent(t, fmt.Sprintf(`{"harness": %q}`, harnesses[0]))
	address := apiURL + "/a2a/agents/" + served.id
	authorized := &http.Client{Transport: asAdministrator{}}
	transports := []a2aclient.FactoryOption{a2aclient.WithJSONRPCTransport(authorized), a2aclient.WithRESTTransport(authorized)}

	card, err := agentcard.NewResolver(authorized).Resolve(ctx, address+"/.well-known/agent-card.json")
	if err != nil {
		t.Fatalf("read the agent's card: %v", err)
	}
	if card.Name == "" || len(card.SupportedInterfaces) != 2 || card.SupportedInterfaces[0].URL != address {
		t.Fatalf("card = %+v, want the agent at %s", card, address)
	}
	remote, err := a2aclient.NewFromCard(ctx, card, transports...)
	if err != nil {
		t.Fatalf("client from the agent's card: %v", err)
	}
	defer remote.Destroy()

	first := told(t, remote, a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("say ready")))
	t.Cleanup(func() { end(t, first.ContextID) })
	if first.Status.State != a2a.TaskStateCompleted || !strings.Contains(saidIn(first), "ready") {
		t.Errorf("first task is %s and says %q, want it completed with the reply", first.Status.State, saidIn(first))
	}

	// The other binding, in the same context, as a stream.
	over := reaching(t, served, a2a.TransportProtocolHTTPJSON)
	next := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("recall"))
	next.ContextID = first.ContextID
	var second *a2a.Task
	var told strings.Builder
	var last a2a.TaskState
	for update, err := range over.SendStreamingMessage(ctx, &a2a.SendMessageRequest{Message: next}) {
		if err != nil {
			t.Fatalf("stream of the next message: %v", err)
		}
		switch update := update.(type) {
		case *a2a.Task:
			second = update
		case *a2a.TaskArtifactUpdateEvent:
			for _, part := range update.Artifact.Parts {
				told.WriteString(part.Text())
			}
		case *a2a.TaskStatusUpdateEvent:
			last = update.Status.State
		}
	}
	if second == nil || second.ContextID != first.ContextID || second.ID == first.ID {
		t.Fatalf("the stream of the next message began with %+v, want another task in the context", second)
	}
	if last != a2a.TaskStateCompleted || !strings.Contains(told.String(), "say ready") {
		t.Errorf("the stream ended with %s and told %q, want the agent to recall the first message", last, told.String())
	}
	read, err := over.GetTask(ctx, &a2a.GetTaskRequest{ID: second.ID})
	if err != nil {
		t.Fatalf("read the second task: %v", err)
	}
	if read.Status.State != a2a.TaskStateCompleted || saidIn(read) != told.String() {
		t.Errorf("second task is %s and says %q, want what its stream told: %q", read.Status.State, saidIn(read), told.String())
	}
	if len(read.History) != 1 || read.History[0].ID != next.ID {
		t.Errorf("history of the second task = %+v, want the message %s", read.History, next.ID)
	}

	// The tasks are the turns of one session.
	listed, err := remote.ListTasks(ctx, &a2a.ListTasksRequest{ContextID: first.ContextID})
	if err != nil || len(listed.Tasks) != 2 || listed.Tasks[0].ID != second.ID || listed.Tasks[1].ID != first.ID {
		t.Errorf("tasks of the context = %+v, %v; want the two tasks", listed, err)
	}
	var turns struct{ Turns []turn }
	if status := request(t, "GET", "/v1/sessions/"+first.ContextID+"/turns", "", &turns); status != http.StatusOK ||
		len(turns.Turns) != 2 || turns.Turns[0].ID != string(second.ID) || turns.Turns[1].ID != string(first.ID) {
		t.Errorf("turns of the context's session: got %d %+v, want the two tasks", status, turns.Turns)
	}

	// The stream of a client that asks for the activity extension tells the
	// events of the turn, and its task has the turn's record.
	watching := reaching(t, served, a2a.TransportProtocolJSONRPC, activity)
	acts := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("run echo done"))
	acts.ContextID = first.ContextID
	var acted *a2a.Task
	var events []string
	for update, err := range watching.SendStreamingMessage(ctx, &a2a.SendMessageRequest{Message: acts}) {
		if err != nil {
			t.Fatalf("stream of the message for a tool call: %v", err)
		}
		var metadata map[string]any
		switch update := update.(type) {
		case *a2a.Task:
			acted = update
		case *a2a.TaskStatusUpdateEvent:
			metadata = update.Metadata
		case *a2a.TaskArtifactUpdateEvent:
			metadata = update.Metadata
		}
		if event, _ := metadata[activity].(map[string]any); event != nil {
			events = append(events, fmt.Sprint(event["type"]))
		}
	}
	if acted == nil || !slices.Contains(events, "turn.started") || !slices.Contains(events, "tool.call") || events[len(events)-1] != "turn.completed" {
		t.Fatalf("the stream told the events %v of the task %+v, want those of a turn with a tool call", events, acted)
	}
	done, err := watching.GetTask(ctx, &a2a.GetTaskRequest{ID: acted.ID})
	if err != nil {
		t.Fatalf("read the task of the tool call: %v", err)
	}
	var kept map[string]any
	if status := request(t, "GET", "/v1/turns/"+string(acted.ID), "", &kept); status != http.StatusOK || !reflect.DeepEqual(done.Metadata[activity], kept) {
		t.Errorf("the task has the turn %+v, want the turn that the API returns: %d %+v", done.Metadata[activity], status, kept)
	}
	if plain, err := over.GetTask(ctx, &a2a.GetTaskRequest{ID: acted.ID}); err != nil || len(plain.Metadata) != 0 {
		t.Errorf("the task of a client that does not ask has the metadata %+v, %v", plain, err)
	}
}

// a2uiType is the media type of a part that carries an A2UI message.
const a2uiType = "application/a2ui+json"

// shows returns the message as a client sends it that shows the surfaces
// which agents draw.
func shows(message *a2a.Message) *a2a.Message {
	message.Metadata = map[string]any{"a2uiRendererCapabilities": map[string]any{
		"1.0": map[string]any{"supportedCatalogIds": []any{"urn:aviary:a2ui:v1"}},
	}}
	return message
}

// pressing returns the part that reports the action of a button on the
// surface, as an A2UI message.
func pressing(surface, name string, context map[string]any) *a2a.Part {
	part := a2a.NewDataPart(map[string]any{"version": "1.0", "action": map[string]any{
		"name": name, "surfaceId": surface, "sourceComponentId": "button",
		"timestamp": time.Now().UTC().Format(time.RFC3339), "context": context,
	}})
	part.MediaType = a2uiType
	return part
}

// drawnIn returns the A2UI messages that the message carries, as JSON.
func drawnIn(message *a2a.Message) string {
	var drawn strings.Builder
	if message == nil {
		return ""
	}
	for _, part := range message.Parts {
		if part.MediaType == a2uiType {
			encoded, _ := json.Marshal(part.Data())
			drawn.Write(encoded)
		}
	}
	return drawn.String()
}

// A message over A2A carries a file into the sandbox. An agent has show only
// for a client that says that it shows the agents' surfaces. Such a client
// gets a surface as A2UI messages while its task runs. A surface that the
// agent waits on makes its task require input, and a message to the task
// answers on it. A later message reports the action of a button on the
// surface of a task that has ended. The session is one throughout.
func surfacesOverA2A(t *testing.T) {
	remote := reaching(t, newAgent(t, harness(harnesses[0])), a2a.TransportProtocolJSONRPC)
	saying := func(context, text string, more ...*a2a.Part) *a2a.Message {
		message := a2a.NewMessage(a2a.MessageRoleUser, append([]*a2a.Part{a2a.NewTextPart(text)}, more...)...)
		message.ContextID = context
		return message
	}

	notes := a2a.NewRawPart([]byte("to do"))
	notes.Filename, notes.MediaType = "notes.txt", "text/plain"
	carried := told(t, remote, saying("", "run cat /home/.attachments/1/notes.txt", notes))
	context := carried.ContextID
	t.Cleanup(func() { end(t, context) })
	if carried.Status.State != a2a.TaskStateCompleted || !strings.Contains(saidIn(carried), "to do") {
		t.Errorf("the task of a message with a file is %s and says %q, want the file read", carried.Status.State, saidIn(carried))
	}

	// To a client that shows no surfaces, the agent has no tool that draws.
	figures := `{"ui": "<a2ui>\nsurface(\"figures\")\nroot = Stat(\"Trials\", 42)\n</a2ui>"}`
	if plain := told(t, remote, saying(context, "use aviary show "+figures)); !strings.Contains(saidIn(plain), "offers no tool show") {
		t.Errorf("the agent told a client that shows no surfaces %q, want it to have no show", saidIn(plain))
	}

	// A client that shows them gets the surface while the task runs, and in
	// the task's history afterwards.
	var drew *a2a.Task
	var streamed strings.Builder
	var last a2a.TaskState
	for update, err := range remote.SendStreamingMessage(ctx, &a2a.SendMessageRequest{Message: shows(saying(context, "use aviary show "+figures))}) {
		if err != nil {
			t.Fatalf("stream of the message that draws: %v", err)
		}
		switch update := update.(type) {
		case *a2a.Task:
			drew = update
		case *a2a.TaskStatusUpdateEvent:
			last = update.Status.State
			streamed.WriteString(drawnIn(update.Status.Message))
		}
	}
	if drew == nil || last != a2a.TaskStateCompleted || !strings.Contains(streamed.String(), `"surfaceId":"figures"`) {
		t.Fatalf("the stream of the message that draws ended with %s and drew %s, want the surface figures", last, streamed.String())
	}
	read, err := remote.GetTask(ctx, &a2a.GetTaskRequest{ID: drew.ID})
	if err != nil {
		t.Fatalf("read the task that drew: %v", err)
	}
	if len(read.History) != 2 || read.History[1].Role != a2a.MessageRoleAgent || drawnIn(read.History[1]) != streamed.String() ||
		!strings.Contains(saidIn(read), "Shown.") {
		t.Errorf("the task that drew has the history %+v and says %q, want the surface as its stream told it", read.History, saidIn(read))
	}

	// The agent waits on a draft: its task requires input, and a message to
	// the task answers on the surface.
	draft := `{"waits": "mail", "ui": "<a2ui>\nsurface(\"mail\")\n$/body = \"Hi Kim\"\nroot = Column([TextField(\"Body\", $/body), Button(Text(\"Send\"), action=Event(\"send_now\"))])\n</a2ui>"}`
	asked := told(t, remote, shows(saying(context, "use aviary show "+draft)))
	if asks := asked.Status.Message; asked.Status.State != a2a.TaskStateInputRequired || asks == nil || !strings.Contains(asks.Parts[0].Text(), `surface "mail"`) {
		t.Fatalf("the task of the agent that waits on a surface is %s with %+v, want it to require input on mail", asked.Status.State, asks)
	}
	answer := saying("", "Send it now", pressing("mail", "send_now", map[string]any{"body": "Hi Kim"}))
	answer.TaskID = asked.ID
	answered := told(t, remote, answer)
	if said := saidIn(answered); answered.ID != asked.ID || answered.Status.State != a2a.TaskStateCompleted ||
		!strings.Contains(said, "Send it now") || !strings.Contains(said, "send_now") {
		t.Errorf("the answered task %s is %s and says %q, want %s completed with the answer", answered.ID, answered.Status.State, said, asked.ID)
	}

	// A button of the surface that the agent did not wait on sends the next
	// message, which refers to the surface's task.
	pressed := shows(saying(context, "attached", pressing("figures", "win_back", map[string]any{"segment": "trial"})))
	pressed.ReferenceTasks = []a2a.TaskID{drew.ID}
	if said := saidIn(told(t, remote, pressed)); !strings.Contains(said, "win_back") || !strings.Contains(said, `"surfaceId":"figures"`) {
		t.Errorf("the model was told %q of the action, want win_back on figures", said)
	}

	// The harness that draws and the one that does not continue one
	// session.
	if recalled := saidIn(told(t, remote, saying(context, "recall"))); !strings.Contains(recalled, "run cat /home/.attachments/1/notes.txt") {
		t.Errorf("the agent recalled %q, want the first message of its session", recalled)
	}
}
