package tui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "aviary/api/v1"
	"aviary/cli/internal/client"
)

// forkedMsg is the fork of a session, or why the session did not fork.
type forkedMsg struct {
	from, session v1.Session
	err           error
}

// fork forks the session, and gives the screen the fork as a forkedMsg.
func fork(e *env, to screen, session v1.Session) tea.Cmd {
	return func() tea.Msg {
		forked, err := e.api.ForkSession(e.ctx, session.ID)
		return toMsg{to, forkedMsg{session, forked, err}}
	}
}

// open opens the fork in a conversation, or says why the session did not
// fork.
func (m forkedMsg) open(e *env, space v1.Space, agent v1.Agent) tea.Cmd {
	if m.err != nil {
		return refused(m.err)
	}
	return tea.Batch(push(newChat(e, space, agent, m.session)), told(`Forked the session "`+titleOf(m.from)+`".`))
}

// spaceSessionsShown is how many sessions a page of the space's sessions has.
const spaceSessionsShown = 50

// spaceSessions is every session of the space's agents, the last active
// first.
type spaceSessions struct {
	env      *env
	space    v1.Space
	agents   []v1.Agent
	sessions []v1.Session
	// mine lists only the sessions that the caller owns.
	mine   bool
	list   list
	loaded bool
	err    error
	// more is set while the next sessions load, and noMore once there are
	// none.
	more, noMore bool
}

type spaceSessionsLoaded struct {
	sessions []v1.Session
	err      error
}

type spaceSessionsMore struct {
	sessions []v1.Session
	err      error
}

func newSpaceSessions(e *env, space v1.Space, agents []v1.Agent) *spaceSessions {
	// The sessions are filtered by their titles.
	return &spaceSessions{env: e, space: space, agents: agents, list: list{by: 2}}
}

func (s *spaceSessions) title() string { return "Sessions" }

func (s *spaceSessions) init() tea.Cmd { return s.load() }

func (s *spaceSessions) resume() tea.Cmd { return s.load() }

func (s *spaceSessions) query() client.SessionQuery {
	return client.SessionQuery{Space: s.space.Name, Mine: s.mine, Active: true, Limit: spaceSessionsShown}
}

func (s *spaceSessions) load() tea.Cmd {
	e, query := s.env, s.query()
	return func() tea.Msg {
		sessions, err := e.api.ListSessions(e.ctx, query)
		return toMsg{s, spaceSessionsLoaded{sessions, err}}
	}
}

// next loads the sessions after the last that the screen has.
func (s *spaceSessions) next() tea.Cmd {
	if s.more || s.noMore || len(s.sessions) == 0 {
		return nil
	}
	s.more = true
	e, query := s.env, s.query().Next(s.sessions[len(s.sessions)-1])
	return func() tea.Msg {
		sessions, err := e.api.ListSessions(e.ctx, query)
		return toMsg{s, spaceSessionsMore{sessions, err}}
	}
}

func (s *spaceSessions) update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case spaceSessionsLoaded:
		s.loaded, s.err = true, msg.err
		if msg.err != nil {
			return lost(msg.err)
		}
		s.sessions, s.noMore = msg.sessions, len(msg.sessions) < spaceSessionsShown
		s.show()
	case spaceSessionsMore:
		s.more = false
		switch {
		case msg.err != nil:
			return refused(msg.err)
		case len(msg.sessions) == 0:
			s.noMore = true
			return told("No more sessions.")
		}
		s.noMore = len(msg.sessions) < spaceSessionsShown
		s.sessions = append(slices.Clone(s.sessions), msg.sessions...)
		s.show()
	case tea.KeyPressMsg:
		last := len(s.list.rows) > 0 && s.list.cursor == len(s.list.rows)-1
		if s.list.key(msg) {
			if name := shortcut(msg); last && s.list.cursor == len(s.list.rows)-1 && (name == "down" || name == "j" || name == "pgdown" || name == "end" || msg.String() == "G") {
				return s.next()
			}
			return nil
		}
		switch shortcut(msg) {
		case "enter":
			if at := s.list.index(); at >= 0 {
				session := s.sessions[at]
				for _, agent := range s.agents {
					if agent.ID == session.AgentID {
						return push(newChat(s.env, s.space, agent, session))
					}
				}
			}
		case "m":
			if s.env.me.Kind == "person" {
				s.mine, s.loaded = !s.mine, false
				return s.load()
			}
		case "r":
			return s.load()
		}
	}
	return nil
}

// follow takes what changed in the space: a session that changed moves to
// the top.
func (s *spaceSessions) follow(change spaceChange) tea.Cmd {
	event := change.event
	switch {
	case change.space != s.space.Name || !s.loaded:
		return nil
	case event == nil:
		return s.load()
	case event.Session != nil && (!s.mine || ownsSession(s.env.me, *event.Session)):
		s.sessions = put(s.sessions, *event.Session, func(each v1.Session) string { return each.ID })
		slices.SortStableFunc(s.sessions, func(a, b v1.Session) int { return b.ActiveAt.Compare(a.ActiveAt) })
		s.show()
	}
	return nil
}

// show lays out the sessions as the rows of the table.
func (s *spaceSessions) show() {
	var cells [][]string
	var ids []string
	for _, session := range s.sessions {
		ids = append(ids, session.ID)
		agent := session.AgentID
		for _, each := range s.agents {
			if each.ID == agent {
				agent = each.Name
			}
		}
		last := ""
		if session.LastTurn != nil {
			last = session.LastTurn.State
		}
		if session.EndedAt != nil {
			last = "ended"
		}
		owner := ownerOf(session)
		if ownsSession(s.env.me, session) {
			owner = "you"
		}
		cells = append(cells, []string{sandboxMark(session.Sandbox), agent, titleOf(session), owner, last, mutedStyle.Render(ago(session.ActiveAt))})
	}
	s.list.setTable([]string{"", "Agent", "Session", "Owner", "Last turn", "Last activity"}, cells, 2, ids)
}

func (s *spaceSessions) view(width, height int) string {
	switch {
	case s.err != nil:
		return errorView(s.err, width)
	case !s.loaded:
		return " " + mutedStyle.Render("Loading…")
	}
	who := ""
	if s.env.me.Kind == "person" {
		who = "everyone's, "
		if s.mine {
			who = "yours, "
		}
	}
	lines := []string{" " + headingStyle.Render("Sessions") + mutedStyle.Render("  "+who+"the last active first")}
	if len(s.sessions) == 0 {
		return strings.Join(append(lines, " "+mutedStyle.Render("None.")), "\n")
	}
	lines = append(lines, s.list.view(width-1, height-len(lines)-1))
	if at := s.list.index(); at >= 0 {
		lines = append(lines, " "+mutedStyle.Render("Session "+s.sessions[at].ID))
	}
	return strings.Join(lines, "\n")
}

func (s *spaceSessions) hints() []hint {
	if s.list.filtering {
		return filterHints()
	}
	hints := []hint{{"enter", "open"}, {"/", "filter"}}
	if s.env.me.Kind == "person" {
		hints = append(hints, hint{"m", "mine or all"})
	}
	return append(hints, hint{"r", "reload"})
}

func (s *spaceSessions) help() []helpSection {
	return helpOf("Sessions", []hint{
		{"enter", "open the session under the cursor: others' sessions are read-only"}, {"/", "filter by title: enter opens the row, esc clears"}, {"m", "list only your sessions, or everyone's"}, {"r", "reload"},
	}, true)
}

func (s *spaceSessions) capturing() bool { return s.list.filtering }
