package e2e

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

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
// its stream tells what the agent says as its task has it afterwards.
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

	result, err := remote.SendMessage(ctx, &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("say ready"))})
	if err != nil {
		t.Fatalf("send a message: %v", err)
	}
	first, isTask := result.(*a2a.Task)
	if !isTask || first.ContextID == "" {
		t.Fatalf("the message was answered with %+v, want a task in a context", result)
	}
	t.Cleanup(func() { end(t, first.ContextID) })
	if first.Status.State != a2a.TaskStateCompleted || !strings.Contains(saidIn(first), "ready") {
		t.Errorf("first task is %s and says %q, want it completed with the reply", first.Status.State, saidIn(first))
	}

	// The other binding, in the same context, as a stream.
	over, err := a2aclient.NewFromEndpoints(ctx, []*a2a.AgentInterface{a2a.NewAgentInterface(address, a2a.TransportProtocolHTTPJSON)}, transports...)
	if err != nil {
		t.Fatal(err)
	}
	defer over.Destroy()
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
}
