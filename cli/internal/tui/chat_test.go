package tui

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aext/structuredinput"
	"github.com/google/jsonschema-go/jsonschema"

	v1 "aviary/api/v1"
	"aviary/cli/internal/chat"
	"aviary/cli/internal/client"
)

// fakeAgent is a fake of an agent over A2A: a message gets the events of the
// script for its text, an answer those for "answer" and its task, and a
// subscription those for "follow" and its task. A nil event in a script
// waits until a task is cancelled.
type fakeAgent struct {
	mu        sync.Mutex
	scripts   map[string][]a2a.Event
	refusals  map[string]error
	sent      []*a2a.Message
	cancelled []string
	// cancel is closed when a task is cancelled.
	cancel chan struct{}
}

func newFakeAgent(scripts map[string][]a2a.Event) *fakeAgent {
	return &fakeAgent{scripts: scripts, refusals: map[string]error{}, cancel: make(chan struct{})}
}

func (f *fakeAgent) SendStreamingMessage(ctx context.Context, request *a2a.SendMessageRequest) iter.Seq2[a2a.Event, error] {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, request.Message)
	name, _ := textOf(request.Message)
	if request.Message.TaskID != "" {
		name = "answer " + string(request.Message.TaskID)
	}
	return f.play(ctx, name)
}

func (f *fakeAgent) GetTask(_ context.Context, request *a2a.GetTaskRequest) (*a2a.Task, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if tasks := f.scripts["get "+string(request.ID)]; len(tasks) > 0 {
		return tasks[0].(*a2a.Task), nil
	}
	return nil, errors.New("no such task")
}

func (f *fakeAgent) SubscribeToTask(ctx context.Context, request *a2a.SubscribeToTaskRequest) iter.Seq2[a2a.Event, error] {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.play(ctx, "follow "+string(request.ID))
}

func (f *fakeAgent) CancelTask(_ context.Context, request *a2a.CancelTaskRequest) (*a2a.Task, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.cancelled) == 0 {
		close(f.cancel)
	}
	f.cancelled = append(f.cancelled, string(request.ID))
	return &a2a.Task{ID: request.ID}, nil
}

// play returns the events of the script with the name.
func (f *fakeAgent) play(ctx context.Context, name string) iter.Seq2[a2a.Event, error] {
	script, refusal := f.scripts[name], f.refusals[name]
	return func(yield func(a2a.Event, error) bool) {
		if refusal != nil {
			yield(nil, refusal)
			return
		}
		for _, event := range script {
			if event == nil {
				select {
				case <-f.cancel:
				case <-ctx.Done():
					return
				}
				continue
			}
			if !yield(event, nil) {
				return
			}
		}
	}
}

// messages returns the messages that the agent was sent.
func (f *fakeAgent) messages() []*a2a.Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*a2a.Message(nil), f.sent...)
}

// taskOf returns the task of a turn as Aviary streams it: with the message
// that began it, and its record in the metadata.
func taskOf(id, session string, seq int, state a2a.TaskState, said, sender string, items ...map[string]any) *a2a.Task {
	task := &a2a.Task{ID: a2a.TaskID(id), ContextID: session, Status: a2a.TaskStatus{State: state}}
	task.History = []*a2a.Message{a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(said))}
	record := map[string]any{"id": id, "initial_message_id": task.History[0].ID, "session_id": session, "seq": seq, "state": stateOf(state), "items": items}
	if sender != "" {
		record["sender"] = map[string]any{"issuer": "https://idp.example.com", "subject": sender, "name": sender}
	}
	task.Metadata = map[string]any{chat.Activity: record}
	return task
}

// statusOf returns the status update of a task that tells an event of its
// turn.
func statusOf(id, session string, state a2a.TaskState, eventType string, data map[string]any) *a2a.TaskStatusUpdateEvent {
	event := &a2a.TaskStatusUpdateEvent{TaskID: a2a.TaskID(id), ContextID: session, Status: a2a.TaskStatus{State: state}}
	event.Metadata = map[string]any{chat.Activity: map[string]any{"type": eventType, "data": data}}
	return event
}

// pieceOf returns the artifact update of a task with a piece of what the
// agent says.
func pieceOf(id, session, text string, begins bool) *a2a.TaskArtifactUpdateEvent {
	data := map[string]any{"text": text}
	if begins {
		data["begins"] = true
	}
	return &a2a.TaskArtifactUpdateEvent{
		TaskID: a2a.TaskID(id), ContextID: session, Append: !begins,
		Artifact: &a2a.Artifact{ID: "response", Parts: a2a.ContentParts{a2a.NewTextPart(text)}},
		Metadata: map[string]any{chat.Activity: map[string]any{"type": "message.delta", "data": data}},
	}
}

func permissionCall() *a2a.Part {
	return a2a.NewDataPart(map[string]any{"toolCall": map[string]any{"title": "rm -r build", "kind": "execute", "input": map[string]any{"command": "rm -r build"}}})
}

var permission = &structuredinput.Request{ID: "1", Schema: &jsonschema.Schema{
	Type: "object", Title: "rm -r build",
	Properties: map[string]*jsonschema.Schema{"option": {Type: "string", OneOf: []*jsonschema.Schema{
		{Const: jsonschema.Ptr[any]("once"), Title: "Allow once"},
		{Const: jsonschema.Ptr[any]("no"), Title: "Reject"},
	}}},
	Required: []string{"option"},
}}

// atReviewer opens the UI at the agent reviewer of team-a, with the agent.
func atReviewer(t *testing.T, responses map[string]any, agent *fakeAgent) (*api, *app) {
	t.Helper()
	fake, api := serve(t, responses)
	a := open(t, api, "team-a", agent)
	press(t, a, "a", "enter")
	return fake, a
}

// A new session begins with its first message, which titles it until the
// harness gives a title, and the conversation shows the agent's turn as it
// streams.
func TestANewSession(t *testing.T) {
	responses := installation()
	sessions(responses)
	session := v1.Session{Owner: ada, ID: "s9", AgentID: "a1", Sandbox: "awake"}
	responses["GET /v1/sessions/s9"] = session
	var titles []string
	responses["PUT /v1/sessions/s9"] = func(body string) any {
		// As the API does, the session takes the title.
		var titled struct{ Title string }
		_ = json.Unmarshal([]byte(body), &titled)
		titles = append(titles, titled.Title)
		session.Title = titled.Title
		responses["GET /v1/sessions/s9"] = session
		return session
	}
	agent := newFakeAgent(map[string][]a2a.Event{
		"What day is it?": {
			taskOf("t9", "s9", 1, a2a.TaskStateSubmitted, "What day is it?", "ada"),
			statusOf("t9", "s9", a2a.TaskStateWorking, "turn.started", nil),
			statusOf("t9", "s9", a2a.TaskStateWorking, "session.update", map[string]any{"title": "The date"}),
			statusOf("t9", "s9", a2a.TaskStateWorking, "thought.delta", map[string]any{"text": "The date", "begins": true}),
			statusOf("t9", "s9", a2a.TaskStateWorking, "thought.delta", map[string]any{"text": " first."}),
			statusOf("t9", "s9", a2a.TaskStateWorking, "tool.call", map[string]any{"id": "c1", "title": "date", "status": "pending"}),
			statusOf("t9", "s9", a2a.TaskStateWorking, "tool.update", map[string]any{"id": "c1", "status": "completed",
				"output": map[string]any{"stdout": "Sunday\n", "exit_code": 0}}),
			pieceOf("t9", "s9", "It is", true),
			pieceOf("t9", "s9", " Sunday.", false),
			statusOf("t9", "s9", a2a.TaskStateCompleted, "turn.completed", map[string]any{"stop_reason": "end_turn"}),
		},
		"Thanks": {
			taskOf("t10", "s9", 2, a2a.TaskStateWorking, "Thanks", "ada"),
			statusOf("t10", "s9", a2a.TaskStateCompleted, "turn.completed", nil),
		},
	})
	fake, a := atReviewer(t, responses, agent)
	press(t, a, "n")
	shows(t, a, "reviewer · New session", "A new session with reviewer: the first message begins it, and titles it.", "› Write a message")

	typing(t, a, "What day is it?")
	press(t, a, "enter")
	shows(t, a, "reviewer · The date", "● awake", "ada › What day is it?", "∴ The date first.",
		"● date", "└ Sunday", "It is Sunday.")
	fake.mu.Lock()
	given := slices.Clone(titles)
	fake.mu.Unlock()
	if !slices.Equal(given, []string{"What day is it?", "The date"}) {
		t.Errorf("the titles that the screen gave the session = %q, want its first message's, then the harness's", given)
	}
	if sent := agent.messages(); len(sent) != 1 || sent[0].ContextID != "" {
		t.Errorf("the first message continues a session: %+v", sent)
	}

	typing(t, a, "Thanks")
	press(t, a, "enter")
	shows(t, a, "ada › Thanks")
	if sent := agent.messages(); len(sent) != 2 || sent[1].ContextID != "s9" {
		t.Errorf("the second message does not continue the session: %+v", sent)
	}
	shown := screenOf(a)
	if strings.Index(shown, "What day is it?\n") > strings.Index(shown, "ada › Thanks") {
		t.Errorf("the turns are not in order:\n%s", shown)
	}
}

func TestFirstTaskNeedsApproval(t *testing.T) {
	me := installation()["GET /v1/me"].(v1.Me)
	me.Admin = true
	s := newChat(&env{ctx: t.Context(), me: me}, v1.Space{}, v1.Agent{}, v1.Session{})
	task := taskOf("t1", "s1", 1, a2a.TaskStateWorking, "Clean up", me.Subject)
	asks, err := structuredinput.NewRequestEvent(task, permission, permissionCall())
	if err != nil {
		t.Fatal(err)
	}
	task.Status = asks.Status
	s.apply(&stream{}, task)
	if s.asking == nil || s.asking.turn.id != "t1" {
		t.Fatal("the owner missed an approval before the first session update")
	}
}

// When the agent's harness asks for permission, the conversation shows the
// options in place of the input, and sends the one chosen.
func TestAnApproval(t *testing.T) {
	responses := installation()
	sessions(responses)
	asks, err := structuredinput.NewRequestEvent(&a2a.Task{ID: "t3", ContextID: "s1"}, permission,
		a2a.NewTextPart("Permission required: rm -r build."), permissionCall())
	if err != nil {
		t.Fatal(err)
	}
	asks.Metadata = map[string]any{chat.Activity: map[string]any{"type": "approval.requested", "data": map[string]any{
		"id": "1", "tool_call": map[string]any{"title": "rm -r build"},
		"options": []any{map[string]any{"id": "once", "name": "Allow once"}, map[string]any{"id": "no", "name": "Reject"}},
	}}}
	agent := newFakeAgent(map[string][]a2a.Event{
		"Clean up": {taskOf("t3", "s1", 3, a2a.TaskStateWorking, "Clean up", "ada"), asks},
		"answer t3": {
			taskOf("t3", "s1", 3, a2a.TaskStateWorking, "Clean up", "ada", map[string]any{
				"type": "approval", "id": "1", "tool_call": map[string]any{"title": "rm -r build"},
				"options": []any{map[string]any{"id": "once", "name": "Allow once"}, map[string]any{"id": "no", "name": "Reject"}},
				"outcome": "selected", "option_id": "no",
			}),
			pieceOf("t3", "s1", "I kept the build.", true),
			statusOf("t3", "s1", a2a.TaskStateCompleted, "turn.completed", nil),
		},
	})
	_, a := atReviewer(t, responses, agent)
	press(t, a, "enter")
	typing(t, a, "Clean up")
	press(t, a, "enter")
	shows(t, a, "? Permission: rm -r build", "▸ 1. Allow once", "2. Reject", "? rm -r build → waits for an answer")

	press(t, a, "down", "enter")
	sent := agent.messages()
	if len(sent) != 2 || sent[1].TaskID != "t3" {
		t.Fatalf("the answer was not sent to the task: %+v", sent)
	}
	answer, _ := json.Marshal(sent[1])
	if !strings.Contains(string(answer), `"option":"no"`) {
		t.Errorf("the answer = %s, want the option no", answer)
	}
	shows(t, a, "? rm -r build → Reject", "I kept the build.", "› Write a message")
	if strings.Contains(screenOf(a), "Permission:") {
		t.Errorf("the request is still asked:\n%s", screenOf(a))
	}
}

func TestARefusedAnswer(t *testing.T) {
	responses := installation()
	sessions(responses)
	task := taskOf("t3", "s1", 3, a2a.TaskStateWorking, "Clean up", "ada")
	asks, err := structuredinput.NewRequestEvent(task, permission, permissionCall())
	if err != nil {
		t.Fatal(err)
	}
	agent := newFakeAgent(map[string][]a2a.Event{
		"Clean up": {task, asks},
		"get t3":   {taskOf("t3", "s1", 3, a2a.TaskStateCompleted, "Clean up", "ada")},
	})
	agent.refusals["answer t3"] = a2a.NewError(a2a.ErrUnsupportedOperation, "the request is closed")
	agent.refusals["follow t3"] = a2a.NewError(a2a.ErrUnsupportedOperation, "the task has ended")
	_, a := atReviewer(t, responses, agent)
	press(t, a, "enter")
	typing(t, a, "Clean up")
	press(t, a, "enter")
	shows(t, a, "Allow once")
	press(t, a, "1")
	shows(t, a, "the request is closed")
	// The next subscription can still recover the finished task.
	s := a.top().(*chatScreen)
	settle(t, a, s.update(followAgain{"t3"}))
	if b := s.block("t3"); b == nil || b.state != v1.TurnCompleted {
		t.Fatal("lost the final task after a refused answer")
	}
	if sent := agent.messages(); len(sent) != 2 || sent[1].TaskID != "t3" {
		t.Fatalf("expected one answer to t3, got %+v", sent)
	}
}

// sessionSaid returns the events of a session's stream that tell the session.
func sessionSaid(t *testing.T, session v1.Session) sse {
	t.Helper()
	encoded, err := json.Marshal(session)
	if err != nil {
		t.Fatal(err)
	}
	return sse("event: session\ndata: " + string(encoded) + "\n\n")
}

// The head of a conversation follows the session as its events tell it: its
// sandbox as it sleeps, and its MCP servers, the first three by name and the
// rest counted.
func TestTheSessionAsItChanges(t *testing.T) {
	responses := installation()
	sessions(responses)
	responses["GET /v1/sessions/s1/events"] = sessionSaid(t, v1.Session{
		Owner: ada, ID: "s1", AgentID: "a1", Title: "Review the release notes", Sandbox: "asleep", McpServers: []v1.SessionMcpServer{
			{ID: "m1", Name: "docs"}, {ID: "m2", Name: "web"}, {ID: "m3", Name: "search"}, {ID: "m4", Name: "files"}, {ID: "m5", Name: "time"},
		},
	})
	_, a := atReviewer(t, responses, newFakeAgent(nil))
	press(t, a, "enter")
	shows(t, a, "MCP docs, web, search +2 · ○ asleep", "/mcp MCP servers")
}

// /mcp changes the MCP servers of the session's next turns, for an editor of
// the space: those of the space that the person picks, or the agent's.
func TestTheMcpServersOfTheSession(t *testing.T) {
	responses := installation()
	sessions(responses)
	on := v1.Session{Owner: ada, ID: "s1", AgentID: "a1", Title: "Review the release notes", Sandbox: "awake",
		McpServers: []v1.SessionMcpServer{{ID: "m1", Name: "docs"}}}
	responses["GET /v1/sessions/s1/events"] = sessionSaid(t, on)
	responses["GET /v1/mcp-servers?space=team-a"] = v1.McpServers{McpServers: []v1.McpServer{docs, {ID: "m2", Name: "web", Transport: v1.TransportHTTP}}}
	for _, route := range []string{"PUT /v1/sessions/s1/mcp-servers/m1", "PUT /v1/sessions/s1/mcp-servers/m2", "DELETE /v1/sessions/s1/mcp-servers"} {
		responses[route] = on
	}
	fake, a := atReviewer(t, responses, newFakeAgent(nil))
	press(t, a, "enter")
	shows(t, a, "MCP docs · ● awake")
	typing(t, a, "/mcp")
	press(t, a, "enter")
	// One list, with what each server's check found, and the agent's last.
	shows(t, a, "MCP servers of the session", "docs  the agent's  ✓ 1 tool", "web  ✓ 1 tool", "ctrl+r the agent's servers")
	if strings.Contains(screenOf(a), "Back to the agent's servers") {
		t.Error("the agent's servers are an option of the list")
	}
	press(t, a, "x", "down", "x", "enter")
	shows(t, a, "The session takes these MCP servers from its next message.")
	off, turnedOn := strings.TrimSpace(fake.body("PUT /v1/sessions/s1/mcp-servers/m1")), strings.TrimSpace(fake.body("PUT /v1/sessions/s1/mcp-servers/m2"))
	if off != `{"enabled":false}` || turnedOn != `{"enabled":true}` {
		t.Errorf("the requests sent docs %s and web %s, want docs off and web on", off, turnedOn)
	}
	if fake.called("DELETE /v1/sessions/s1/mcp-servers") {
		t.Error("the session's servers were reset")
	}
	// ctrl+r picks the agent's servers in the list, which enter takes.
	typing(t, a, "/mcp")
	press(t, a, "enter", "down", "x")
	shows(t, a, "✓ web  ✓ 1 tool")
	press(t, a, "ctrl+r")
	shows(t, a, "✓ docs  the agent's", "• web  ✓ 1 tool")
	press(t, a, "enter")
	shows(t, a, "The session takes its agent's MCP servers from its next message.")
	if !fake.called("DELETE /v1/sessions/s1/mcp-servers") {
		t.Error("the session's servers were not reset to the agent's")
	}
}

// Servers of the same name are told apart by the end of their IDs, in /mcp
// and in an agent's form: picking one picks it alone.
func TestServersOfTheSameName(t *testing.T) {
	first, second := "0193a8b0-aaaa-7000-8000-00000000a111", "0193a8b0-bbbb-7000-8000-00000000b222"
	responses := installation()
	sessions(responses)
	responses["GET /v1/sessions/s1/events"] = sessionSaid(t, v1.Session{Owner: ada, ID: "s1", AgentID: "a1", Sandbox: "awake"})
	responses["GET /v1/mcp-servers?space=team-a"] = v1.McpServers{McpServers: []v1.McpServer{
		{ID: first, Space: "team-a", Name: "web", Transport: v1.TransportHTTP},
		{ID: second, Space: "team-a", Name: "web", Transport: v1.TransportHTTP},
	}}
	for _, id := range []string{first, second} {
		responses["PUT /v1/sessions/s1/mcp-servers/"+id] = v1.Session{Owner: ada, ID: "s1"}
	}
	responses["POST /v1/agents"] = v1.Agent{ID: "a2", Name: "writer"}
	fake, a := atReviewer(t, responses, newFakeAgent(nil))
	press(t, a, "enter")
	typing(t, a, "/mcp")
	press(t, a, "enter")
	shows(t, a, "web #00a111", "web #00b222")
	press(t, a, "x", "enter")
	shows(t, a, "The session takes these MCP servers from its next message.")
	if !fake.called("PUT /v1/sessions/s1/mcp-servers/"+first) || fake.called("PUT /v1/sessions/s1/mcp-servers/"+second) {
		t.Error("picking the first of the servers named web did not turn on the first alone")
	}

	press(t, a, "esc", "esc", "n")
	typing(t, a, "writer")
	press(t, a, "enter", "enter", "enter", "enter", "enter")
	shows(t, a, "MCP servers", "web #00a111", "web #00b222")
	press(t, a, "x", "enter", "enter", "enter")
	var sent v1.Agent
	if err := json.Unmarshal([]byte(fake.body("POST /v1/agents")), &sent); err != nil || !slices.Equal(sent.McpServers, []string{first}) {
		t.Errorf("the agent's servers = %v, %v, want the first web alone", sent.McpServers, err)
	}
}

// To a member of the space, /mcp names the MCP servers of the session, which
// the space's editors change.
func TestTheMcpServersOfTheSessionForAMember(t *testing.T) {
	responses := installation()
	sessions(responses)
	member := team
	member.Role = "member"
	responses["GET /v1/spaces"] = v1.Spaces{Spaces: []v1.Space{{Name: "default", Role: "member"}, member}}
	responses["GET /v1/sessions/s1/events"] = sessionSaid(t, v1.Session{Owner: ada, ID: "s1", AgentID: "a1", Sandbox: "awake",
		McpServers: []v1.SessionMcpServer{{ID: "m1", Name: "docs"}, {ID: "m2", Name: "web"}}})
	_, a := atReviewer(t, responses, newFakeAgent(nil))
	press(t, a, "enter")
	typing(t, a, "/mcp")
	press(t, a, "enter")
	shows(t, a, "MCP servers: docs, web. To change them, you must own the session and have edit access to the space.")
}

// An administrator following another owner's work can stop it after
// confirmation, but cannot send a message or answer a question.
func TestAdministratorFollowingAnotherSession(t *testing.T) {
	responses := installation()
	sessions(responses)
	me := responses["GET /v1/me"].(v1.Me)
	me.Admin = true
	responses["GET /v1/me"] = me
	session := responses["GET /v1/sessions/s1"].(v1.Session)
	session.Owner = &v1.Sender{Issuer: me.Issuer, Subject: "mia", Name: "mia"}
	responses["GET /v1/sessions/s1"] = session
	responses["GET /v1/sessions/s1/events"] = sse("id: 1-0\nevent: task\n" +
		`data: {"task": "t3", "seq": 3, "sender": {"issuer": "https://idp.example.com", "subject": "mia", "name": "mia"}}` + "\n\n" +
		"id: 2-0\nevent: context\n" + `data: {"used": 18342, "size": 258400}` + "\n\n")
	task := taskOf("t3", "s1", 3, a2a.TaskStateWorking, "And the tests?", "mia")
	asks, err := structuredinput.NewRequestEvent(task, permission, permissionCall())
	if err != nil {
		t.Fatal(err)
	}
	agent := newFakeAgent(map[string][]a2a.Event{
		"follow t3": {task, pieceOf("t3", "s1", "Looking at them.", true), asks, nil},
	})
	_, a := atReviewer(t, responses, agent)
	press(t, a, "enter")
	shows(t, a, "mia › And the tests?", "Looking at them.", "ctrl+x: cancel mia's turn", "context 18k/258k (7%)", "only its owner can write here")
	typing(t, a, "1")
	press(t, a, "enter")
	if len(agent.messages()) != 0 || strings.Contains(screenOf(a), "Allow once") {
		t.Fatal("administrator could answer in another session")
	}
	press(t, a, "ctrl+x")
	shows(t, a, "Cancel mia's turn?")
	press(t, a, "y")
	agent.mu.Lock()
	defer agent.mu.Unlock()
	if got := strings.Join(agent.cancelled, ","); got != "t3" {
		t.Errorf("cancelled %q, want t3", got)
	}
}

func TestCancelQueuedMessage(t *testing.T) {
	responses := installation()
	sessions(responses)
	agent := newFakeAgent(map[string][]a2a.Event{
		"Thanks": {taskOf("t4", "s1", 4, a2a.TaskStateSubmitted, "Thanks", "ada")},
	})
	_, a := atReviewer(t, responses, agent)
	press(t, a, "enter")
	typing(t, a, "Thanks")
	press(t, a, "enter")
	shows(t, a, "ada › Thanks", "◌ queued", "ctrl+x: cancel your queued message")
	press(t, a, "ctrl+x")
	agent.mu.Lock()
	cancelled := strings.Join(agent.cancelled, ",")
	agent.mu.Unlock()
	if cancelled != "t4" {
		t.Errorf("cancelled %q, want the queued turn t4", cancelled)
	}
}

// A sandbox that starts or wakes for the turn that waits shows as the
// session's events tell it, until they tell that the turn's harness is
// ready, or the turn starts.
func TestTheSandboxAsItIsReadied(t *testing.T) {
	queued := []a2a.Event{taskOf("t3", "s1", 3, a2a.TaskStateSubmitted, "And the tests?", "mia"), nil}
	started := []a2a.Event{
		taskOf("t3", "s1", 3, a2a.TaskStateSubmitted, "And the tests?", "mia"),
		statusOf("t3", "s1", a2a.TaskStateWorking, "turn.started", nil), nil,
	}
	for name, c := range map[string]struct {
		states []string
		script []a2a.Event
		want   []string
	}{
		"starting": {[]string{"starting"}, queued, []string{"Starting a sandbox…", "◌ starting"}},
		"waking":   {[]string{"waking"}, queued, []string{"Waking the sandbox…", "◌ waking"}},
		"ready":    {[]string{"waking", "ready"}, queued, []string{"Waiting to start…", "● awake"}},
		"started":  {[]string{"waking"}, started, []string{"mia's turn runs…", "● awake"}},
	} {
		t.Run(name, func(t *testing.T) {
			responses := installation()
			sessions(responses)
			events := "id: 1-0\nevent: task\n" +
				`data: {"task": "t3", "seq": 3, "sender": {"issuer": "https://idp.example.com", "subject": "mia", "name": "mia"}}` + "\n\n"
			for _, state := range c.states {
				events += "event: sandbox\n" + `data: {"task": "t3", "state": "` + state + `"}` + "\n\n"
			}
			responses["GET /v1/sessions/s1/events"] = sse(events)
			_, a := atReviewer(t, responses, newFakeAgent(map[string][]a2a.Event{"follow t3": c.script}))
			press(t, a, "enter")
			shows(t, a, c.want...)
		})
	}
}

// How full the context is shows its share of the window, or its tokens if
// the size of the window is not known.
func TestTheContextShown(t *testing.T) {
	for window, want := range map[v1.ContextWindow]string{
		{Used: 18342, Size: 258400}: "context 18k/258k (7%)",
		{Used: 18342}:               "context 18k",
		{Used: 18}:                  "context 18",
	} {
		if shown := contextOf(window); shown != want {
			t.Errorf("contextOf(%+v) = %q, want %q", window, shown, want)
		}
	}
}

// A message that the agent does not take goes back to the input, and the
// refusal says why.
func TestARefusedMessage(t *testing.T) {
	responses := installation()
	sessions(responses)
	agent := newFakeAgent(nil)
	agent.refusals["Hello"] = errors.New("the queue is full")
	_, a := atReviewer(t, responses, agent)
	press(t, a, "enter")
	typing(t, a, "Hello")
	press(t, a, "enter")
	shows(t, a, "the queue is full", "› Hello")
	if strings.Contains(screenOf(a), "› Hello\n") && strings.Contains(screenOf(a), "ada › Hello") {
		t.Errorf("the message is left in the conversation:\n%s", screenOf(a))
	}
}

// A session that has ended shows its turns, without the input.
func TestAnEndedSession(t *testing.T) {
	responses := installation()
	sessions(responses)
	now := time.Now()
	responses["GET /v1/sessions/s2"] = v1.Session{Owner: ada, ID: "s2", AgentID: "a1", Title: "Old talk", CreatedAt: now, EndedAt: &now}
	responses["GET /v1/sessions/s2/turns?limit=50"] = v1.Turns{}
	_, a := atReviewer(t, responses, newFakeAgent(nil))
	press(t, a, "a", "down", "enter")
	shows(t, a, "Old talk", "ended", "The session has ended: someone ended it. Begin another with n on the agent's screen.")
	if strings.Contains(screenOf(a), "Write a message") {
		t.Errorf("an ended session takes messages:\n%s", screenOf(a))
	}
}

func TestSessionOwnerAcrossSignInChanges(t *testing.T) {
	anonymous := v1.Me{Kind: "anyone", Admin: true}
	signed := v1.Me{Kind: "person", Issuer: "issuer", Subject: "alice", Admin: true}
	owned := v1.Session{Owner: &v1.Sender{Issuer: signed.Issuer, Subject: signed.Subject}}
	if !actsOn(anonymous, v1.Session{}) || !actsOn(signed, owned) {
		t.Fatal("cannot use own session")
	}
	if actsOn(anonymous, owned) || actsOn(signed, v1.Session{}) || !manages(anonymous, owned) || !manages(signed, v1.Session{}) {
		t.Fatal("changing sign-in should leave only administrator controls")
	}
}

// A session of someone else is read, not written to: the input gives way to a
// line that says who writes, and an approval request waits for its owner.
func TestASessionOfSomeoneElse(t *testing.T) {
	responses := installation()
	sessions(responses)
	carol := &v1.Sender{Issuer: "https://idp.example.com", Subject: "carol", Name: "carol"}
	responses["GET /v1/sessions/s1"] = v1.Session{Owner: carol, ID: "s1", AgentID: "a1", Title: "Review the release notes", Sandbox: "awake"}
	responses["GET /v1/sessions/s1/events"] = sessionSaid(t, v1.Session{Owner: carol, ID: "s1", AgentID: "a1", Sandbox: "awake"})
	_, a := atReviewer(t, responses, newFakeAgent(nil))
	press(t, a, "enter")
	shows(t, a, "carol's session", "carol's session: only its owner can write here")
	typing(t, a, "hello")
	for _, text := range []string{"Write a message", "hello", "ctrl+x", "enter send"} {
		if strings.Contains(screenOf(a), text) {
			t.Errorf("a reader sees %q:\n%s", text, screenOf(a))
		}
	}
}

// A session ends with its agent, and the conversation says so at once.
func TestTheAgentOfTheSessionChanges(t *testing.T) {
	responses := installation()
	sessions(responses)
	_, a := atReviewer(t, responses, newFakeAgent(nil))
	press(t, a, "enter")
	change := func(event *client.SpaceEvent) {
		t.Helper()
		settle(t, a, func() tea.Msg { return spaceChange{space: "team-a", event: event} })
	}
	change(&client.SpaceEvent{Agent: &v1.Agent{ID: "a1", Name: "reviewer"}})
	shows(t, a, "the agent changed")
	change(&client.SpaceEvent{Deleted: &v1.Deleted{Kind: "agent", ID: "a1"}})
	shows(t, a, "the agent was deleted", "The session has ended: its agent was deleted.")
	if strings.Contains(screenOf(a), "Begin another") {
		t.Errorf("a session of a deleted agent suggests another:\n%s", screenOf(a))
	}
}

func TestUsageText(t *testing.T) {
	read, thought := int64(16000), int64(300)
	got := usageOf(v1.Usage{TotalTokens: 18200, InputTokens: 1100, OutputTokens: 900, CachedReadTokens: &read, ThoughtTokens: &thought})
	if want := "total 18k · input 1.1k · output 900 · cached read 16k · thought 300"; got != want {
		t.Errorf("usageOf = %q, want %q", got, want)
	}
}

// A short stream can end after only a prefix. GetTask supplies the entire
// saved reply, even when a fresh subscription would already be refused.
func TestRecoverChatStream(t *testing.T) {
	responses := installation()
	sessions(responses)
	final := taskOf("t3", "s1", 3, a2a.TaskStateCanceled, "Send", "ada",
		map[string]any{"type": "message", "text": "Full saved reply"},
		map[string]any{"type": "approval", "id": "1", "tool_call": map[string]any{"title": "remove files"}})
	record := final.Metadata[chat.Activity].(map[string]any)
	record["execution"], record["incomplete"] = v1.ExecutionUnknown, true
	agent := newFakeAgent(map[string][]a2a.Event{
		"Send":   {taskOf("t3", "s1", 3, a2a.TaskStateWorking, "Send", "ada"), pieceOf("t3", "s1", "Partial", true)},
		"get t3": {final},
	})
	_, a := atReviewer(t, responses, agent)
	press(t, a, "enter")
	typing(t, a, "Send")
	press(t, a, "enter")
	shows(t, a, "Full saved reply", "Outcome unknown", "saved history is incomplete")
	got := screenOf(a)
	if strings.Contains(got, "Partial") || strings.Contains(got, "waits for an answer") || len(agent.messages()) != 1 {
		t.Fatal(got)
	}
}

func TestQuarantinedApproval(t *testing.T) {
	task := taskOf("t", "s", 1, a2a.TaskStateWorking, "Send", "ada", map[string]any{"type": "approval", "id": "1", "tool_call": map[string]any{"title": "remove files"}})
	task.Metadata[chat.Activity].(map[string]any)["execution"] = v1.ExecutionQuarantined
	b := blockOfTask(task)
	got := b.render(view{width: 120})
	if !strings.Contains(got, "Session quarantined") || strings.Contains(got, "waits for") {
		t.Fatal(got)
	}
}

func TestShortHistoryPages(t *testing.T) {
	responses := installation()
	sessions(responses)
	first := "GET /v1/sessions/s1/turns?limit=50"
	older := responses[first].(v1.Turns).Turns
	responses[first] = v1.Turns{Turns: []v1.Turn{{
		ID: "t3", Seq: 3, State: "completed", Message: json.RawMessage(`{"parts":[{"text":"One more thing"}]}`),
	}}}
	responses["GET /v1/sessions/s1/turns?before=3&limit=50"] = v1.Turns{Turns: older[:1]}
	responses["GET /v1/sessions/s1/turns?before=2&limit=50"] = v1.Turns{Turns: older[1:]}
	_, a := atReviewer(t, responses, newFakeAgent(nil))
	press(t, a, "enter")
	for _, text := range []string{"And the docs?", "Review the release notes"} {
		_, cmd := a.Update(tea.KeyPressMsg{Code: tea.KeyPgUp})
		settle(t, a, cmd)
		shows(t, a, text)
	}
}

func TestApprovalOutsideHistoryPage(t *testing.T) {
	responses := installation()
	sessions(responses)
	session := responses["GET /v1/sessions/s1"].(v1.Session)
	session.WaitingTurnID = "t1"
	session.LastTurn = &v1.Turn{ID: "t3", Seq: 3, State: v1.TurnExpired}
	responses["GET /v1/sessions/s1"] = session
	responses["GET /v1/sessions/s1/events"] = sessionSaid(t, session)
	responses["GET /v1/sessions/s1/turns?limit=50"] = v1.Turns{Turns: []v1.Turn{*session.LastTurn}}
	responses["GET /v1/sessions/s1/turns?before=3&limit=50"] = v1.Turns{Turns: []v1.Turn{
		{ID: "t2", Seq: 2, State: v1.TurnExpired, Message: json.RawMessage(`{"parts":[{"text":"In between"}]}`)},
	}}
	responses["GET /v1/sessions/s1/turns?before=2&limit=50"] = v1.Turns{Turns: []v1.Turn{
		{ID: "t1", Seq: 1, State: v1.TurnRunning, Waiting: true},
	}}
	task := taskOf("t1", "s1", 1, a2a.TaskStateInputRequired, "Clean up", "ada")
	ask, err := structuredinput.NewRequestEvent(task, permission, permissionCall())
	if err != nil {
		t.Fatal(err)
	}
	task.Status = ask.Status
	agent := newFakeAgent(map[string][]a2a.Event{
		"follow t1": {task},
		"answer t1": {taskOf("t1", "s1", 1, a2a.TaskStateCompleted, "Clean up", "ada")},
	})
	fake, a := atReviewer(t, responses, agent)
	press(t, a, "enter")
	shows(t, a, "Allow once", "Reject")
	if fake.called("GET /v1/sessions/s1/turns?before=3&limit=50") {
		t.Fatal("loaded older history to find the approval")
	}
	s := a.top().(*chatScreen)
	waiting := s.block("t1")
	for range 2 {
		_, cmd := a.Update(tea.KeyPressMsg{Code: tea.KeyPgUp})
		settle(t, a, cmd)
	}
	shows(t, a, "In between", "Allow once")
	if len(s.blocks) != 3 || s.block("t1") != waiting || s.before != 1 {
		t.Fatal("merged pages lost a turn or duplicated the approval subscription")
	}
	press(t, a, "enter")
	if sent := agent.messages(); len(sent) != 1 || sent[0].TaskID != "t1" || s.asking != nil {
		t.Fatalf("approval not settled: %v", sent)
	}
}

func TestWaitingTurnAlreadyEnded(t *testing.T) {
	responses := installation()
	sessions(responses)
	first := "GET /v1/sessions/s1/turns?limit=50"
	responses[first] = v1.Turns{Turns: responses[first].(v1.Turns).Turns[:1]}
	task := taskOf("t1", "s1", 1, a2a.TaskStateCompleted, "Already answered", "ada")
	_, a := atReviewer(t, responses, newFakeAgent(map[string][]a2a.Event{"get t1": {task}}))
	press(t, a, "enter")
	s := a.top().(*chatScreen)
	session := s.session
	session.WaitingTurnID = "t1"
	event := client.Event{Session: &session}
	settle(t, a, s.told(event))
	if s.asking != nil || s.block("t1") == nil || s.told(event) != nil {
		t.Fatal("a late session update reopened a finished approval")
	}
}

func TestTruncatedTaskHistory(t *testing.T) {
	task := taskOf("t", "s", 1, a2a.TaskStateWorking, "start", "")
	answer := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("Allow once"))
	task.History = []*a2a.Message{answer}
	if got := blockOfTask(task); got.said != "" {
		t.Fatal(got.said)
	}
}

func TestReplacementSnapshot(t *testing.T) {
	responses := installation()
	sessions(responses)
	replacement := statusOf("t3", "s1", a2a.TaskStateCompleted, "turn.snapshot", map[string]any{
		"id": "t3", "seq": 3, "session_id": "s1", "state": "completed", "revision": 3,
		"items":    []any{map[string]any{"type": "message", "text": "Saved prefix"}},
		"excerpts": []any{map[string]any{"turn_id": "t3", "field": "text", "item": 1, "generation": 1, "end": 9000}},
	})
	agent := newFakeAgent(map[string][]a2a.Event{
		"Send": {taskOf("t3", "s1", 3, a2a.TaskStateWorking, "Send", "ada"), pieceOf("t3", "s1", "Partial", true), replacement},
	})
	_, a := atReviewer(t, responses, agent)
	press(t, a, "enter")
	typing(t, a, "Send")
	press(t, a, "enter")
	shows(t, a, "Saved prefix", "Send")
	if got := screenOf(a); strings.Contains(got, "Partial") || strings.Count(got, "Saved prefix") != 1 {
		t.Fatal(got)
	}
}

func TestLinkedQuestion(t *testing.T) {
	task := taskOf("t", "s", 1, a2a.TaskStateInputRequired, "Send", "ada")
	schema, err := permission.Part()
	if err != nil {
		t.Fatal(err)
	}
	task.Status.Message = a2a.NewMessageForTask(a2a.MessageRoleAgent, task, schema)
	b := blockOfTask(task)
	if questionOf(b, task, task.Status) != nil {
		t.Fatal("offered approval without a tool call")
	}
	task.Status.Message.Parts = append(task.Status.Message.Parts, permissionCall())
	if questionOf(b, task, task.Status) == nil {
		t.Fatal("missing options")
	}
	task.Status.Message.Parts = append(task.Status.Message.Parts, &a2a.Part{Content: a2a.URL("https://example.com/source")})
	if questionOf(b, task, task.Status) != nil {
		t.Fatal("offered approval without arguments")
	}
}

func TestApprovalPreviewTarget(t *testing.T) {
	for _, tc := range []struct {
		name, target string
		offPage      bool
	}{
		{"two open", "1", false},
		{"first answered, awaiting confirmation", "2", false},
		{"outside first page", "2", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			responses := installation()
			sessions(responses)
			approval := func(id, path string) map[string]any {
				return map[string]any{"id": id, "type": "approval", "tool_call": map[string]any{
					"kind": "edit", "title": "change file", "input": map[string]any{"command": "change " + path},
					"content": []any{map[string]any{"type": "diff", "path": path, "new_text": "add " + path}},
				}}
			}
			a, b := approval("1", "A.go"), approval("2", "B.go")
			items := []map[string]any{a, b}
			target, path, other := a, "A.go", "B.go"
			if tc.target == "2" {
				target, path, other = b, "B.go", "A.go"
				a["answer"] = map[string]any{"messageId": "yes"}
			}
			if tc.offPage {
				items = items[:1]
				for len(items) < 32 {
					items = append(items, map[string]any{"type": "thought", "text": "later"})
				}
			}
			task := taskOf("t3", "s1", 3, a2a.TaskStateInputRequired, "Review", "ada", items...)
			if tc.offPage {
				task.Metadata[chat.Activity].(map[string]any)["waiting_item"] = 33
			}
			req := *permission
			req.ID = tc.target
			schema := *req.Schema
			schema.Title = "change file"
			req.Schema = &schema
			status, err := structuredinput.NewRequestEvent(task, &req, a2a.NewDataPart(map[string]any{"toolCall": target["tool_call"]}))
			if err != nil {
				t.Fatal(err)
			}
			task.Status = status.Status
			agent := newFakeAgent(map[string][]a2a.Event{
				"Review":    {task},
				"answer t3": {taskOf("t3", "s1", 3, a2a.TaskStateCompleted, "Review", "ada")},
			})
			_, ui := atReviewer(t, responses, agent)
			press(t, ui, "enter")
			typing(t, ui, "Review")
			press(t, ui, "enter")
			bottom := ui.top().(*chatScreen).bottom(100)
			press(t, ui, "1")
			sent := agent.messages()
			if len(sent) != 2 {
				t.Fatalf("sent %d messages", len(sent))
			}
			meta, ok := structuredinput.GetPartMetadata(sent[1].Parts[0])
			if !ok || meta.ID != tc.target || !strings.Contains(bottom, "change "+path) || !strings.Contains(bottom, "add "+path) || strings.Contains(bottom, other) {
				t.Fatalf("answer ID %q, wanted %q and preview of %s, got %s", meta.ID, tc.target, path, bottom)
			}
		})
	}
}

func TestFollowingSurfaceToolSources(t *testing.T) {
	responses := installation()
	sessions(responses)
	responses["GET /v1/sessions/s1/events"] = sse("id: 1-0\nevent: task\n" + `data: {"task":"t3","seq":3}` + "\n\n")
	event := func(kind string, data map[string]any) *a2a.TaskStatusUpdateEvent {
		return statusOf("t3", "s1", a2a.TaskStateWorking, kind, data)
	}
	surface := event("surface.update", map[string]any{"id": "chart", "message": map[string]any{"createSurface": map[string]any{"surfaceId": "chart"}}})
	subagent := event("subagent.started", map[string]any{"id": "worker"})
	draw := event("tool.call", map[string]any{"id": "draw", "title": "Draw"})
	refs := []v1.Excerpt{
		{Source: v1.Source{TurnID: "t3", Item: 3, Field: "content", Generation: 1, End: 100}},
		{Source: v1.Source{TurnID: "t3", Item: 3, Field: "content.data", Generation: 1, End: 80000}},
	}
	draw.Metadata[chat.Activity].(map[string]any)["excerpts"] = refs
	inline := func(kind, id string) *a2a.TaskStatusUpdateEvent {
		return event(kind, map[string]any{"id": id, "content": []any{map[string]string{"type": "text", "text": "small"}}})
	}
	agent := newFakeAgent(map[string][]a2a.Event{
		"follow t3": {taskOf("t3", "s1", 3, a2a.TaskStateWorking, "Show chart", "mia"), surface, subagent, draw, inline("tool.call", "other"), nil},
	})
	_, a := atReviewer(t, responses, agent)
	press(t, a, "enter")
	s := a.top().(*chatScreen)
	b := s.block("t3")
	if b == nil || b.by == nil || b.find("tool_call", []byte(`{"id":"other"}`)) < 0 {
		t.Fatal("did not follow the second tool")
	}
	press(t, a, "ctrl+r")
	if details, ok := a.top().(*sourceScreen); !ok || len(details.choices) != 2 || details.choices[0].ref != refs[0] || details.choices[1].ref != refs[1] {
		t.Fatalf("another tool changed the available sources: %+v", b.excerpts)
	}
	press(t, a, "esc")
	s.apply(b.by, inline("tool.update", "draw"))
	if len(b.excerpts) != 0 {
		t.Fatalf("replaced tool kept old sources: %+v", b.excerpts)
	}
}
