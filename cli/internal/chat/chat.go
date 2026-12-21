// Package chat lets a person talk to an agent over A2A in a terminal: it
// sends what the person writes, shows what the agent says as it comes, with
// a line for each tool call, thought and plan, and asks the person when the
// agent's harness asks for permission.
package chat

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"os"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aext/structuredinput"

	v1 "aviary/api/v1"
)

// Activity is the URI of Aviary's activity extension, with which an agent
// tells what it does in a turn besides what it says.
const Activity = "https://github.com/baleian/aviary/blob/main/docs/src/content/docs/reference/extensions/activity/v1.md"

// noteWidth is the most characters of a note's text that are shown.
const noteWidth = 100

// Remote is what a conversation uses of an A2A client.
type Remote interface {
	GetTask(ctx context.Context, request *a2a.GetTaskRequest) (*a2a.Task, error)
	SubscribeToTask(ctx context.Context, request *a2a.SubscribeToTaskRequest) iter.Seq2[a2a.Event, error]
	SendStreamingMessage(ctx context.Context, request *a2a.SendMessageRequest) iter.Seq2[a2a.Event, error]
	CancelTask(ctx context.Context, request *a2a.CancelTaskRequest) (*a2a.Task, error)
}

// Conversation is a conversation with an agent, in one session.
type Conversation struct {
	Records RecordReader
	Remote  Remote
	// Session is the session to continue, or empty for a new one. The
	// conversation sets it when the agent begins a session.
	Session string
	// Out shows what the agent says, and Notes the rest: what it does, the
	// session's ID, and what it asks.
	Out, Notes io.Writer
	// Prompt shows a prompt before each line that the conversation reads.
	Prompt bool
	// Interrupts are the person's interrupts: during a turn, one cancels
	// the turn, and otherwise it ends the conversation.
	Interrupts <-chan os.Signal
	// Retitle gives the session a title. The conversation titles a new
	// session by its first message, and takes the title that the harness
	// gives the conversation.
	Retitle func(ctx context.Context, session, title string) error

	lines <-chan string
	// mu serializes what the conversation shows, since an interrupt shows a
	// note while a turn streams.
	mu sync.Mutex
	// midline reports whether Out is in the middle of a line.
	midline bool
	// title is the title that the conversation gave the session last.
	title string
}

// Listen has the conversation read the person's lines from in.
func (c *Conversation) Listen(in io.Reader) {
	lines := make(chan string)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(in)
		scanner.Buffer(make([]byte, 64<<10), 1<<20)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()
	c.lines = lines
}

// read returns the person's next line, after the prompt, and false if there
// is none: the input ended or the person interrupted.
func (c *Conversation) read(ctx context.Context, prompt string) (string, bool) {
	if c.Prompt {
		fmt.Fprint(c.Notes, prompt)
	}
	select {
	case line, more := <-c.lines:
		return line, more
	case <-c.Interrupts:
		fmt.Fprintln(c.Notes)
		return "", false
	case <-ctx.Done():
		return "", false
	}
}

// Run sends each line that the person writes as a message, and shows the
// agent's turn, until the input ends or the person interrupts.
func (c *Conversation) Run(ctx context.Context) error {
	for {
		text, more := c.read(ctx, "> ")
		if !more {
			return ctx.Err()
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		if err := c.Say(ctx, text); err != nil {
			return err
		}
	}
}

// Say sends the agent a message, and shows its turn until the turn ends. When
// the agent's harness asks for permission, Say asks the person and passes the
// answer on.
func (c *Conversation) Say(ctx context.Context, text string) error {
	message := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(text))
	message.ContextID = c.Session
	t := &turn{conversation: c, text: text}
	for {
		if err := t.stream(ctx, message); errors.Is(err, errDropped) {
			c.note("interrupted before confirmation, check your sessions before sending again")
			return nil
		} else if err != nil {
			return err
		}
		if t.state != a2a.TaskStateInputRequired {
			return t.end()
		}
		answer, err := c.ask(ctx, t)
		if err != nil || answer == nil {
			return err
		}
		message = answer
	}
}

// Recall shows the turns, oldest first, as the conversation shows a turn:
// the message as its sender sent it, what the agent said and did, and how
// the turn ended, and says if the agent no longer remembers a turn. The
// turns are as the API lists them, newest first.
func (c *Conversation) Recall(turns []v1.Turn) {
	for i := len(turns) - 1; i >= 0; i-- {
		c.recall(turns[i])
	}
}

// recall shows a turn as Recall does.
func (c *Conversation) recall(recalled v1.Turn) {
	var message a2a.Message
	// The message is as its sender sent it, over A2A.
	_ = json.Unmarshal(recalled.Message, &message)
	sender := ""
	if recalled.Sender != nil {
		sender = recalled.Sender.Name
	}
	c.endLine()
	fmt.Fprintf(c.Notes, "%s> %s\n", sender, textOf(&message))
	t := &turn{conversation: c}
	for _, encoded := range recalled.Items {
		var item struct {
			Type, Text, Title, Kind, Status, Outcome string
			OptionID                                 string                 `json:"option_id"`
			ToolCall                                 struct{ Title string } `json:"tool_call"`
			Options                                  []struct{ ID, Name string }
			Entries                                  []struct{ Status string }
			Servers                                  []struct{ Name string }
		}
		// The items are the API's.
		_ = json.Unmarshal(encoded, &item)
		if item.Type != "thought" {
			t.flushThought()
		}
		switch item.Type {
		case "message":
			if t.written != 0 {
				item.Text = "\n\n" + item.Text
			}
			t.say(item.Text)
		case "thought":
			t.thought.WriteString(item.Text)
		case "tool_call":
			title := item.Title
			if title == "" {
				title = item.Kind
			}
			if item.Status == "failed" {
				title = "failed: " + title
			}
			c.note(title)
		case "plan":
			done := 0
			for _, entry := range item.Entries {
				if entry.Status == "completed" {
					done++
				}
			}
			c.note(fmt.Sprintf("plan: %d of %d steps done", done, len(item.Entries)))
		case "mcp_unsupported":
			for _, server := range item.Servers {
				c.note("the harness cannot use the MCP server " + server.Name)
			}
		case "approval":
			answer := item.Outcome
			for _, option := range item.Options {
				if option.ID == item.OptionID {
					answer = option.Name
				}
			}
			if answer == "" {
				answer = "not answered"
			}
			c.note("asked: " + item.ToolCall.Title + " → " + answer)
		}
	}
	t.flushThought()
	c.endLine()
	if notice := v1.ExecutionNotice(recalled.Execution); notice != "" {
		c.note(notice)
	}
	if recalled.NextItem != 0 || len(recalled.Excerpts) > 0 {
		c.note(fmt.Sprintf("Preview only. Read turn %d with aviary sessions read %s %d.", recalled.Seq, c.Session, recalled.Seq))
	}
	if recalled.Incomplete {
		c.note("The saved history is incomplete.")
	}
	switch recalled.State {
	case v1.TurnCancelled:
		c.note("cancelled")
	case v1.TurnFailed:
		why := ""
		if recalled.Failure != nil {
			if why = recalled.Failure.Message; why == "" {
				why = recalled.Failure.Reason
			}
		}
		c.note("failed: " + why)
	case v1.TurnExpired:
		c.note("expired in the queue")
	case v1.TurnQueued, v1.TurnRunning:
		c.note("the turn has not ended")
	}
	switch {
	case recalled.ForgottenAt == nil:
	case recalled.ForgottenAfter != "":
		c.note("the agent remembers this turn only up to approval request " + recalled.ForgottenAfter)
	default:
		c.note("the agent no longer remembers this turn")
	}
}

// turn is what a conversation knows of a turn as it streams.
type turn struct {
	conversation *Conversation
	// text is the message that began the turn.
	text string
	task *a2a.Task
	// Number of public text bytes already printed, including separators.
	written int64
	// thought is what the agent thinks, until it is shown.
	thought strings.Builder
	state   a2a.TaskState
	// status is the turn's last status message.
	status     *a2a.Message
	lastNotice string
}

var errDropped = errors.New("interrupted before confirmation")

// stream sends the message and shows what the stream tells until it ends.
// An interrupt cancels the turn, whose stream then tells how it ended.
func (t *turn) stream(ctx context.Context, message *a2a.Message) error {
	c := t.conversation
	streaming, stop := context.WithCancel(ctx)
	defer stop()
	var id a2a.TaskID
	if t.task != nil {
		id = t.task.ID
	}
	known := make(chan a2a.TaskID, 1)
	dropped := make(chan struct{})
	go func(id a2a.TaskID) {
		for {
			select {
			case id = <-known:
			case <-c.Interrupts:
				if id == "" {
					close(dropped)
					stop()
					return
				}
				c.note("cancelling")
				_, _ = c.Remote.CancelTask(context.WithoutCancel(ctx), &a2a.CancelTaskRequest{ID: id})
			case <-streaming.Done():
				return
			}
		}
	}(id)
	for event, err := range Send(streaming, c.Remote, message) {
		if err != nil {
			select {
			case <-dropped:
				return errDropped
			default:
			}
			return err
		}
		if task, isTask := event.(*a2a.Task); isTask && t.task == nil {
			t.task = task
			known <- task.ID
		}
		if err := t.tell(ctx, event); err != nil {
			return err
		}
	}
	return nil
}

// tell shows an event of a turn's stream.
func (t *turn) tell(ctx context.Context, event a2a.Event) error {
	c := t.conversation
	switch event := event.(type) {
	case *a2a.Task:
		if c.Session == "" {
			c.Session = event.ContextID
			c.note("session " + event.ContextID)
			c.retitle(ctx, t.text)
		}
		t.status, t.state = event.Status.Message, event.Status.State
		if record, ok := event.Metadata[Activity]; ok && c.Records != nil {
			if err := t.snapshot(ctx, record); err != nil {
				return err
			}
		} else {
			skip := t.written
			for _, artifact := range event.Artifacts {
				for _, part := range artifact.Parts {
					t.suffix(part.Text(), &skip)
				}
			}
		}
	case *a2a.TaskArtifactUpdateEvent:
		// A replacement is followed by its numbered activity snapshot.
		if !event.Append && event.Metadata == nil && c.Records != nil {
			break
		}
		for _, part := range event.Artifact.Parts {
			t.say(part.Text())
		}
	case *a2a.TaskStatusUpdateEvent:
		t.status, t.state = event.Status.Message, event.Status.State
		if activity, _ := event.Metadata[Activity].(map[string]any); activity["type"] == "turn.snapshot" {
			if err := t.snapshot(ctx, activity["data"]); err != nil {
				return err
			}
		} else {
			t.act(ctx, event.Metadata)
		}
	}
	if t.state == a2a.TaskStateWorking && t.status != nil && t.status.ID != t.lastNotice {
		if why := textOf(t.status); why != "" {
			c.note(why)
			t.lastNotice = t.status.ID
		}
	}
	return nil
}

// say shows what the agent says.
func (t *turn) say(text string) {
	if text == "" {
		return
	}
	t.flushThought()
	t.written += int64(len(text))
	c := t.conversation
	c.mu.Lock()
	defer c.mu.Unlock()
	fmt.Fprint(c.Out, text)
	c.midline = !strings.HasSuffix(text, "\n")
}

// act shows what the agent does, as the activity extension tells it.
func (t *turn) act(ctx context.Context, metadata map[string]any) {
	told, _ := metadata[Activity].(map[string]any)
	data, _ := told["data"].(map[string]any)
	field := func(name string) string {
		value, _ := data[name].(string)
		return value
	}
	if told["type"] != "thought.delta" {
		// A thought ends where the agent does something else.
		t.flushThought()
	}
	switch told["type"] {
	case "thought.delta":
		if begins, _ := data["begins"].(bool); begins {
			t.flushThought()
		}
		t.thought.WriteString(field("text"))
	case "tool.call":
		title := field("title")
		if title == "" {
			title = field("kind")
		}
		t.conversation.note(title)
	case "tool.update":
		if field("status") == "failed" {
			t.conversation.note("failed: " + field("title"))
		}
	case "plan.update":
		entries, _ := data["entries"].([]any)
		done := 0
		for _, entry := range entries {
			if status, _ := entry.(map[string]any)["status"].(string); status == "completed" {
				done++
			}
		}
		t.conversation.note(fmt.Sprintf("plan: %d of %d steps done", done, len(entries)))
	case "mcp.unsupported":
		t.conversation.note("the harness cannot use the MCP server " + field("name"))
	case "session.update":
		t.conversation.retitle(ctx, field("title"))
	}
}

// retitle gives the session the title of the text. A failure is a note,
// and the conversation goes on.
func (c *Conversation) retitle(ctx context.Context, text string) {
	title := Title(text)
	if c.Retitle == nil || title == "" || title == c.title {
		return
	}
	if err := c.Retitle(ctx, c.Session, title); err != nil {
		c.note("the session keeps its title: " + err.Error())
		return
	}
	c.title = title
}

// maxTitle is the most characters of a session's title.
const maxTitle = 200

// Title returns a session's title from the text: its first line that is not
// blank, cut to the most characters that a title has.
func Title(text string) string {
	for line := range strings.Lines(text) {
		if line = strings.TrimSpace(line); line != "" {
			if runes := []rune(line); len(runes) > maxTitle {
				return string(runes[:maxTitle])
			}
			return line
		}
	}
	return ""
}

// flushThought shows what the agent has thought since the last time.
func (t *turn) flushThought() {
	if thought := strings.Join(strings.Fields(t.thought.String()), " "); thought != "" {
		t.conversation.note("thinking: " + thought)
	}
	t.thought.Reset()
}

// end shows how the turn ended.
func (t *turn) end() error {
	t.flushThought()
	c := t.conversation
	c.endLine()
	why := textOf(t.status)
	switch t.state {
	case a2a.TaskStateCompleted:
		return nil
	case a2a.TaskStateCanceled:
		if why != "" {
			c.note(why)
		}
		c.note("cancelled")
		return nil
	case a2a.TaskStateFailed:
		return fmt.Errorf("the turn failed: %s", why)
	case a2a.TaskStateRejected:
		return fmt.Errorf("the turn expired: %s", why)
	}
	return fmt.Errorf("the turn's stream ended while it is %s", t.state)
}

// ask shows what the harness asks, and returns the message that answers with
// the option that the person chooses, or nil if the person gives none.
func (c *Conversation) ask(ctx context.Context, t *turn) (*a2a.Message, error) {
	t.flushThought()
	c.endLine()
	if LinkedQuestion(t.status) {
		return nil, fmt.Errorf("review the full request in session %s before answering in the app", c.Session)
	}
	request, err := structuredinput.ParseRequest(t.status)
	if err != nil {
		return nil, err
	}
	options := optionsOf(request)
	fmt.Fprintln(c.Notes, textOf(t.status))
	for i, option := range options {
		fmt.Fprintf(c.Notes, "  %d) %s\n", i+1, option.name)
	}
	for {
		line, more := c.read(ctx, "answer> ")
		if !more {
			return nil, ctx.Err()
		}
		chosen := strings.TrimSpace(line)
		if chosen == "" {
			continue
		}
		if n, err := strconv.Atoi(chosen); err == nil && n >= 1 && n <= len(options) {
			chosen = options[n-1].id
		}
		for _, option := range options {
			if strings.EqualFold(chosen, option.id) || strings.EqualFold(chosen, option.name) {
				return structuredinput.NewResponse(t.task, request, map[string]string{"option": option.id})
			}
		}
		if len(options) == 0 {
			// The agent reads the answer itself.
			return a2a.NewMessageForTask(a2a.MessageRoleUser, t.task, a2a.NewTextPart(chosen)), nil
		}
		fmt.Fprintf(c.Notes, "Choose a number from 1 to %d.\n", len(options))
	}
}

// option is an option of a request for permission.
type option struct {
	id, name string
}

// optionsOf returns the options of a request for permission, as its schema
// lists them, or none if it lists none.
func optionsOf(request *structuredinput.Request) []option {
	if request == nil || request.Schema == nil {
		return nil
	}
	chosen := request.Schema.Properties["option"]
	if chosen == nil {
		return nil
	}
	var options []option
	for _, each := range chosen.OneOf {
		if each.Const == nil {
			continue
		}
		id, _ := (*each.Const).(string)
		name := each.Title
		if name == "" {
			name = id
		}
		options = append(options, option{id: id, name: name})
	}
	return options
}

// textOf returns the text of the message's parts.
func textOf(message *a2a.Message) string {
	if message == nil {
		return ""
	}
	var texts []string
	for _, part := range message.Parts {
		if text := part.Text(); text != "" {
			texts = append(texts, text)
		}
	}
	return strings.Join(texts, "\n")
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return line
}

// note shows a line of what the conversation tells the person, cut to
// noteWidth characters.
func (c *Conversation) note(text string) {
	if utf8.RuneCountInString(text) > noteWidth {
		text = string([]rune(text)[:noteWidth-1]) + "…"
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.endLineLocked()
	fmt.Fprintln(c.Notes, "· "+text)
}

// endLine ends the line of what the agent says, if it has not ended.
func (c *Conversation) endLine() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.endLineLocked()
}

func (c *Conversation) endLineLocked() {
	if c.midline {
		fmt.Fprintln(c.Out)
		c.midline = false
	}
}
