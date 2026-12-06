package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	v1 "aviary/api/v1"
)

// sessionsShown is how many of an agent's newest sessions its screen lists.
const sessionsShown = 50

// agentScreen is an agent: what it is, and its sessions, to continue one or
// begin another.
type agentScreen struct {
	env       *env
	space     v1.Space
	agent     v1.Agent
	held      held
	harnesses []string
	sessions  []v1.Session
	// shown are the sessions in the list: those that have not ended, or all
	// of them with ended.
	shown      []v1.Session
	ended      bool
	list       list
	loaded     bool
	err        error
	confirming bool
	// deleted is set once the space tells that the agent is deleted, after
	// which the screen has nothing to load.
	deleted bool
	// more is set while the next sessions load, and noMore once there are
	// none.
	more, noMore bool
}

type agentLoaded struct {
	agent    v1.Agent
	sessions []v1.Session
	err      error
}

type moreLoaded struct {
	sessions []v1.Session
	err      error
}

type endedMsg struct {
	notice string
	err    error
}

func newAgentScreen(e *env, space v1.Space, agent v1.Agent, h held, harnesses []string) *agentScreen {
	// The sessions are filtered by their titles.
	return &agentScreen{env: e, space: space, agent: agent, held: h, harnesses: harnesses, list: list{by: 1}}
}

func (s *agentScreen) title() string { return s.agent.Name }

func (s *agentScreen) init() tea.Cmd { return s.load() }

func (s *agentScreen) resume() tea.Cmd {
	if s.deleted {
		return nil
	}
	return s.load()
}

func (s *agentScreen) load() tea.Cmd {
	e, id := s.env, s.agent.ID
	return func() tea.Msg {
		agent, err := e.api.Agent(e.ctx, id)
		if err != nil {
			return toMsg{s, agentLoaded{err: err}}
		}
		sessions, err := e.api.Sessions(e.ctx, id, "", sessionsShown)
		return toMsg{s, agentLoaded{agent, sessions, err}}
	}
}

func (s *agentScreen) update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case agentLoaded:
		if s.deleted {
			return nil
		}
		s.loaded, s.err = true, msg.err
		if msg.err != nil {
			return nil
		}
		s.agent, s.sessions, s.noMore = msg.agent, msg.sessions, len(msg.sessions) < sessionsShown
		s.show()
	case moreLoaded:
		s.more = false
		switch {
		case msg.err != nil:
			return refused(msg.err)
		case len(msg.sessions) == 0:
			s.noMore = true
			return told("No more sessions.")
		}
		s.noMore = len(msg.sessions) < sessionsShown
		s.sessions = append(slices.Clone(s.sessions), msg.sessions...)
		s.show()
	case endedMsg:
		if msg.err != nil {
			return refused(msg.err)
		}
		return tea.Batch(told(msg.notice), s.load())
	case tea.KeyPressMsg:
		if s.deleted {
			return nil
		}
		if s.confirming {
			s.confirming = false
			if shortcut(msg) == "y" {
				return s.end()
			}
			return told("Kept the session.")
		}
		last := len(s.list.rows) > 0 && s.list.cursor == len(s.list.rows)-1
		if s.list.key(msg) {
			if name := shortcut(msg); last && s.list.cursor == len(s.list.rows)-1 && (name == "down" || name == "j" || name == "pgdown" || name == "end" || msg.String() == "G") {
				return s.next()
			}
			return nil
		}
		switch shortcut(msg) {
		case "t":
			if at := s.list.index(); at >= 0 {
				return push(titleForm(s.env, s.shown[at]))
			}
		case "y":
			if at := s.list.index(); at >= 0 {
				id := s.shown[at].ID
				return tea.Batch(tea.SetClipboard(id), told("Copied the session ID "+id+"."))
			}
		case "enter":
			if at := s.list.index(); at >= 0 {
				return push(newChat(s.env, s.space, s.agent, s.shown[at]))
			}
		case "n":
			return push(newChat(s.env, s.space, s.agent, v1.Session{}))
		case "a":
			s.ended = !s.ended
			s.show()
		case "x":
			if at := s.list.index(); at >= 0 && s.shown[at].EndedAt == nil {
				s.confirming = true
				return asked(`End the session "` + titleOf(s.shown[at]) + `" and delete its sandbox? y ends it, any other key keeps it.`)
			}
		case "e":
			if !edits(s.env.me, s.space) {
				return func() tea.Msg {
					return statusMsg{text: "Refused: only the space's editors change its agents.", failed: true}
				}
			}
			return push(agentForm(s.env, s.space, s.held, s.harnesses, &s.agent, nil))
		case "r":
			return s.load()
		}
	}
	return nil
}

// next loads the sessions after the last that the screen has.
func (s *agentScreen) next() tea.Cmd {
	if s.more || s.noMore || len(s.sessions) == 0 {
		return nil
	}
	s.more = true
	e, agent, before := s.env, s.agent.ID, s.sessions[len(s.sessions)-1].ID
	return func() tea.Msg {
		sessions, err := e.api.Sessions(e.ctx, agent, before, sessionsShown)
		return toMsg{s, moreLoaded{sessions, err}}
	}
}

// follow takes what changed in the space: the agent, its sessions, and what
// its form offers.
func (s *agentScreen) follow(change spaceChange) tea.Cmd {
	event := change.event
	switch {
	case change.space != s.space.Name:
		return nil
	case s.deleted:
		return nil
	case event == nil:
		return s.load()
	case event.Space != nil:
		s.space = *event.Space
		return nil
	}
	s.held.apply(*event)
	switch {
	case event.Agent != nil && event.Agent.ID == s.agent.ID:
		s.agent = *event.Agent
	case event.Deleted != nil && event.Deleted.Kind == "agent" && event.Deleted.ID == s.agent.ID:
		s.deleted = true
	case event.Session != nil && event.Session.AgentID == s.agent.ID:
		// A session that the list does not have is the newest.
		if i := slices.IndexFunc(s.sessions, func(session v1.Session) bool { return session.ID == event.Session.ID }); i >= 0 {
			s.sessions = slices.Clone(s.sessions)
			s.sessions[i] = *event.Session
		} else {
			s.sessions = append([]v1.Session{*event.Session}, s.sessions...)
		}
		s.show()
	}
	return nil
}

// show lists the sessions that the list shows.
func (s *agentScreen) show() {
	s.shown = nil
	var cells [][]string
	for _, session := range s.sessions {
		if session.EndedAt != nil && !s.ended {
			continue
		}
		s.shown = append(s.shown, session)
		last := ""
		if session.LastTurn != nil {
			last = session.LastTurn.State
		}
		if session.EndedAt != nil {
			last = "ended"
		}
		cells = append(cells, []string{sandboxMark(session.Sandbox), titleOf(session), last, mutedStyle.Render(when(session.CreatedAt))})
	}
	s.list.setTable([]string{"", "Session", "Last turn", "Created"}, cells, 1)
}

// end ends the session under the cursor.
func (s *agentScreen) end() tea.Cmd {
	e, session := s.env, s.shown[s.list.index()]
	return func() tea.Msg {
		_, err := e.api.EndSession(e.ctx, session.ID)
		return toMsg{s, endedMsg{`Ended the session "` + titleOf(session) + `".`, err}}
	}
}

func (s *agentScreen) view(width, height int) string {
	switch {
	case s.deleted:
		return " " + warnStyle.Render("The agent was deleted.")
	case s.err != nil:
		return errorView(s.err, width)
	case !s.loaded:
		return " " + mutedStyle.Render("Loading…")
	}
	lines := s.hero(width)
	lines = append(lines, "", " "+headingStyle.Render("Sessions")+mutedStyle.Render(s.which()))
	if len(s.shown) == 0 {
		lines = append(lines, " "+mutedStyle.Render("None."))
		return strings.Join(lines, "\n")
	}
	lines = append(lines, s.list.view(width-1, height-len(lines)-1))
	if at := s.list.index(); at >= 0 {
		lines = append(lines, " "+mutedStyle.Render("Session "+s.shown[at].ID))
	}
	return strings.Join(lines, "\n")
}

// which says which sessions the list shows.
func (s *agentScreen) which() string {
	if s.ended {
		return "  all, the newest first"
	}
	return "  those that go on, the newest first"
}

// hero returns the lines that tell what the agent is.
func (s *agentScreen) hero(width int) []string {
	a := s.agent
	lines := []string{" " + titleStyle.Render(a.Name)}
	if a.Description != "" {
		lines = append(lines, " "+mutedStyle.Render(cut(a.Description, width-2)))
	}
	model := a.Harness + mutedStyle.Render(" · ") + s.held.modelOf(a)
	if len(a.McpServers) > 0 {
		model += mutedStyle.Render(" · MCP: ") + strings.Join(s.held.serverNames(a.McpServers), ", ")
	}
	lines = append(lines, " "+cut(model, width-2))
	open, awake := 0, 0
	for _, session := range s.sessions {
		if session.EndedAt == nil {
			open++
		}
		if session.Sandbox == "awake" {
			awake++
		}
	}
	goOn := fmt.Sprintf("%d sessions go on", open)
	if open == 1 {
		goOn = "1 session goes on"
	}
	lines = append(lines, " "+mutedStyle.Render(fmt.Sprintf("%s, %d of them awake", goOn, awake)))
	return lines
}

func (s *agentScreen) hints() []hint {
	switch {
	case s.deleted:
		return nil
	case s.confirming:
		return []hint{{"y", "end it"}, {"any other key", "keep"}}
	}
	if s.list.filtering {
		return filterHints()
	}
	hints := []hint{{"n", "new session"}, {"enter", "continue"}, {"/", "filter"}, {"x", "end"}, {"a", "ended too"}, {"t", "title"}, {"y", "copy ID"}}
	if edits(s.env.me, s.space) {
		hints = append(hints, hint{"e", "edit agent"})
	}
	return append(hints, hint{"r", "reload"})
}

func (s *agentScreen) help() []helpSection {
	return helpOf("Agent", []hint{
		{"n", "begin a session"}, {"enter", "continue the session under the cursor"}, {"/", "filter by title: enter opens the row, esc clears"}, {"x", "end the session and delete its sandbox"},
		{"a", "show the sessions that ended too, or hide them"}, {"t", "retitle the session"}, {"y", "copy the session's ID"}, {"e", "change the agent, for the space's editors"}, {"r", "reload"},
	}, true)
}

func (s *agentScreen) capturing() bool { return s.confirming || s.list.filtering }

// titleForm is the form that retitles a session.
func titleForm(e *env, session v1.Session) *formScreen {
	title := session.Title
	return &formScreen{
		env:      e,
		name:     "Title",
		snapshot: func() string { return title },
		build: func() *huh.Form {
			return huh.NewForm(huh.NewGroup(huh.NewInput().Title("Title").Description("Empty takes the title away.").Value(&title)))
		},
		send: func() (string, error) {
			_, err := e.api.TitleSession(e.ctx, session.ID, strings.TrimSpace(title))
			return "Retitled the session.", err
		},
	}
}

// titleOf returns a session's title, or what it is without one.
func titleOf(session v1.Session) string {
	if session.Title != "" {
		return session.Title
	}
	return "untitled " + short(session.ID)
}

// sandboxMark marks a session by its sandbox's state.
func sandboxMark(state string) string {
	switch state {
	case "awake":
		return goodStyle.Render("●")
	case "asleep":
		return mutedStyle.Render("○")
	case "lost":
		return errorStyle.Render("✕")
	}
	return " "
}
