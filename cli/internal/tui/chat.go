package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aext/structuredinput"
	"github.com/charmbracelet/x/ansi"

	v1 "aviary/api/v1"
	"aviary/cli/internal/chat"
	"aviary/cli/internal/client"
)

// turnsShown is how many of a session's newest turns a conversation shows.
const turnsShown = 50

// wholeShown is how many of the newest turns a conversation reads whole once
// it shows the previews of its turns. The rest are read whole when the
// conversation is expanded.
const wholeShown = 10

// sending is the state of the turn of a message that is being sent, until
// the agent takes it.
const sending = "sending"

// chatScreen is a conversation with an agent in a session: the session's
// turns, the oldest at the top, which follow the turns as they run, whoever
// sent them, and an input for the next message. A new conversation begins a
// session with its first message.
type chatScreen struct {
	env   *env
	space v1.Space
	agent v1.Agent
	// session is the session, whose ID is empty until the first message of
	// a new conversation begins it.
	session v1.Session
	// wanted is the title that the screen gives the session, and titling
	// reports that a request to give it one is on its way.
	wanted  string
	titling bool
	// window is how full the context of the session's harness is, as the
	// session's events last told it, if they have.
	window *v1.ContextWindow
	// sandbox is the session's last sandbox event while its sandbox starts
	// or wakes for a turn, until the turn's harness is ready.
	sandbox *v1.SandboxEvent
	// toldSession reports that the session's events told the session, which
	// they keep as it is from then on.
	toldSession bool
	// ctx is done when the screen closes, which ends its streams.
	ctx    context.Context
	stop   context.CancelFunc
	remote Remote
	// talkErr is why the screen cannot talk to the agent.
	talkErr error
	// blocks are the turns, in their order in the session; a turn whose
	// number is not known yet is last.
	blocks []*turnBlock
	// followed counts the streams of each task that the screen reads.
	followed map[string]int
	// sending are the streams of messages whose tasks are not known yet,
	// and held the session's events that came meanwhile, which may be of
	// those tasks.
	sending []*stream
	held    []v1.SessionEvent
	// lastEvent is the ID of the session's last event, after which the
	// session's events go on when their stream breaks.
	lastEvent string
	// asking is the approval request on the screen, and choice the option
	// under the cursor.
	asking *question
	choice int
	// gone is set once the space tells that the screen's agent is deleted.
	gone bool
	// cancelling is the turn of another person that the screen asks whether
	// to cancel.
	cancelling *turnBlock
	// sticky reports that the conversation shows its bottom as it changes,
	// and unseen that it changed below what is shown while it did not.
	sticky bool
	unseen bool
	// expanded shows every thought, tool call and plan entry in full.
	expanded bool
	// older is set while the turns before the oldest load, and noEarlier
	// once there are none.
	older, noEarlier bool
	// recalling is how many of the person's messages back the input has
	// gone, 0 if it has not, and draft is what the input held before.
	recalling int
	draft     string
	// mention is what follows the "@" of the mention that the input's cursor
	// ends, if inMention; paths are the files and folders that complete it,
	// and pathAt the one under the cursor. Esc hides the paths until the
	// mention changes.
	mention      string
	inMention    bool
	paths        []pathChoice
	pathAt       int
	pathsHidden  bool
	content      string
	contentWidth int
	scroll       viewport.Model
	input        textarea.Model
	spin         spinner.Model
	spinning     bool
	width        int
	height       int
	loaded       bool
	err          error
}

// Messages of a conversation.
type (
	chatLoaded struct {
		session v1.Session
		turns   []v1.Turn
		err     error
	}
	sessionTitled struct {
		title   string
		session v1.Session
		err     error
	}
	talking struct {
		remote Remote
		err    error
	}
	eventsOpened struct {
		events *client.Events
		err    error
	}
	sessionTold struct {
		events *client.Events
		event  client.Event
		err    error
	}
	listenAgain struct{}
	followAgain struct{ task string }
	cancelled   struct{ err error }
	olderLoaded struct {
		turns []v1.Turn
		// whole reports that the turns were read whole, not as previews.
		whole bool
		err   error
	}
	wholeLoaded struct {
		turns []v1.Turn
		err   error
	}
)

func newChat(e *env, space v1.Space, agent v1.Agent, session v1.Session) *chatScreen {
	ctx, stop := context.WithCancel(e.ctx)
	input := textarea.New()
	input.ShowLineNumbers = false
	input.Placeholder = "Write a message"
	input.DynamicHeight, input.MinHeight, input.MaxHeight, input.MaxContentHeight = true, 1, 8, 1000
	input.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("shift+enter", "ctrl+j", "alt+enter"))
	input.SetPromptFunc(2, func(info textarea.PromptInfo) string {
		if info.LineNumber == 0 {
			return "› "
		}
		return "  "
	})
	input.SetStyles(inputStyles())
	return &chatScreen{
		env: e, space: space, agent: agent, session: session, ctx: ctx, stop: stop, followed: map[string]int{}, sticky: true,
		scroll: viewport.New(), input: input,
		spin: spinner.New(spinner.WithSpinner(spinner.MiniDot), spinner.WithStyle(keyStyle)),
	}
}

// inputStyles returns the styles of the input, from the palette.
func inputStyles() textarea.Styles {
	styles := textarea.DefaultStyles(dark)
	styles.Focused.CursorLine = lipgloss.NewStyle()
	styles.Focused.Prompt = keyStyle
	styles.Focused.Placeholder = mutedStyle
	return styles
}

// repaint takes the palette again, as it changes while the screen is open.
func (s *chatScreen) repaint() {
	s.input.SetStyles(inputStyles())
	for _, b := range s.blocks {
		b.changed = true
	}
	s.refresh(false)
}

// acts reports whether the caller may send to the session, answer and
// cancel its turns, title it and end it: where callers do not sign in, an
// administrator or the session's owner, or anyone for a session that is not
// begun.
func (s *chatScreen) acts() bool {
	return s.session.ID == "" || actsOn(s.env.me, s.session)
}

// over reports that the session has ended, or that its agent is gone, which
// ends it.
func (s *chatScreen) over() bool {
	return s.session.EndedAt != nil || s.gone
}

// ownerOf returns the name of the session's owner, or empty if it is not
// known.
func ownerOf(session v1.Session) string {
	if session.Owner == nil {
		return ""
	}
	return cmpOr(session.Owner.Name, session.Owner.Subject)
}

// whose returns the owner's name as a possessive, such as "carol's", or
// "its owner's".
func whose(session v1.Session) string {
	if name := ownerOf(session); name != "" {
		return name + "'s"
	}
	return "its owner's"
}

// endedBecause says why a session ended, from its end reason.
func endedBecause(session v1.Session, gone bool) string {
	switch {
	case session.EndReason == "agent_deleted" || gone:
		return "its agent was deleted"
	case session.EndReason == "expired":
		return "it was idle too long"
	}
	return "someone ended it"
}

func (s *chatScreen) title() string {
	if s.session.ID == "" {
		return "New session"
	}
	return titleOf(s.session)
}

func (s *chatScreen) full() bool { return true }

// capturing reports that the input takes every key.
func (s *chatScreen) capturing() bool { return true }

func (s *chatScreen) close() { s.stop() }

func (s *chatScreen) init() tea.Cmd {
	cmds := []tea.Cmd{s.input.Focus(), s.connect()}
	if s.session.ID == "" {
		s.loaded = true
	} else {
		// The turns load once the session's events are read, so that none
		// is missed in between.
		cmds = append(cmds, s.listen())
	}
	return tea.Batch(cmds...)
}

// connect returns the command that makes the client of the agent.
func (s *chatScreen) connect() tea.Cmd {
	talk, ctx, agent := s.env.config.Talk, s.ctx, s.agent.ID
	return func() tea.Msg {
		if talk == nil {
			return toMsg{s, talking{err: errors.New("this UI does not talk to agents")}}
		}
		remote, err := talk(ctx, agent)
		return toMsg{s, talking{remote, err}}
	}
}

// listen returns the command that reads the session's events.
func (s *chatScreen) listen() tea.Cmd {
	e, ctx, id, after := s.env, s.ctx, s.session.ID, s.lastEvent
	return func() tea.Msg {
		events, err := e.api.SessionEvents(ctx, id, after)
		return toMsg{s, eventsOpened{events, err}}
	}
}

// next returns the command that reads the session's next event.
func (s *chatScreen) next(events *client.Events) tea.Cmd {
	return func() tea.Msg {
		event, err := events.Next()
		return toMsg{s, sessionTold{events, event, err}}
	}
}

// load returns the command that loads the session and its newest turns.
func (s *chatScreen) load() tea.Cmd {
	e, ctx, id := s.env, s.ctx, s.session.ID
	return func() tea.Msg {
		session, err := e.api.Session(ctx, id)
		if err != nil {
			return toMsg{s, chatLoaded{err: err}}
		}
		turns, err := e.api.Turns(ctx, id, 0, turnsShown, true)
		return toMsg{s, chatLoaded{session, turns, err}}
	}
}

// retitle gives the session a title from the text, as the screen does with
// the first message of a new session and with a title that the harness
// gives the conversation.
func (s *chatScreen) retitle(text string) tea.Cmd {
	title := chat.Title(text)
	if title == "" || title == s.wanted {
		return nil
	}
	s.wanted, s.session.Title = title, title
	return s.sendTitle()
}

// sendTitle sends the title that the screen gives the session, unless a
// request is on its way, which sends it when it returns: requests go one at
// a time, so that the last title stays.
func (s *chatScreen) sendTitle() tea.Cmd {
	if s.titling || s.session.ID == "" {
		return nil
	}
	s.titling = true
	e, ctx, id, title := s.env, s.ctx, s.session.ID, s.wanted
	return func() tea.Msg {
		session, err := e.api.TitleSession(ctx, id, title)
		return toMsg{s, sessionTitled{title, session, err}}
	}
}

// later returns the command that gives the screen msg after a while.
func (s *chatScreen) later(msg tea.Msg, after time.Duration) tea.Cmd {
	return tea.Tick(after, func(time.Time) tea.Msg { return toMsg{s, msg} })
}

func (s *chatScreen) update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case talking:
		s.remote, s.talkErr = msg.remote, msg.err
		if msg.err != nil {
			return refused(msg.err)
		}
		return s.followAll()
	case eventsOpened:
		var cmds []tea.Cmd
		if !s.loaded {
			cmds = append(cmds, s.load())
		}
		if msg.err != nil {
			cmds = append(cmds, s.later(listenAgain{}, 3*time.Second))
		} else {
			cmds = append(cmds, s.next(msg.events))
		}
		return tea.Batch(cmds...)
	case sessionTold:
		if msg.err != nil {
			msg.events.Close()
			if s.ctx.Err() != nil || s.session.EndedAt != nil {
				// The stream of a session that has ended ends with it.
				return nil
			}
			s.lastEvent = msg.events.Last()
			return s.later(listenAgain{}, time.Second)
		}
		s.lastEvent = msg.events.Last()
		return tea.Batch(s.told(msg.event), s.next(msg.events))
	case listenAgain:
		return s.listen()
	case chatLoaded:
		s.loaded, s.err = true, msg.err
		if msg.err != nil {
			return lost(msg.err)
		}
		if !s.toldSession {
			s.session = msg.session
		}
		for _, turn := range msg.turns {
			// A turn that a stream told already is as new as the list.
			if s.block(turn.ID) == nil {
				b := blockOf(turn)
				b.previewed = true
				s.put(b)
			}
		}
		s.layout()
		s.refresh(true)
		return tea.Batch(s.followAll(), s.readPreviews(wholeShown))
	case sessionTitled:
		s.titling = false
		switch {
		case msg.err != nil:
			return refused(msg.err)
		case msg.title != s.wanted:
			// A later title waits.
			return s.sendTitle()
		}
		s.session = msg.session
		s.layout()
	case olderLoaded:
		return s.earlier(msg)
	case wholeLoaded:
		if msg.err != nil {
			return refused(msg.err)
		}
		// The turns are not new: they are shown whole.
		unseen := s.unseen
		for _, turn := range msg.turns {
			s.whole(turn)
		}
		s.refresh(false)
		s.unseen = unseen
	case streamed:
		return s.streamed(msg)
	case followAgain:
		if b := s.block(msg.task); b != nil && !ended(b.state) && s.followed[msg.task] == 0 {
			return s.followTask(msg.task)
		}
	case cancelled:
		if msg.err != nil {
			return refused(msg.err)
		}
		// The turn tells how it ended.
		return func() tea.Msg { return statusMsg{} }
	case spinner.TickMsg:
		if s.busy() == "" {
			s.spinning = false
			return nil
		}
		var cmd tea.Cmd
		s.spin, cmd = s.spin.Update(msg)
		return cmd
	case tea.WindowSizeMsg:
		s.resize(msg.Width, msg.Height)
	case tea.MouseWheelMsg:
		return s.wheel(msg)
	case tea.KeyPressMsg:
		return s.key(msg)
	default:
		// Such as the blink of the input's cursor.
		var cmd tea.Cmd
		s.input, cmd = s.input.Update(msg)
		return cmd
	}
	return nil
}

func (s *chatScreen) mouse() bool { return true }

// wheel scrolls the conversation as the mouse wheel turns, and loads the
// turns before the oldest shown past its top, as pgup does.
func (s *chatScreen) wheel(msg tea.MouseWheelMsg) tea.Cmd {
	if msg.Button == tea.MouseWheelUp && s.scroll.AtTop() {
		return s.loadOlder()
	}
	var cmd tea.Cmd
	s.scroll, cmd = s.scroll.Update(msg)
	s.sticky = s.scroll.AtBottom()
	if s.sticky {
		s.unseen = false
	}
	return cmd
}

// key takes a key that the person pressed.
func (s *chatScreen) key(msg tea.KeyPressMsg) tea.Cmd {
	if b := s.cancelling; b != nil {
		s.cancelling = nil
		if shortcut(msg) == "y" {
			return s.cancelTurn(b)
		}
		return told("Kept the turn.")
	}
	if choices := s.choices(); len(choices) > 0 {
		switch shortcut(msg) {
		case "esc":
			s.pathsHidden = true
			s.layout()
			return nil
		case "up":
			s.pathAt = (s.pathAt + len(choices) - 1) % len(choices)
			return nil
		case "down":
			s.pathAt = (s.pathAt + 1) % len(choices)
			return nil
		case "tab", "enter":
			s.choosePath(choices[s.pathAt])
			return nil
		}
	}
	switch shortcut(msg) {
	case "esc":
		return back
	case "ctrl+x":
		if !s.acts() {
			return nil
		}
		return s.cancel()
	case "ctrl+o":
		s.expanded = !s.expanded
		s.refresh(false)
		if s.expanded {
			return s.readPreviews(0)
		}
		return nil
	case "home", "end":
		if s.input.Value() != "" {
			break
		}
		if shortcut(msg) == "home" {
			s.scroll.GotoTop()
			s.sticky = s.scroll.AtBottom()
		} else {
			s.scroll.GotoBottom()
			s.sticky = true
		}
		if s.sticky {
			s.unseen = false
		}
		return nil
	case "pgup", "pgdown":
		if shortcut(msg) == "pgup" && s.scroll.AtTop() {
			return s.loadOlder()
		}
		var cmd tea.Cmd
		s.scroll, cmd = s.scroll.Update(msg)
		s.sticky = s.scroll.AtBottom()
		if s.sticky {
			s.unseen = false
		}
		return cmd
	}
	if q := s.asking; q != nil {
		switch name := shortcut(msg); name {
		case "up", "k":
			s.choice = max(s.choice-1, 0)
		case "down", "j":
			s.choice = min(s.choice+1, len(q.options)-1)
		case "enter":
			return s.answer(s.choice)
		default:
			if n, err := strconv.Atoi(name); err == nil {
				return s.answer(n - 1)
			}
		}
		return nil
	}
	if s.over() || !s.acts() {
		return nil
	}
	switch shortcut(msg) {
	case "enter":
		return s.send()
	case "up":
		if s.input.Line() == 0 && s.input.LineInfo().RowOffset == 0 && s.recall(1) {
			return nil
		}
	case "down":
		if s.recalling > 0 && s.input.Line() == s.input.LineCount()-1 && s.recall(-1) {
			return nil
		}
	case "tab":
		if matches := s.matching(); len(matches) > 0 {
			s.input.SetValue(matches[0].name + matches[0].after)
			s.layout()
			return nil
		}
	}
	var cmd tea.Cmd
	s.input, cmd = s.input.Update(msg)
	s.layout()
	return cmd
}

// recall puts one of the messages that the person sent into the input, by
// messages further back, or forward again to what the input held before. It
// reports whether the input has one.
func (s *chatScreen) recall(by int) bool {
	var sent []string
	for _, b := range s.blocks {
		if b.said != "" && b.issuer == s.env.me.Issuer && b.subject == s.env.me.Subject {
			sent = append(sent, b.said)
		}
	}
	to := s.recalling + by
	if len(sent) == 0 || to < 0 {
		return false
	}
	to = min(to, len(sent))
	if s.recalling == 0 {
		s.draft = s.input.Value()
	}
	s.recalling = to
	if to == 0 {
		s.input.SetValue(s.draft)
	} else {
		s.input.SetValue(sent[len(sent)-to])
	}
	s.layout()
	return true
}

// loadOlder loads the turns before the oldest that the conversation shows.
func (s *chatScreen) loadOlder() tea.Cmd {
	oldest := 0
	for _, b := range s.blocks {
		if b.seq > 0 && (oldest == 0 || b.seq < oldest) {
			oldest = b.seq
		}
	}
	switch {
	case s.older:
		return nil
	case s.noEarlier || oldest <= 1:
		return told("No earlier turns.")
	}
	s.older = true
	e, ctx, id, whole := s.env, s.ctx, s.session.ID, s.expanded
	return func() tea.Msg {
		turns, err := e.api.Turns(ctx, id, oldest, turnsShown, !whole)
		return toMsg{s, olderLoaded{turns, whole, err}}
	}
}

// readPreviews returns the command that reads whole the ended turns that
// the conversation shows as previews, or the most newest of them if most is
// above 0. It returns nil if there are none.
func (s *chatScreen) readPreviews(most int) tea.Cmd {
	var seqs []int
	for _, b := range s.blocks {
		if b.previewed && b.seq > 0 && ended(b.state) {
			seqs = append(seqs, b.seq)
		}
	}
	if len(seqs) == 0 {
		return nil
	}
	slices.Sort(seqs)
	if most > 0 && len(seqs) > most {
		seqs = seqs[len(seqs)-most:]
	}
	e, ctx, id, from, to := s.env, s.ctx, s.session.ID, seqs[0], seqs[len(seqs)-1]
	return func() tea.Msg {
		var whole []v1.Turn
		for before := to + 1; before > from; {
			turns, err := e.api.Turns(ctx, id, before, min(before-from, turnsShown), false)
			if err != nil {
				return toMsg{s, wholeLoaded{err: err}}
			}
			if len(turns) == 0 {
				break
			}
			whole = append(whole, turns...)
			before = turns[len(turns)-1].Seq
		}
		return toMsg{s, wholeLoaded{turns: whole}}
	}
}

// whole puts the ended turn, read whole, in place of the preview that the
// conversation shows of it.
func (s *chatScreen) whole(turn v1.Turn) {
	b := s.block(turn.ID)
	if b == nil || !b.previewed || !ended(b.state) || !ended(turn.State) {
		return
	}
	whole := blockOf(turn)
	whole.seen = b.seen
	s.put(whole)
}

// earlier shows the turns that came before, and keeps the conversation on the
// line that it showed.
func (s *chatScreen) earlier(msg olderLoaded) tea.Cmd {
	s.older = false
	if msg.err != nil {
		return refused(msg.err)
	}
	if len(msg.turns) < turnsShown {
		s.noEarlier = true
	}
	if len(msg.turns) == 0 {
		return told("No earlier turns.")
	}
	lines, offset, sticky := strings.Count(s.content, "\n"), s.scroll.YOffset(), s.sticky
	for _, turn := range msg.turns {
		if s.block(turn.ID) == nil {
			b := blockOf(turn)
			b.previewed = !msg.whole
			s.put(b)
		}
	}
	s.refresh(false)
	if !sticky {
		s.scroll.SetYOffset(offset + strings.Count(s.content, "\n") - lines)
		s.unseen = false
	}
	return s.followAll()
}

// command is a slash command of the conversation: what it is called, what it
// does, and what completing it adds.
type command struct{ name, does, after string }

// commands are the slash commands of a conversation.
var commands = []command{
	{"/copy", "copy the last answer", ""},
	{"/help", "show the keys", ""},
	{"/id", "show and copy the session's ID", ""},
	{"/mcp", "change the session's MCP servers", ""},
	{"/usage", "show the session's token usage", ""},
	{"/title", "retitle the session: /title <text>", " "},
}

// matching returns the commands that the input begins, while it holds only
// the beginning of a command.
func (s *chatScreen) matching() []command {
	text := s.input.Value()
	if !strings.HasPrefix(text, "/") || strings.ContainsAny(text, " \n") || s.asking != nil || s.over() || !s.acts() {
		return nil
	}
	var matches []command
	for _, c := range commands {
		if strings.HasPrefix(c.name, text) {
			matches = append(matches, c)
		}
	}
	return matches
}

// run runs the slash command that the text is, and reports whether it is one.
func (s *chatScreen) run(text string) (tea.Cmd, bool) {
	name, arg, _ := strings.Cut(text, " ")
	arg = strings.TrimSpace(arg)
	switch {
	case name == "/title" && !s.acts():
		return told("Refused: only the session's owner and administrators retitle it."), true
	case name == "/mcp" && arg == "":
		return s.mcpServers(), true
	case name == "/usage" && arg == "":
		if s.session.ID == "" {
			return told("The first message begins the session: then it has usage."), true
		}
		return told(usageOf(s.session.Usage)), true
	case name == "/help" && arg == "":
		return push(newHelp([]helpSection{chatHelp()})), true
	case name == "/id" && arg == "":
		if s.session.ID == "" {
			return told("The first message begins the session: then it has an ID."), true
		}
		return tea.Batch(tea.SetClipboard(s.session.ID), told("Session "+s.session.ID+" (copied)")), true
	case name == "/copy" && arg == "":
		if answer := s.lastAnswer(); answer != "" {
			return tea.Batch(tea.SetClipboard(answer), told("Copied the last answer.")), true
		}
		return told("No answer to copy yet."), true
	case name == "/title":
		switch {
		case s.session.ID == "":
			return told("The first message begins the session: then it can be retitled."), true
		case arg == "":
			return told("Usage: /title <text>"), true
		}
		s.wanted, s.session.Title = arg, arg
		return s.sendTitle(), true
	}
	return nil, false
}

// lastAnswer returns the text that the agent said in the newest turn that it
// said something in.
func (s *chatScreen) lastAnswer() string {
	for _, b := range slices.Backward(s.blocks) {
		var said []string
		for _, it := range b.items {
			if it.Type == "message" && strings.TrimSpace(it.Text) != "" {
				said = append(said, strings.TrimSpace(it.Text))
			}
		}
		if len(said) > 0 {
			return strings.Join(said, "\n\n")
		}
	}
	return ""
}

// cancel cancels the person's turn that runs, or else the one that waits in
// the queue. Where there is none, an administrator may cancel the turn of
// another person that runs, after being asked.
func (s *chatScreen) cancel() tea.Cmd {
	b, own := s.cancelable()
	switch {
	case b == nil || s.remote == nil:
		return told("No turn of yours to cancel.")
	case own:
		return s.cancelTurn(b)
	}
	s.cancelling = b
	whose := "the turn"
	if b.sender != "" {
		whose = b.sender + "'s turn"
	}
	return asked("Cancel " + whose + "? y cancels, any other key keeps")
}

// cancelTurn cancels the turn.
func (s *chatScreen) cancelTurn(b *turnBlock) tea.Cmd {
	remote, ctx, id := s.remote, s.ctx, b.id
	return tea.Batch(told("Cancelling the turn…"), func() tea.Msg {
		// The turn is cancelled even if the screen closes meanwhile.
		ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer stop()
		_, err := remote.CancelTask(ctx, &a2a.CancelTaskRequest{ID: a2a.TaskID(id)})
		return toMsg{s, cancelled{err}}
	})
}

// cancelable returns the turn that ctrl+x cancels, and whether it is the
// person's own: their turn that runs, or else the one that waits in the
// queue, or else, for an administrator, the newest turn of another person
// that runs.
func (s *chatScreen) cancelable() (*turnBlock, bool) {
	if b := s.mine(); b != nil {
		return b, true
	}
	if s.env.me.Admin {
		for _, b := range slices.Backward(s.blocks) {
			if b.id != "" && b.state == v1.TurnRunning {
				return b, false
			}
		}
	}
	return nil, false
}

// own reports whether the session is the caller's, or has no owner that is
// told.
func (s *chatScreen) ownSession() bool {
	return s.session.ID == "" || s.env.me.Kind != "person" || s.session.Owner == nil || ownsSession(s.env.me, s.session)
}

// own reports whether the turn is the person's.
func (s *chatScreen) own(b *turnBlock) bool {
	return b.issuer == s.env.me.Issuer && b.subject == s.env.me.Subject
}

// mine returns the person's newest turn that runs, or else the newest one
// that waits in the queue, or nil.
func (s *chatScreen) mine() *turnBlock {
	var queued *turnBlock
	for _, b := range slices.Backward(s.blocks) {
		if b.id == "" || b.issuer != s.env.me.Issuer || b.subject != s.env.me.Subject {
			continue
		}
		switch b.state {
		case v1.TurnRunning:
			return b
		case v1.TurnQueued:
			if queued == nil {
				queued = b
			}
		}
	}
	return queued
}

// send sends what the input holds as a message.
func (s *chatScreen) send() tea.Cmd {
	text := strings.TrimSpace(s.input.Value())
	if cmd, ran := s.run(text); ran {
		s.input.Reset()
		s.recalling = 0
		s.layout()
		return cmd
	}
	switch {
	case text == "":
		return nil
	case s.remote == nil && s.talkErr != nil:
		return refused(s.talkErr)
	case s.remote == nil:
		return told("Connecting to the agent…")
	case s.session.ID == "" && len(s.sending) > 0:
		// Another message would begin another session.
		return told("The first message begins the session: wait until the agent takes it.")
	}
	s.input.Reset()
	s.recalling = 0
	sent := &turnBlock{said: text, issuer: s.env.me.Issuer, subject: s.env.me.Subject, state: sending, changed: true}
	s.put(sent)
	st := streamOf(s.sendingOf(text), s.ctx.Done())
	st.sent, st.text = sent, text
	s.sending = append(s.sending, st)
	s.layout()
	s.refresh(true)
	return tea.Batch(s.pull(st), s.spinUp())
}

// sendingOf returns the events of a message of the text: it reads the
// files that the text mentions, and uploads those that the message names,
// before it sends the message.
func (s *chatScreen) sendingOf(text string) iter.Seq2[a2a.Event, error] {
	ctx, remote, api, agent, dir, session := s.ctx, s.remote, s.env.api, s.agent.ID, s.env.dir, s.session.ID
	upload := func(ctx context.Context, name, mediaType string, file io.Reader, size int64) (string, error) {
		uploaded, err := api.UploadFile(ctx, agent, name, mediaType, file, size)
		return uploaded.URL, err
	}
	return func(yield func(a2a.Event, error) bool) {
		parts, err := partsOf(ctx, text, dir, upload)
		if err != nil {
			yield(nil, err)
			return
		}
		message := a2a.NewMessage(a2a.MessageRoleUser, parts...)
		message.ContextID = session
		for event, err := range remote.SendStreamingMessage(ctx, &a2a.SendMessageRequest{Message: message}) {
			if !yield(event, err) {
				return
			}
		}
	}
}

// complete finds the files and folders that complete the mention that the
// input's cursor ends, if it ends one.
func (s *chatScreen) complete() {
	lines := strings.Split(s.input.Value(), "\n")
	typed, isMention := "", false
	if row := s.input.Line(); row < len(lines) {
		line := []rune(lines[row])
		typed, isMention = typedMention(string(line[:min(s.input.Column(), len(line))]))
	}
	switch {
	case !isMention || s.asking != nil || s.over() || !s.acts():
		s.inMention, s.paths, s.pathsHidden = false, nil, false
	case !s.inMention || typed != s.mention:
		s.inMention, s.mention, s.pathAt, s.pathsHidden = true, typed, 0, false
		s.paths = pathChoices(s.env.dir, typed)
	}
}

// choices returns the files and folders that the input shows to complete
// its mention.
func (s *chatScreen) choices() []pathChoice {
	if s.pathsHidden {
		return nil
	}
	return s.paths
}

// choicesShown returns where the choices that the input shows begin and
// end, with the one under the cursor among them.
func (s *chatScreen) choicesShown() (int, int) {
	choices := s.choices()
	start := max(0, min(s.pathAt-choicesShown/2, len(choices)-choicesShown))
	return start, min(len(choices), start+choicesShown)
}

// choosePath completes the mention that the input's cursor ends with the
// choice: the mention of a folder goes on, with what is in the folder to
// choose from, and the mention of a file ends.
func (s *chatScreen) choosePath(choice pathChoice) {
	for range utf8.RuneCountInString(s.mention) {
		s.input, _ = s.input.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	completed := choice.path
	if !choice.folder {
		completed += " "
	}
	s.input.InsertString(completed)
	s.layout()
}

// answer answers the approval request on the screen with its option at i.
func (s *chatScreen) answer(i int) tea.Cmd {
	q := s.asking
	if q == nil || s.remote == nil || i < 0 || i >= len(q.options) {
		return nil
	}
	message, err := structuredinput.NewResponse(q.task, q.request, map[string]string{"option": q.options[i].id})
	if err != nil {
		return refused(err)
	}
	s.asking = nil
	st := streamOf(s.remote.SendStreamingMessage(s.ctx, &a2a.SendMessageRequest{Message: message}), s.ctx.Done())
	st.task = q.turn.id
	s.followed[st.task]++
	s.layout()
	return tea.Batch(s.pull(st), s.spinUp())
}

// block returns the turn of the task, or nil.
func (s *chatScreen) block(task string) *turnBlock {
	for _, b := range s.blocks {
		if b.id != "" && b.id == task {
			return b
		}
	}
	return nil
}

// put puts the turn in its place, in place of the turn of the same task.
func (s *chatScreen) put(b *turnBlock) {
	b.changed = true
	if b.seen.IsZero() {
		b.seen = time.Now()
	}
	if i := slices.IndexFunc(s.blocks, func(have *turnBlock) bool { return have == b || b.id != "" && have.id == b.id }); i >= 0 {
		s.blocks[i] = b
	} else {
		s.blocks = append(s.blocks, b)
	}
	order := func(b *turnBlock) int {
		if b.seq == 0 {
			return int(^uint(0) >> 1)
		}
		return b.seq
	}
	slices.SortStableFunc(s.blocks, func(a, b *turnBlock) int { return order(a) - order(b) })
}

// remove removes the turn.
func (s *chatScreen) remove(b *turnBlock) {
	s.blocks = slices.DeleteFunc(s.blocks, func(have *turnBlock) bool { return have == b })
}

// busy returns what goes on, as the line above the input says it, or empty.
func (s *chatScreen) busy() string {
	doing, _ := s.busyAt()
	return doing
}

// busyAt returns what busy does, and since when, if it is known.
func (s *chatScreen) busyAt() (string, time.Time) {
	if len(s.sending) > 0 {
		return "Sending…", time.Time{}
	}
	for _, b := range s.blocks {
		switch {
		case b.state != v1.TurnRunning || s.asking != nil && s.asking.turn.id == b.id:
			continue
		case b.issuer == s.env.me.Issuer && b.subject == s.env.me.Subject:
			return "Working…", firstTime(b.started, b.created, b.seen)
		case b.sender == "":
			return "Another turn runs…", firstTime(b.started, b.created, b.seen)
		}
		return b.sender + "'s turn runs…", firstTime(b.started, b.created, b.seen)
	}
	for _, b := range s.blocks {
		if b.state == v1.TurnQueued {
			switch s.sandboxState() {
			case "starting":
				return "Starting a sandbox…", firstTime(b.created, b.seen)
			case "waking":
				return "Waking the sandbox…", firstTime(b.created, b.seen)
			}
			// Such as for the turns that go before.
			return "Waiting to start…", firstTime(b.created, b.seen)
		}
	}
	return "", time.Time{}
}

// firstTime returns the first of the times that is set.
func firstTime(times ...time.Time) time.Time {
	for _, t := range times {
		if !t.IsZero() {
			return t
		}
	}
	return time.Time{}
}

// spinUp returns the command that starts the spinner if something goes on
// and it does not spin.
func (s *chatScreen) spinUp() tea.Cmd {
	if s.spinning || s.busy() == "" {
		return nil
	}
	s.spinning = true
	return s.spin.Tick
}

// resize fits the conversation to a screen of width by height cells.
func (s *chatScreen) resize(width, height int) {
	s.width, s.height = width, height
	s.input.SetWidth(max(width-6, 10))
	s.layout()
}

// layout gives the conversation the lines that the head and the input leave.
func (s *chatScreen) layout() {
	s.complete()
	if s.width == 0 {
		return
	}
	height := max(s.height-3-s.bottomHeight(), 3)
	if s.scroll.Width() != s.width-1 || s.scroll.Height() != height {
		s.scroll.SetWidth(s.width - 1)
		s.scroll.SetHeight(height)
		s.refresh(false)
	}
}

// refresh renders the turns into the conversation, at its bottom if bottom
// or if it follows the bottom.
func (s *chatScreen) refresh(bottom bool) {
	if s.width == 0 {
		return
	}
	if bottom {
		s.sticky = true
	}
	content := renderBlocks(s.blocks, view{width: s.width - 3, full: s.expanded, agent: s.agent.Name, reader: s.reader()})
	if !s.sticky && s.content != "" && content != s.content && s.contentWidth == s.width {
		s.unseen = true
	}
	s.content, s.contentWidth = content, s.width
	s.scroll.SetContent(content)
	if s.sticky {
		s.scroll.GotoBottom()
		s.unseen = false
	}
}

// reader returns whose answer the approval requests wait for, in a session
// that the caller does not act in, or empty.
func (s *chatScreen) reader() string {
	if s.acts() {
		return ""
	}
	return whose(s.session)
}

// bottomHeight returns how many lines the input, or what replaces it, takes.
func (s *chatScreen) bottomHeight() int {
	switch {
	case s.asking != nil:
		return len(s.asking.options) + 3
	case s.over(), !s.acts():
		return 1
	}
	start, end := s.choicesShown()
	return s.input.Height() + 2 + len(s.matching()) + end - start
}

func (s *chatScreen) view(width, height int) string {
	if s.width != width || s.height != height {
		s.resize(width, height)
	}
	var body string
	switch {
	case s.err != nil:
		body = errorView(s.err, width)
	case !s.loaded:
		body = " " + mutedStyle.Render("Loading…")
	case len(s.blocks) == 0 && s.session.ID == "":
		body = " " + mutedStyle.Render("A new session with "+s.agent.Name+": the first message begins it, and titles it.")
	case len(s.blocks) == 0:
		body = " " + mutedStyle.Render("No turns.")
	default:
		lines := strings.Split(s.scroll.View(), "\n")
		for i, line := range lines {
			lines[i] = " " + line
		}
		body = strings.Join(lines, "\n")
	}
	activity := ""
	if doing, since := s.busyAt(); doing != "" {
		if !since.IsZero() {
			doing += " " + time.Since(since).Round(time.Second).String()
		}
		activity = " " + s.spin.View() + " " + warnStyle.Render(doing)
		if does := s.cancels(); does != "" {
			activity += mutedStyle.Render("  ctrl+x: " + does)
		}
	}
	if s.unseen && !s.sticky {
		activity += " " + mutedStyle.Render("↓ new")
	}
	return strings.Join([]string{
		s.head(width), mutedStyle.Render(strings.Repeat("─", width)),
		fit(body, width, s.scroll.Height()), activity, s.bottom(width),
	}, "\n")
}

// head returns the line that heads the conversation: the agent and the
// session's title, which gets what the session's state at the right leaves.
// A narrow screen drops the session's tokens first, then the MCP servers,
// and never the sandbox.
func (s *chatScreen) head(width int) string {
	left := " " + brand() + mutedStyle.Render(" · ") + s.agent.Name + mutedStyle.Render(" · ")
	right := mutedStyle.Render("new") + " "
	if s.session.ID != "" {
		prefix := ""
		if !s.ownSession() {
			prefix = mutedStyle.Render(whose(s.session) + " session · ")
		}
		right = prefix + sessionState(s.session, s.sandboxState(), s.window, false) + " "
		if servers := mcpSummary(s.session.McpServers); servers != "" {
			if full := mutedStyle.Render(servers+" · ") + right; width-ansi.StringWidth(left)-ansi.StringWidth(full) >= 16 {
				right = full
				prefix = mutedStyle.Render(servers+" · ") + prefix
			}
		}
		if s.session.Usage.TotalTokens > 0 {
			if full := prefix + sessionState(s.session, s.sandboxState(), s.window, true) + " "; width-ansi.StringWidth(left)-ansi.StringWidth(full) >= 16 {
				right = full
			}
		}
	}
	room := width - ansi.StringWidth(left) - ansi.StringWidth(right) - 2
	title := cut(s.title(), max(room, 1))
	return left + headingStyle.Render(title) + strings.Repeat(" ", max(room-ansi.StringWidth(title)+2, 2)) + right
}

// bottom returns the input, or the approval request in its place.
func (s *chatScreen) bottom(width int) string {
	box := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(0, 1).MarginLeft(1).Width(width - 2)
	switch {
	case s.asking != nil:
		q := s.asking
		lines := []string{warnStyle.Render("? ") + headingStyle.Render(cut("Permission: "+q.what, width-10))}
		lines = append(lines, q.turn.preview(width-8)...)
		for i, offered := range q.options {
			mark := "  "
			if i == s.choice {
				mark = keyStyle.Render("▸ ")
			}
			lines = append(lines, mark+fmt.Sprintf("%d. %s", i+1, offered.name))
		}
		return box.BorderForeground(amber).Render(strings.Join(lines, "\n"))
	case s.over():
		text := "The session has ended: " + endedBecause(s.session, s.gone) + "."
		if !s.gone && s.session.EndReason != "agent_deleted" {
			text += " Begin another with n on the agent's screen."
		}
		return " " + mutedStyle.Render(text)
	case !s.acts():
		lead := "This session"
		if name := ownerOf(s.session); name != "" {
			lead = name + "'s session"
		}
		return " " + mutedStyle.Render(lead+": only its owner and administrators write here")
	}
	var menu []string
	for _, c := range s.matching() {
		menu = append(menu, "  "+keyStyle.Render(pad(c.name, 8))+mutedStyle.Render(c.does))
	}
	start, end := s.choicesShown()
	for i, choice := range s.choices()[start:end] {
		mark, name := "  ", cut(choice.name, width-6)
		if start+i == s.pathAt {
			mark = keyStyle.Render("▸ ")
		}
		if choice.folder {
			name = keyStyle.Render(name)
		}
		menu = append(menu, " "+mark+name)
	}
	return strings.Join(append(menu, box.BorderForeground(grey).Render(s.input.View())), "\n")
}

// cancels says what ctrl+x cancels, or is empty if it cancels nothing.
func (s *chatScreen) cancels() string {
	switch b, own := s.cancelable(); {
	case b == nil || s.remote == nil:
		return ""
	case !own && b.sender != "":
		return "cancel " + b.sender + "'s turn"
	case !own:
		return "cancel the turn"
	case b.state == v1.TurnQueued:
		return "cancel your queued message"
	}
	return "cancel your turn"
}

func (s *chatScreen) hints() []hint {
	if s.cancelling != nil {
		return []hint{{"y", "cancel it"}, {"any other key", "keep"}}
	}
	esc := hint{"esc", "back"}
	if len(s.choices()) > 0 {
		return []hint{{"tab enter", "open the folder or take the file"}, {"↑↓", "choose"}, {"esc", "close"}}
	}
	if s.asking != nil {
		return []hint{{"↑↓", "choose"}, {"1-9", "answer by number"}, {"enter", "answer"}, {"pgup pgdn", "scroll"}, esc, {"ctrl+c", "quit"}}
	}
	full := hint{"ctrl+o", "full view"}
	if s.expanded {
		full.does = "short view"
	}
	hints := []hint{{"enter", "send"}, {newLine(s.env), "new line"}, {"/mcp", "MCP servers"}, {"/help", "keys"}, {"pgup pgdn", "scroll"}, full}
	if s.over() || !s.acts() {
		hints = []hint{{"/help", "keys"}, {"pgup pgdn", "scroll"}, full}
	}
	if len(s.matching()) > 0 {
		hints = append([]hint{{"tab", "complete"}}, hints...)
	}
	if does := s.cancels(); does != "" && s.acts() {
		hints = append(hints, hint{"ctrl+x", does})
	}
	return append(hints, esc, hint{"ctrl+c", "quit"})
}

// mcpShown is how many MCP servers the head names, before it counts the
// rest.
const mcpShown = 3

// mcpSummary names the first of the MCP servers on in a session, and counts
// the rest, such as "MCP docs, web, search +2", or is empty for none.
func mcpSummary(servers []v1.SessionMcpServer) string {
	if len(servers) == 0 {
		return ""
	}
	var names []string
	for _, name := range sessionServerNames(servers)[:min(len(servers), mcpShown)] {
		names = append(names, cut(name, 26))
	}
	summary := "MCP " + strings.Join(names, ", ")
	if more := len(servers) - mcpShown; more > 0 {
		summary += fmt.Sprintf(" +%d", more)
	}
	return summary
}

// sessionServerNames returns the name of each server, with the end of its ID
// where another server has its name.
func sessionServerNames(servers []v1.SessionMcpServer) []string {
	named := map[string]int{}
	for _, server := range servers {
		named[server.Name]++
	}
	names := make([]string, len(servers))
	for i, server := range servers {
		names[i] = server.Name
		if named[server.Name] > 1 {
			names[i] += " #" + server.ID[max(len(server.ID)-6, 0):]
		}
	}
	return names
}

// sandboxState returns the state of the session's sandbox: "starting" or
// "waking" while it is readied for a turn, and else the session's.
func (s *chatScreen) sandboxState() string {
	if s.sandbox != nil {
		return s.sandbox.State
	}
	return s.session.Sandbox
}

// sessionState says what state a session is in: its sandbox's, how full its
// harness's context is if the window is known, its tokens in all if asked,
// and whether it has ended.
func sessionState(session v1.Session, sandbox string, window *v1.ContextWindow, total bool) string {
	state := sandboxMark(sandbox) + " " + mutedStyle.Render(orDash(sandbox))
	if session.EndedAt != nil {
		// The sandbox's last state means nothing once the session is over.
		state = mutedStyle.Render("ended")
	}
	if window != nil {
		state += mutedStyle.Render(" · " + contextOf(*window))
	}
	if total && session.Usage.TotalTokens > 0 {
		state += mutedStyle.Render(" · " + tokens(uint64(session.Usage.TotalTokens)) + " tokens used")
	}
	return state
}

// contextOf says how full a context is, such as "context 18k/258k (7%)", or
// "context 18k" if the size of its window is not known.
func contextOf(window v1.ContextWindow) string {
	if window.Size == 0 {
		return "context " + tokens(window.Used)
	}
	return fmt.Sprintf("context %s/%s (%d%%)", tokens(window.Used), tokens(window.Size), window.Used*100/window.Size)
}

// usageOf says the sums of a session's token usage, such as
// "total 18k · input 1.1k · output 900", leaving out the kinds that are zero.
func usageOf(u v1.Usage) string {
	kinds := []struct {
		name  string
		count int64
	}{
		{"total", u.TotalTokens}, {"input", u.InputTokens}, {"output", u.OutputTokens},
		{"cached read", deref(u.CachedReadTokens)}, {"cached write", deref(u.CachedWriteTokens)}, {"thought", deref(u.ThoughtTokens)},
	}
	var parts []string
	for _, k := range kinds {
		if k.count > 0 {
			parts = append(parts, k.name+" "+tokens(uint64(k.count)))
		}
	}
	if len(parts) == 0 {
		return "No usage reported yet."
	}
	return strings.Join(parts, " · ")
}

func deref(n *int64) int64 {
	if n == nil {
		return 0
	}
	return *n
}

// tokens returns a count of tokens as a person reads it, such as 1.8k.
func tokens(count uint64) string {
	switch {
	case count >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(count)/1_000_000)
	case count >= 10_000:
		return fmt.Sprintf("%dk", count/1000)
	case count >= 1000:
		return fmt.Sprintf("%.1fk", float64(count)/1000)
	}
	return fmt.Sprint(count)
}

// previewLines is how many lines of a diff the approval request shows.
const previewLines = 8

// preview returns what the approval request that the turn waits on is about:
// the kind and input of the tool call, and a preview of the changes it
// makes.
func (b *turnBlock) preview(width int) []string {
	var asked *item
	for i := len(b.items) - 1; i >= 0; i-- {
		if b.items[i].Type == "approval" {
			if b.items[i].OptionID == "" && b.items[i].Outcome == "" {
				asked = &b.items[i]
			}
			break
		}
	}
	if asked == nil {
		return nil
	}
	var lines []string
	about := summaryOf(asked.ToolCall.Input)
	if kind := asked.ToolCall.Kind; kind != "" {
		about = strings.TrimSpace(kind + "  " + about)
	}
	if about != "" {
		lines = append(lines, "  "+mutedStyle.Render(cut(about, width)))
	}
	for _, entry := range asked.ToolCall.Content {
		if entry.Type == "diff" {
			lines = append(lines, "  "+mutedStyle.Render(cut(entry.Path, width)))
			for _, line := range diffPreview(entry, false, previewLines, width) {
				lines = append(lines, "  "+line)
			}
		}
	}
	return lines
}
