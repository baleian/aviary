package tui

import (
	"slices"
	"strings"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"

	v1 "aviary/api/v1"
)

// turnsShown is how many of a session's newest turns its screen shows.
const turnsShown = 50

// sessionScreen is a session's conversation, the oldest turn at the top,
// which scrolls.
type sessionScreen struct {
	env     *env
	agent   v1.Agent
	session v1.Session
	blocks  []turnBlock
	scroll  viewport.Model
	width   int
	loaded  bool
	err     error
}

type turnsLoaded struct {
	session v1.Session
	turns   []v1.Turn
	err     error
}

func newSessionScreen(e *env, agent v1.Agent, session v1.Session) *sessionScreen {
	return &sessionScreen{env: e, agent: agent, session: session, scroll: viewport.New()}
}

func (s *sessionScreen) title() string { return titleOf(s.session) }

func (s *sessionScreen) full() bool { return true }

func (s *sessionScreen) init() tea.Cmd { return s.load() }

func (s *sessionScreen) load() tea.Cmd {
	e, id := s.env, s.session.ID
	return func() tea.Msg {
		session, err := e.api.Session(e.ctx, id)
		if err != nil {
			return toMsg{s, turnsLoaded{err: err}}
		}
		turns, err := e.api.Turns(e.ctx, id, 0, turnsShown)
		return toMsg{s, turnsLoaded{session, turns, err}}
	}
}

func (s *sessionScreen) update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case turnsLoaded:
		s.loaded, s.err = true, msg.err
		if msg.err != nil {
			return refused(msg.err)
		}
		s.session = msg.session
		s.blocks = nil
		// The API lists the newest first.
		for _, turn := range slices.Backward(msg.turns) {
			s.blocks = append(s.blocks, blockOf(turn))
		}
		s.refresh(true)
	case tea.WindowSizeMsg:
		s.resize(msg.Width, msg.Height)
	case tea.KeyPressMsg:
		if msg.String() == "r" {
			return s.load()
		}
		var cmd tea.Cmd
		s.scroll, cmd = s.scroll.Update(msg)
		return cmd
	}
	return nil
}

// refresh renders the turns into the view, at its bottom if bottom.
func (s *sessionScreen) refresh(bottom bool) {
	if s.width == 0 {
		return
	}
	at := s.scroll.AtBottom()
	s.scroll.SetContent(renderBlocks(s.blocks, s.width-2))
	if bottom || at {
		s.scroll.GotoBottom()
	}
}

// resize fits the conversation to a screen of width by height cells, below
// the line that heads it, a cell in from the left.
func (s *sessionScreen) resize(width, height int) {
	if s.width == width && s.scroll.Height() == max(height-1, 3) {
		return
	}
	s.width = width
	s.scroll.SetWidth(width - 1)
	s.scroll.SetHeight(max(height-1, 3))
	s.refresh(false)
}

func (s *sessionScreen) view(width, height int) string {
	s.resize(width, height)
	head := " " + brand() + mutedStyle.Render(" · ") + s.agent.Name + mutedStyle.Render(" · ") + headingStyle.Render(cut(titleOf(s.session), 50)) +
		"  " + sessionState(s.session)
	switch {
	case s.err != nil:
		return head + "\n " + errorStyle.Render(explain(s.err))
	case !s.loaded:
		return head + "\n " + mutedStyle.Render("Loading…")
	case len(s.blocks) == 0:
		return head + "\n " + mutedStyle.Render("No turns.")
	}
	lines := strings.Split(s.scroll.View(), "\n")
	for i, line := range lines {
		lines[i] = " " + line
	}
	return head + "\n" + strings.Join(lines, "\n")
}

func (s *sessionScreen) hints() []hint {
	return []hint{{"↑↓ pgup pgdn", "scroll"}, {"r", "reload"}}
}

// sessionState says what state a session is in: its sandbox's, and whether
// it has ended.
func sessionState(session v1.Session) string {
	state := sandboxMark(session.Sandbox) + " " + mutedStyle.Render(orDash(session.Sandbox))
	if session.EndedAt != nil {
		state += mutedStyle.Render(" · ended")
	}
	return state
}
