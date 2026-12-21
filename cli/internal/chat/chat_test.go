package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"iter"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aext/structuredinput"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/google/jsonschema-go/jsonschema"

	v1 "aviary/api/v1"
)

// script is an agent that answers each message as the message says.
type script struct {
	// cancelled is closed when a task of the agent is cancelled.
	cancelled chan struct{}
}

// permission is what the agent asks before it removes files.
var permission = &structuredinput.Request{ID: "1", Schema: &jsonschema.Schema{
	Type: "object", Title: "rm -r build",
	Properties: map[string]*jsonschema.Schema{"option": {Type: "string", OneOf: []*jsonschema.Schema{
		{Const: jsonschema.Ptr[any]("once"), Title: "Allow once"},
		{Const: jsonschema.Ptr[any]("no"), Title: "Reject"},
	}}},
	Required: []string{"option"},
}}

// activity returns the metadata with which an agent of Aviary tells an event
// of a turn.
func activity(eventType string, data map[string]any) map[string]any {
	return map[string]any{Activity: map[string]any{"type": eventType, "data": data}}
}

func (s *script) Execute(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		if ec.StoredTask != nil {
			// The answer to the request for permission.
			result, err := new(structuredinput.Processor).Process(ctx, permission, ec.Message)
			if err != nil {
				yield(nil, err)
				return
			}
			var answer struct{ Option string }
			if !result.Accepted() || result.Decode(&answer) != nil {
				yield(result.NewRetryEvent(ec, a2a.NewTextPart("The answer was not taken.")))
				return
			}
			chunk := a2a.NewArtifactEvent(ec, a2a.NewTextPart("Removed with "+answer.Option+"."))
			if yield(chunk, nil) {
				yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCompleted, nil), nil)
			}
			return
		}
		if !yield(a2a.NewSubmittedTask(ec, ec.Message), nil) {
			return
		}
		working := func(metadata map[string]any) bool {
			event := a2a.NewStatusUpdateEvent(ec, a2a.TaskStateWorking, nil)
			event.Metadata = metadata
			return yield(event, nil)
		}
		switch ec.Message.Parts[0].Text() {
		case "hello":
			first := a2a.NewArtifactEvent(ec, a2a.NewTextPart("Hi"))
			next := a2a.NewArtifactUpdateEvent(ec, first.Artifact.ID, a2a.NewTextPart(" there"))
			next.Append = true
			_ = working(nil) && yield(first, nil) && yield(next, nil) &&
				yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCompleted, nil), nil)
		case "tools":
			_ = working(activity("thought.delta", map[string]any{"text": "Let me", "begins": true})) &&
				working(activity("thought.delta", map[string]any{"text": " look."})) &&
				working(activity("tool.call", map[string]any{"id": "t1", "title": "ls", "status": "pending"})) &&
				working(activity("tool.update", map[string]any{"id": "t1", "title": "ls", "status": "failed"})) &&
				working(activity("plan.update", map[string]any{"entries": []any{
					map[string]any{"content": "a", "status": "completed"}, map[string]any{"content": "b", "status": "pending"},
				}})) &&
				yield(a2a.NewArtifactEvent(ec, a2a.NewTextPart("Done")), nil) &&
				yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCompleted, nil), nil)
		case "rm":
			yield(structuredinput.NewRequestEvent(ec, permission,
				a2a.NewTextPart("Permission required: rm -r build.\nReply with one of: Allow once, Reject.")))
		case "titled":
			_ = working(activity("session.update", map[string]any{"title": "Greetings"})) &&
				working(activity("session.update", map[string]any{"title": "Greetings"})) &&
				yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCompleted, nil), nil)
		case "fail":
			message := a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart("the model is out of order"))
			yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateFailed, message), nil)
		case "wait":
			if working(nil) && yield(a2a.NewArtifactEvent(ec, a2a.NewTextPart("Working")), nil) {
				<-ctx.Done()
			}
		}
	}
}

func (s *script) Cancel(_ context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		close(s.cancelled)
		yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCanceled, nil), nil)
	}
}

// lockedBuffer is a buffer that a test reads while a conversation writes it.
type lockedBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

// talking returns a conversation with the scripted agent, which reads the
// person's lines from input, and the agent.
func talking(t *testing.T, input string) (*Conversation, *script, *lockedBuffer, *lockedBuffer) {
	t.Helper()
	agent := &script{cancelled: make(chan struct{})}
	server := httptest.NewServer(a2asrv.NewRESTHandler(a2asrv.NewHandler(agent)))
	t.Cleanup(server.Close)
	remote, err := NewAgent(t.Context(), server.URL, server.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { remote.Destroy() })
	out, notes := &lockedBuffer{}, &lockedBuffer{}
	c := &Conversation{Remote: remote, Out: out, Notes: notes, Interrupts: make(chan os.Signal, 1)}
	c.Listen(strings.NewReader(input))
	return c, agent, out, notes
}

func TestSaying(t *testing.T) {
	c, _, out, notes := talking(t, "")
	if err := c.Say(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	if out.String() != "Hi there\n" || c.Session == "" || notes.String() != "· session "+c.Session+"\n" {
		t.Errorf("out = %q, notes = %q, session %q", out, notes, c.Session)
	}

	c, _, out, notes = talking(t, "")
	if err := c.Say(context.Background(), "tools"); err != nil {
		t.Fatal(err)
	}
	want := "· session " + c.Session + "\n· thinking: Let me look.\n· ls\n· failed: ls\n· plan: 1 of 2 steps done\n"
	if out.String() != "Done\n" || notes.String() != want {
		t.Errorf("out = %q, notes = %q, want %q", out, notes, want)
	}

	c, _, _, _ = talking(t, "")
	if err := c.Say(context.Background(), "fail"); err == nil || err.Error() != "the turn failed: the model is out of order" {
		t.Errorf("a failed turn: %v", err)
	}
}

// A conversation titles a new session by its first message, and takes the
// title that the harness gives the conversation, once.
func TestTitling(t *testing.T) {
	c, _, _, notes := talking(t, "")
	var titles []string
	c.Retitle = func(_ context.Context, session, title string) error {
		if session != c.Session {
			t.Errorf("titled the session %q, want %q", session, c.Session)
		}
		titles = append(titles, title)
		return nil
	}
	for _, text := range []string{"titled", "hello", "titled"} {
		if err := c.Say(context.Background(), text); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(titles, []string{"titled", "Greetings"}) {
		t.Errorf("titles = %q, want the first message's, then the harness's", titles)
	}

	c.Retitle = func(context.Context, string, string) error { return errors.New("no such session") }
	c.title = ""
	if err := c.Say(context.Background(), "titled"); err != nil || !strings.Contains(notes.String(), "the session keeps its title: no such session") {
		t.Errorf("a title that the API refuses: %v, notes = %q", err, notes)
	}

	for text, want := range map[string]string{"  \n Fix the build \nand say why": "Fix the build", " ": "", strings.Repeat("é", 201): strings.Repeat("é", 200)} {
		if title := Title(text); title != want {
			t.Errorf("Title(%q) = %q, want %q", text, title, want)
		}
	}
}

// A request for permission shows its options, and the one that the person
// chooses goes to the agent, by its number or its name. An answer that is
// none of them is asked again.
func TestAnsweringRequestsForPermission(t *testing.T) {
	for _, answer := range []string{"1", "allow once", "once"} {
		c, _, out, notes := talking(t, "3\n"+answer+"\n")
		if err := c.Say(context.Background(), "rm"); err != nil {
			t.Fatal(err)
		}
		if out.String() != "Removed with once.\n" {
			t.Errorf("answer %q: out = %q", answer, out)
		}
		for _, shown := range []string{"Permission required: rm -r build.\n", "  1) Allow once\n  2) Reject\n", "Choose a number from 1 to 2.\n"} {
			if !strings.Contains(notes.String(), shown) {
				t.Errorf("answer %q: notes = %q, want %q", answer, notes, shown)
			}
		}
	}
	c, _, _, _ := talking(t, "")
	if err := c.Say(context.Background(), "rm"); err != nil {
		t.Errorf("a request without an answer: %v", err)
	}
}

// An interrupt during a turn cancels the turn.
func TestInterrupting(t *testing.T) {
	c, agent, out, notes := talking(t, "")
	interrupts := make(chan os.Signal, 1)
	c.Interrupts = interrupts
	said := make(chan error, 1)
	go func() { said <- c.Say(context.Background(), "wait") }()
	for deadline := time.Now().Add(5 * time.Second); out.String() != "Working"; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("out = %q", out)
		}
	}
	interrupts <- os.Interrupt
	select {
	case <-agent.cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("the turn was not cancelled")
	}
	select {
	case err := <-said:
		if err != nil || !strings.HasSuffix(notes.String(), "· cancelling\n· cancelled\n") {
			t.Errorf("Say = %v, notes = %q", err, notes)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Say did not return")
	}
}

// Run reads lines until the input ends, and sends each that is not blank.
func TestRunning(t *testing.T) {
	c, _, out, _ := talking(t, "hello\n\nhello\n")
	if err := c.Run(context.Background()); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if out.String() != "Hi there\nHi there\n" {
		t.Errorf("out = %q", out)
	}
}

// The turns of a session are shown oldest first, as a turn is shown while it
// streams: the message as its sender sent it, what the agent said and did,
// how the turn ended, and whether the agent still remembers the turn.
func TestRecalling(t *testing.T) {
	said := func(text string) json.RawMessage {
		encoded, err := json.Marshal(a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(text)))
		if err != nil {
			t.Fatal(err)
		}
		return encoded
	}
	items := func(items ...string) []json.RawMessage {
		encoded := make([]json.RawMessage, len(items))
		for i, item := range items {
			encoded[i] = json.RawMessage(item)
		}
		return encoded
	}
	asked := `{"type": "approval", "id": "1", "tool_call": {"title": "rm -r build"}, "options": [{"id": "once", "name": "Allow once"}]`
	now := time.Now()
	// As the API lists them, newest first.
	turns := []v1.Turn{
		{Seq: 4, State: v1.TurnRunning, Message: said("and you?"), Items: items(`{"type": "message", "text": "Let"}`)},
		{
			Seq: 3, State: v1.TurnCancelled, Message: said("again"), ForgottenAt: &now, ForgottenAfter: "1",
			Items: items(asked + `, "outcome": "cancelled"}`),
		},
		{
			Seq: 2, State: v1.TurnFailed, Sender: &v1.Sender{Name: "ada"}, Message: said("clean up"), ForgottenAt: &now,
			Failure: &v1.Failure{Reason: "timed_out", Message: "the turn ran for longer than 1h0m0s"},
			Items: items(
				asked+`, "outcome": "selected", "option_id": "once"}`,
				`{"type": "tool_call", "id": "t1", "title": "rm -r build", "status": "failed"}`,
				`{"type": "plan", "entries": [{"status": "completed"}, {"status": "pending"}]}`,
			),
		},
		{
			Seq: 1, State: v1.TurnCompleted, Message: said("hello"),
			Items: items(`{"type": "thought", "text": "Greet back."}`, `{"type": "message", "text": "Hi"}`, `{"type": "message", "text": "there"}`),
		},
	}
	var out, notes bytes.Buffer
	(&Conversation{Out: &out, Notes: &notes}).Recall(turns)
	if want := "Hi\n\nthere\nLet\n"; out.String() != want {
		t.Errorf("out = %q, want %q", out.String(), want)
	}
	want := "> hello\n· thinking: Greet back.\n" +
		"ada> clean up\n· asked: rm -r build → Allow once\n· failed: rm -r build\n· plan: 1 of 2 steps done\n" +
		"· failed: the turn ran for longer than 1h0m0s\n· the agent no longer remembers this turn\n" +
		"> again\n· asked: rm -r build → cancelled\n· cancelled\n· the agent remembers this turn only up to approval request 1\n" +
		"> and you?\n· the turn has not ended\n"
	if notes.String() != want {
		t.Errorf("notes =\n%s\nwant\n%s", notes.String(), want)
	}
}

type lostStream struct {
	Remote
	sends, gets, subscriptions int
}

func (s *lostStream) SendStreamingMessage(context.Context, *a2a.SendMessageRequest) iter.Seq2[a2a.Event, error] {
	s.sends++
	return func(yield func(a2a.Event, error) bool) {
		task := &a2a.Task{ID: "t", ContextID: "s", Status: a2a.TaskStatus{State: a2a.TaskStateWorking}}
		if yield(task, nil) && yield(a2a.NewArtifactEvent(task, a2a.NewTextPart("Hi")), nil) {
			yield(nil, errors.New("stream lost"))
		}
	}
}

func (s *lostStream) GetTask(context.Context, *a2a.GetTaskRequest) (*a2a.Task, error) {
	s.gets++
	task := &a2a.Task{ID: "t", ContextID: "s", Status: a2a.TaskStatus{State: a2a.TaskStateWorking}}
	text := "Hi"
	if s.gets > 1 {
		task.Status.State = a2a.TaskStateCanceled
		task.Status.Message = a2a.NewMessageForTask(a2a.MessageRoleAgent, task, a2a.NewTextPart(v1.ExecutionNotice(v1.ExecutionUnknown)))
		text += " there"
	}
	task.Artifacts = []*a2a.Artifact{a2a.NewArtifactEvent(task, a2a.NewTextPart(text)).Artifact}
	return task, nil
}

func (s *lostStream) SubscribeToTask(context.Context, *a2a.SubscribeToTaskRequest) iter.Seq2[a2a.Event, error] {
	s.subscriptions++
	return func(yield func(a2a.Event, error) bool) { yield(nil, errors.New("task ended")) }
}

func TestRecoverConversation(t *testing.T) {
	remote := &lostStream{}
	out, notes := new(bytes.Buffer), new(bytes.Buffer)
	c := Conversation{Remote: remote, Out: out, Notes: notes}
	if err := c.Say(t.Context(), "hi"); err != nil {
		t.Fatal(err)
	}
	if remote.sends != 1 || remote.gets != 2 || remote.subscriptions != 1 || out.String() != "Hi there\n" || !strings.Contains(notes.String(), "Outcome unknown") {
		t.Fatal(remote, out, notes)
	}
}

type sourceReader struct {
	RecordReader
	body    string
	offsets []int64
}

func (r *sourceReader) WriteSource(_ context.Context, session string, ref v1.Excerpt, start, end int64, out io.Writer) error {
	if session != "s" || ref.TurnID != "t" || ref.Generation != 8 || end > int64(len(r.body)) {
		return errors.New("unexpected source")
	}
	r.offsets = append(r.offsets, start)
	_, err := io.WriteString(out, r.body[start:end])
	return err
}

func TestSnapshotSuffix(t *testing.T) {
	const prefix = "🐈"
	body := strings.Repeat(prefix, 4096)
	reader := &sourceReader{body: body}
	out := new(bytes.Buffer)
	c := &Conversation{Records: reader, Out: out, Notes: io.Discard, Session: "s"}
	turn := turn{conversation: c, task: &a2a.Task{ID: "t"}}
	turn.say(prefix)
	for _, end := range []int{8192, 8192, len(body)} {
		record := map[string]any{"id": "t", "items": []any{map[string]any{"type": "message", "text": prefix}}, "excerpts": []any{map[string]any{"turn_id": "t", "item": 1, "field": "text", "end": end, "generation": 8}}}
		saved := &a2a.TaskStatusUpdateEvent{Metadata: map[string]any{Activity: map[string]any{"type": "turn.snapshot", "data": record}}}
		if err := turn.tell(t.Context(), saved); err != nil {
			t.Fatal(err)
		}
	}
	if out.String() != body || !slices.Equal(reader.offsets, []int64{4, 8192}) {
		t.Fatal(out.Len(), reader.offsets)
	}
	q := a2a.NewMessage(a2a.MessageRoleAgent, &a2a.Part{Content: a2a.URL("https://untrusted.invalid")})
	turn.status = q
	if msg, err := c.ask(t.Context(), &turn); err == nil || msg != nil {
		t.Fatal("approved partial input")
	}
}

type pagedReply struct {
	RecordReader
	reads []int
}

func (p *pagedReply) Items(_ context.Context, session, id string, revision int64, after int) (v1.ItemPage, error) {
	if session != "s" || id != "t" || revision != 4 {
		return v1.ItemPage{}, errors.New("unexpected page")
	}
	p.reads = append(p.reads, after)
	if after == 32 {
		return v1.ItemPage{Items: []json.RawMessage{json.RawMessage(`{"type":"message","text":"middle"}`)}, NextItem: 33}, nil
	}
	return v1.ItemPage{Items: []json.RawMessage{json.RawMessage(`{"type":"message","text":"last"}`)}}, nil
}

func TestSnapshotPages(t *testing.T) {
	for _, tc := range []struct {
		more  bool
		last  int
		reads []int
		want  string
	}{
		{false, 2049, []int{2048}, "first\n\nlast"},
		{true, 34, []int{32, 33}, "first\n\nmiddle\n\nlast"},
	} {
		reader := new(pagedReply)
		out := new(bytes.Buffer)
		c := &Conversation{Records: reader, Out: out, Notes: io.Discard, Session: "s"}
		tr := turn{conversation: c, task: &a2a.Task{ID: "t"}, state: a2a.TaskStateWorking}
		record := map[string]any{"id": "t", "revision": 4, "items": []any{map[string]string{"type": "message", "text": "first"}}, "next_item": 32, "last_message_item": tc.last, "more_messages": tc.more}
		if err := tr.snapshot(t.Context(), record); err != nil || len(reader.reads) != 0 || out.String() != "first" {
			t.Fatal(reader.reads, out, err)
		}
		tr.state = a2a.TaskStateCompleted
		if err := tr.snapshot(t.Context(), record); err != nil || !slices.Equal(reader.reads, tc.reads) || out.String() != tc.want {
			t.Fatal(reader.reads, out, err)
		}
	}
}
