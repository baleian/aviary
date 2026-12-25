package tui

import (
	"encoding/json"
	"errors"
	"iter"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aext/structuredinput"

	v1 "aviary/api/v1"
	"aviary/cli/internal/chat"
	"aviary/cli/internal/client"
)

// stream is a stream of a turn's task: the stream that a message begins, or
// a subscription to the task of a turn that goes on.
type stream struct {
	// task is the ID of the stream's task, once the stream tells it.
	task string
	// events has the stream's events, and is closed where the stream ends.
	events chan streamItem
	// sent is the turn of the message that began the stream, as the
	// transcript shows it until the task is known, and text is the message.
	sent *turnBlock
	text string
}

type streamItem struct {
	event a2a.Event
	err   error
}

// streamed is the next event of a stream, or its end: more is false where
// the stream ends, and err says why it failed.
type streamed struct {
	from  *stream
	event a2a.Event
	err   error
	more  bool
}

// question is an approval request of a turn that waits for a person.
type question struct {
	turn    *turnBlock
	task    a2a.TaskInfoProvider
	request *structuredinput.Request
	// what is what the harness is about to do.
	what    string
	call    toolCall
	options []option
}

// option is a possible answer to an approval request.
type option struct{ id, name string }

// streamOf returns a stream of the events that seq yields, which it reads
// until it ends or done is closed.
func streamOf(seq iter.Seq2[a2a.Event, error], done <-chan struct{}) *stream {
	s := &stream{events: make(chan streamItem, 64)}
	go func() {
		defer close(s.events)
		for event, err := range seq {
			select {
			case s.events <- streamItem{event, err}:
			case <-done:
				return
			}
			if err != nil {
				return
			}
		}
	}()
	return s
}

// blockOfTask returns the turn of a task, as the activity extension tells it
// in the task's metadata, with the message that began the turn.
func blockOfTask(task *a2a.Task) *turnBlock {
	var turn v1.Turn
	var initial string
	if record, found := task.Metadata[chat.Activity]; found {
		fields, _ := record.(map[string]any)
		initial, _ = fields["initial_message_id"].(string)
		encoded, _ := json.Marshal(record)
		// A record that cannot be read leaves the turn as the task has it.
		_ = json.Unmarshal(encoded, &turn)
	}
	turn.ID = string(task.ID)
	if turn.State == "" {
		turn.State = stateOf(task.Status.State)
	}
	turn.Waiting = task.Status.State == a2a.TaskStateInputRequired
	b := blockOf(turn)
	for _, m := range task.History {
		if initial != "" && m.ID == initial && m.Role == a2a.MessageRoleUser {
			b.said, b.others = textOf(m)
			if slices.ContainsFunc(b.excerpts, func(r v1.Excerpt) bool { return r.Item == 0 && r.Field == "message" }) && len(m.Parts) > 0 {
				b.said, b.others = m.Parts[0].Text(), nil
			}
			break
		}
	}
	return b
}

// stateOf returns the state of a turn whose task is in the state.
func stateOf(state a2a.TaskState) string {
	switch state {
	case a2a.TaskStateSubmitted:
		return v1.TurnQueued
	case a2a.TaskStateCompleted:
		return v1.TurnCompleted
	case a2a.TaskStateCanceled:
		return v1.TurnCancelled
	case a2a.TaskStateFailed:
		return v1.TurnFailed
	case a2a.TaskStateRejected:
		return v1.TurnExpired
	}
	return v1.TurnRunning
}

// ended reports whether a turn in the state has ended.
func ended(state string) bool {
	switch state {
	case v1.TurnCompleted, v1.TurnCancelled, v1.TurnFailed, v1.TurnExpired:
		return true
	}
	return false
}

// activityOf returns the event of the turn that an event of a stream tells,
// as the activity extension has it in the event's metadata.
func activityOf(metadata map[string]any) (string, json.RawMessage) {
	told, _ := metadata[chat.Activity].(map[string]any)
	eventType, _ := told["type"].(string)
	data, _ := json.Marshal(told["data"])
	return eventType, data
}

// apply changes the turn as an event of the turn tells, and returns the
// title that the harness gives the session, if the event gives one.
func (b *turnBlock) apply(eventType string, data json.RawMessage) (title string) {
	b.changed = true
	if strings.HasPrefix(eventType, "turn.") {
		var status v1.Turn
		if json.Unmarshal(data, &status) == nil {
			b.execution, b.incomplete = status.Execution, status.Incomplete
			if status.Failure != nil {
				b.why = status.Failure.Message
				if b.why == "" {
					b.why = status.Failure.Reason
				}
			}
		}
	}
	switch eventType {
	case "message.delta", "thought.delta":
		var piece struct {
			Text    string   `json:"text"`
			Content *content `json:"content"`
			Begins  bool     `json:"begins"`
		}
		_ = json.Unmarshal(data, &piece)
		kind := "message"
		if eventType == "thought.delta" {
			kind = "thought"
		}
		last := len(b.items) - 1
		continues := !piece.Begins && last >= 0 && b.items[last].Type == kind && (len(b.items[last].Content) > 0) == (piece.Content != nil)
		switch {
		case piece.Content != nil && continues:
			b.items[last].Content = append(b.items[last].Content, *piece.Content)
		case piece.Content != nil:
			b.items = append(b.items, item{Type: kind, Content: []content{*piece.Content}})
		case continues:
			b.items[last].Text += piece.Text
		default:
			b.items = append(b.items, item{Type: kind, Text: piece.Text})
		}
	case "plan.update":
		if i := b.find("plan", nil); i >= 0 {
			_ = json.Unmarshal(data, &b.items[i])
		} else {
			b.add("plan", data)
		}
	case "mcp.unsupported":
		b.add("mcp_unsupported", data)
	case "subagent.started":
		// Source positions count it, though the TUI doesn't draw it.
		b.add("subagent", data)
	case "approval.requested":
		b.add("approval", data)
	case "approval.resolved":
		if i := b.find("approval", data); i >= 0 {
			_ = json.Unmarshal(data, &b.items[i])
		}
	case "surface.update":
		// Source positions also count surfaces and answers the TUI doesn't draw.
		if b.find("surface", data) < 0 {
			b.add("surface", data)
		}
	case "surface.answered":
		b.items = append(b.items, item{Type: "answer"})
	case "session.update":
		var session struct {
			Title string `json:"title"`
		}
		_ = json.Unmarshal(data, &session)
		return session.Title
	case "turn.started":
		b.state = v1.TurnRunning
		if b.started.IsZero() {
			b.started = time.Now()
		}
	case "turn.rewound":
		// The turn's events follow again, from its start.
		b.items = nil
	case "turn.completed":
		b.state = v1.TurnCompleted
		var done struct {
			Usage *v1.Usage `json:"usage"`
		}
		if json.Unmarshal(data, &done) == nil && done.Usage != nil {
			b.used = done.Usage.TotalTokens
		}
	case "turn.failed":
		var failure v1.Failure
		_ = json.Unmarshal(data, &failure)
		if b.why = failure.Message; b.why == "" {
			b.why = failure.Reason
		}
		b.state = v1.TurnFailed
	case "turn.cancelled":
		b.state = v1.TurnCancelled
		var cancelled struct {
			By *v1.Sender `json:"by"`
		}
		if json.Unmarshal(data, &cancelled) == nil && cancelled.By != nil {
			b.cancelledBy = " by " + senderName(*cancelled.By)
		}
	case "turn.expired":
		b.state = v1.TurnExpired
	}
	return ""
}

func (b *turnBlock) tool(data json.RawMessage, metadata map[string]any) {
	b.changed = true
	i := b.find("tool_call", data)
	if i < 0 {
		i = len(b.items)
		b.items = append(b.items, item{Type: "tool_call"})
	}
	it := &b.items[i]
	told, _ := metadata[chat.Activity].(map[string]any)
	var added []v1.Excerpt
	if refs := told["excerpts"]; refs != nil {
		raw, _ := json.Marshal(refs)
		_ = json.Unmarshal(raw, &added)
	}
	if len(b.excerpts) > 0 || len(added) > 0 {
		fields := make(map[string]json.RawMessage)
		if json.Unmarshal(data, &fields) != nil || fields == nil {
			return
		}
		for _, ref := range added {
			fields[ref.Field] = nil
			switch ref.Field {
			case "input":
				it.Input = nil
			case "output":
				it.Output = nil
			case "content":
				it.Content = nil
			}
		}
		b.excerpts = slices.DeleteFunc(b.excerpts, func(ref v1.Excerpt) bool {
			name := ref.Field
			if name == "content.data" {
				name = "content"
			}
			_, changed := fields[name]
			return ref.Item == i+1 && changed
		})
		b.excerpts = append(b.excerpts, added...)
	}
	_ = json.Unmarshal(data, it)
}

func (b *turnBlock) add(kind string, data json.RawMessage) {
	var it item
	_ = json.Unmarshal(data, &it)
	it.Type = kind
	b.items = append(b.items, it)
}

// find returns the index of the last item of the kind with the ID that data
// has, or of the kind if data is nil, or -1.
func (b *turnBlock) find(kind string, data json.RawMessage) int {
	var id struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(data, &id)
	for i := len(b.items) - 1; i >= 0; i-- {
		if b.items[i].Type == kind && (data == nil || b.items[i].ID == id.ID) {
			return i
		}
	}
	return -1
}

// questionOf returns the approval request that a status asks a person, or
// nil if it asks none.
func questionOf(turn *turnBlock, task a2a.TaskInfoProvider, status a2a.TaskStatus) *question {
	if turn.execution != "" || status.State != a2a.TaskStateInputRequired || status.Message == nil {
		return nil
	}
	if chat.LinkedQuestion(status.Message) {
		return nil
	}
	request, err := structuredinput.ParseRequest(status.Message)
	if err != nil || request == nil || request.Schema == nil {
		return nil
	}
	// The status pairs its tool call with the request to answer. The
	// current page can end on another approval or omit this one entirely.
	var call *toolCall
	for _, part := range status.Message.Parts {
		data, _ := part.Data().(map[string]any)
		if raw, ok := data["toolCall"]; ok {
			encoded, err := json.Marshal(raw)
			if call != nil || err != nil || json.Unmarshal(encoded, &call) != nil || call == nil {
				return nil
			}
		}
	}
	if call == nil {
		return nil
	}
	q := &question{turn: turn, task: task, request: request, what: request.Schema.Title, call: *call}
	if chosen := request.Schema.Properties["option"]; chosen != nil {
		for _, each := range chosen.OneOf {
			if each.Const == nil {
				continue
			}
			id, _ := (*each.Const).(string)
			name := each.Title
			if name == "" {
				name = id
			}
			q.options = append(q.options, option{id, name})
		}
	}
	return q
}

// Streams that already supplied a snapshot handle their own retries.
// Paging through history must not start another retry loop.
func (s *chatScreen) followAll() tea.Cmd {
	var cmds []tea.Cmd
	for _, b := range s.blocks {
		if b.id != "" && b.by == nil && !ended(b.state) {
			cmds = append(cmds, s.followTask(b.id))
		}
	}
	cmds = append(cmds, s.followWaiting())
	return tea.Batch(cmds...)
}

// The waiting turn can fall outside the newest history page.
func (s *chatScreen) followWaiting() tea.Cmd {
	id := s.session.WaitingTurnID
	if id == "" || !s.loaded || len(s.sending) != 0 || s.block(id) != nil {
		return nil
	}
	return s.followTask(id)
}

// followTask reads the stream of the task of a turn that goes on.
func (s *chatScreen) followTask(task string) tea.Cmd {
	if s.remote == nil || s.followed[task] > 0 {
		return nil
	}
	id := a2a.TaskID(task)
	st := streamOf(chat.Subscribe(s.ctx, s.remote, id), s.ctx.Done())
	st.task = task
	s.followed[task]++
	return tea.Batch(s.pull(st), s.spinUp())
}

// pull returns the command that reads the stream's next event.
func (s *chatScreen) pull(st *stream) tea.Cmd {
	return func() tea.Msg {
		got, more := <-st.events
		return toMsg{s, streamed{st, got.event, got.err, more}}
	}
}

// told takes an event of the session: that a turn was queued, how full the
// context of the session's harness is, or how its sandbox is readied for a
// turn.
func (s *chatScreen) told(event client.Event) tea.Cmd {
	if event.Session != nil {
		s.session, s.toldSession = *event.Session, true
		if s.titling {
			// The request on its way gives the session this title.
			s.session.Title = s.wanted
		}
		s.layout()
		return s.followWaiting()
	}
	if event.Context != nil {
		s.window = event.Context
		return nil
	}
	if event.Sandbox != nil {
		switch event.Sandbox.State {
		case "starting", "waking":
			s.sandbox = event.Sandbox
		default:
			// The turn's harness is ready, or the turn ended.
			s.sandbox = nil
		}
		return nil
	}
	if event.Task == nil {
		return nil
	}
	return s.queued(*event.Task)
}

// queued takes the event that a turn of the session was queued. The screen
// follows a turn that it does not know of.
func (s *chatScreen) queued(event v1.SessionEvent) tea.Cmd {
	if b := s.block(event.Task); b != nil {
		if b.seq == 0 {
			b.seq = event.Seq
			s.put(b)
		}
		return nil
	}
	if len(s.sending) > 0 {
		// The turn may be that of a message that is being sent.
		s.held = append(s.held, event)
		return nil
	}
	b := &turnBlock{id: event.Task, seq: event.Seq, state: v1.TurnQueued, changed: true}
	if event.Sender != nil {
		b.sender, b.issuer, b.subject = event.Sender.Name, event.Sender.Issuer, event.Sender.Subject
	}
	s.put(b)
	s.refresh(false)
	return s.followTask(event.Task)
}

// follow takes what changes in the space: the screen's agent, which a line
// of the transcript tells, and the agent's deletion.
func (s *chatScreen) follow(change spaceChange) tea.Cmd {
	event := change.event
	if event == nil || change.space != s.space.Name || s.gone {
		return nil
	}
	switch {
	case event.Agent != nil && event.Agent.ID == s.agent.ID:
		s.agent = *event.Agent
		s.note("the agent changed")
	case event.Deleted != nil && event.Deleted.Kind == "agent" && event.Deleted.ID == s.agent.ID:
		s.gone = true
		s.note("the agent was deleted")
		s.layout()
	}
	return nil
}

// note adds a line to the transcript, after the turns that it has.
func (s *chatScreen) note(text string) {
	seq := 0
	for _, b := range s.blocks {
		seq = max(seq, b.seq)
	}
	s.put(&turnBlock{seq: seq, note: time.Now().Format("15:04") + " " + text})
	s.refresh(false)
}

// release takes the session's events that were held while messages were
// being sent, once none is.
func (s *chatScreen) release() tea.Cmd {
	if len(s.sending) > 0 {
		return nil
	}
	held := s.held
	s.held = nil
	var cmds []tea.Cmd
	for _, event := range held {
		cmds = append(cmds, s.queued(event))
	}
	cmds = append(cmds, s.followWaiting())
	return tea.Batch(cmds...)
}

// streamed takes the next event of a stream, or its end.
func (s *chatScreen) streamed(msg streamed) tea.Cmd {
	st := msg.from
	if !msg.more || msg.err != nil {
		return s.streamEnded(st, msg.err)
	}
	cmd := s.apply(st, msg.event)
	s.refresh(false)
	return tea.Batch(cmd, s.pull(st), s.spinUp())
}

// apply changes the turn of a stream's task as an event of the stream tells.
func (s *chatScreen) apply(st *stream, event a2a.Event) tea.Cmd {
	var cmds []tea.Cmd
	switch event := event.(type) {
	case *a2a.Task:
		b := blockOfTask(event)
		b.by = st
		if prev := s.block(b.id); ended(b.state) && (prev == nil || !ended(prev.state)) && s.own(b) {
			cmds = append(cmds, tea.Raw("\a"))
		}
		released := false
		if st.task == "" {
			// The agent took the message.
			st.task = b.id
			s.followed[b.id]++
			s.remove(st.sent)
			st.sent = nil
			s.sending = slices.DeleteFunc(s.sending, func(other *stream) bool { return other == st })
			if s.session.ID == "" {
				// The screen titles a new session by its first message.
				s.session.ID = event.ContextID
				cmds = append(cmds, s.listen(), s.retitle(st.text))
			}
			released = true
		}
		s.put(b)
		if released {
			// The held events of this task find its turn.
			cmds = append(cmds, s.release())
		}
		s.ask(b, event, event.Status)
	case *a2a.TaskStatusUpdateEvent:
		b := s.block(string(event.TaskID))
		if b == nil || b.by != st {
			return nil
		}
		eventType, data := activityOf(event.Metadata)
		wasEnded := ended(b.state)
		if eventType == "turn.snapshot" {
			var saved v1.Turn
			if json.Unmarshal(data, &saved) != nil || saved.ID != b.id {
				return nil
			}
			next := blockOf(saved)
			next.by, next.seen, next.said, next.others = st, b.seen, b.said, b.others
			for _, ref := range b.excerpts {
				if ref.Item == 0 && ref.Field == "message" {
					next.excerpts = append(next.excerpts, ref)
				}
			}
			*b = *next
		} else if eventType == "tool.call" || eventType == "tool.update" {
			b.tool(data, event.Metadata)
		} else if title := b.apply(eventType, data); title != "" && s.acts() {
			// The screen takes the title that the harness gives.
			cmds = append(cmds, s.retitle(title))
		}
		if eventType == "turn.started" {
			s.sandbox = nil
		}
		b.state = stateOf(event.Status.State)
		b.waiting = event.Status.State == a2a.TaskStateInputRequired
		if ended(b.state) && b.ended.IsZero() {
			b.ended = time.Now()
		}
		if ended(b.state) && !wasEnded && s.own(b) {
			cmds = append(cmds, tea.Raw("\a"))
		}
		if b.state == v1.TurnFailed && b.why == "" {
			b.why, _ = textOf(event.Status.Message)
		}
		s.ask(b, &a2a.Task{ID: event.TaskID, ContextID: event.ContextID}, event.Status)
	case *a2a.TaskArtifactUpdateEvent:
		b := s.block(string(event.TaskID))
		if b == nil || b.by != st {
			return nil
		}
		b.apply(activityOf(event.Metadata))
	}
	return tea.Batch(cmds...)
}

// ask shows the approval request that the status of a turn asks, if it
// asks one, and else hides the one that the turn asked.
func (s *chatScreen) ask(b *turnBlock, task a2a.TaskInfoProvider, status a2a.TaskStatus) {
	if !s.acts() {
		return
	}
	q := questionOf(b, task, status)
	switch {
	case q == nil:
		if s.asking != nil && s.asking.turn.id == b.id {
			s.asking = nil
			s.layout()
		}
		return
	case s.asking == nil || s.asking.turn.id != b.id || s.asking.request.ID != q.request.ID:
		// The cursor stays on its option while the same request is asked.
		s.choice = 0
	}
	s.asking = q
	s.layout()
}

// A subscription can fail before the first snapshot supplies the turn.
func (s *chatScreen) needsTask(id string) bool {
	if b := s.block(id); b != nil {
		return !ended(b.state)
	}
	return id != "" && id == s.session.WaitingTurnID
}

// streamEnded takes the end of a stream.
func (s *chatScreen) streamEnded(st *stream, err error) tea.Cmd {
	if st.task != "" {
		s.followed[st.task]--
	}
	if s.ctx.Err() != nil {
		return nil
	}
	if st.sent != nil {
		// The agent did not take the message: it goes back to the input.
		s.remove(st.sent)
		s.sending = slices.DeleteFunc(s.sending, func(other *stream) bool { return other == st })
		if strings.TrimSpace(s.input.Value()) == "" {
			s.input.SetValue(st.text)
		}
		s.layout()
		s.refresh(false)
		if err == nil {
			err = errors.New("the agent did not take the message")
		}
		return tea.Batch(refused(err), s.release())
	}
	switch {
	case !s.needsTask(st.task) || s.followed[st.task] > 0:
		if err != nil {
			return refused(err)
		}
		return nil
	case err != nil:
		return tea.Batch(refused(err), s.later(followAgain{st.task}, 3*time.Second))
	case s.asking != nil && s.asking.turn.id == st.task:
		// The stream of a task ends where it asks a person, and someone else
		// may answer: the screen looks again in a while.
		return s.later(followAgain{st.task}, 3*time.Second)
	}
	// The stream ended before the turn did.
	return s.later(followAgain{st.task}, time.Second)
}
