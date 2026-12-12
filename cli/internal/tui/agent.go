package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	v1 "aviary/api/v1"
	"aviary/cli/internal/client"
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
	shown []v1.Session
	ended bool
	// mine lists only the sessions that the caller owns.
	mine bool
	// created lists the sessions by when they began, rather than by when they
	// were active last.
	created    bool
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

// fetch returns the sessions of the agent that the screen lists.
func (s *agentScreen) fetch(q client.SessionQuery) ([]v1.Session, error) {
	return s.env.api.ListSessions(s.env.ctx, q)
}

// query returns the query for the first page of the sessions that the screen
// lists.
func (s *agentScreen) query() client.SessionQuery {
	return client.SessionQuery{Agent: s.agent.ID, Mine: s.mine, Active: !s.created, Limit: sessionsShown}
}

func (s *agentScreen) load() tea.Cmd {
	e, id, query := s.env, s.agent.ID, s.query()
	return func() tea.Msg {
		agent, err := e.api.Agent(e.ctx, id)
		if err != nil {
			return toMsg{s, agentLoaded{err: err}}
		}
		sessions, err := s.fetch(query)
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
			return lost(msg.err)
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
	case forkedMsg:
		return msg.open(s.env, s.space, s.agent)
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
				if !actsOn(s.env.me, s.shown[at]) {
					return s.refuse("retitle")
				}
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
		case "f":
			if at := s.list.index(); at >= 0 {
				return fork(s.env, s, s.shown[at])
			}
		case "a":
			s.ended = !s.ended
			s.show()
		case "o":
			s.created, s.loaded = !s.created, false
			return s.load()
		case "m":
			if s.env.me.Kind == "person" {
				s.mine, s.loaded = !s.mine, false
				return s.load()
			}
		case "x":
			if at := s.list.index(); at >= 0 && s.shown[at].EndedAt == nil {
				if !actsOn(s.env.me, s.shown[at]) {
					return s.refuse("end")
				}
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

// refuse says that only the session's owner and administrators do what.
func (s *agentScreen) refuse(what string) tea.Cmd {
	text := "Refused: only the session's owner and administrators " + what + " it."
	return func() tea.Msg { return statusMsg{text: text, failed: true} }
}

// next loads the sessions after the last that the screen has.
func (s *agentScreen) next() tea.Cmd {
	if s.more || s.noMore || len(s.sessions) == 0 {
		return nil
	}
	s.more = true
	query := s.query().Next(s.sessions[len(s.sessions)-1])
	return func() tea.Msg {
		sessions, err := s.fetch(query)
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
		usage := s.agent.Usage
		s.agent = *event.Agent
		if s.agent.Usage.TotalTokens == 0 {
			// Only a fetch of the agent has its usage.
			s.agent.Usage = usage
		}
	case event.Deleted != nil && event.Deleted.Kind == "agent" && event.Deleted.ID == s.agent.ID:
		s.deleted = true
	case event.Session != nil && event.Session.AgentID == s.agent.ID && (!s.mine || ownsSession(s.env.me, *event.Session)):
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
	var ids []string
	for _, session := range s.sessions {
		if session.EndedAt != nil && !s.ended {
			continue
		}
		s.shown = append(s.shown, session)
		ids = append(ids, session.ID)
		last := ""
		if session.LastTurn != nil {
			last = session.LastTurn.State
		}
		if session.EndedAt != nil {
			last = "ended"
		}
		cells = append(cells, []string{sandboxMark(session.Sandbox), titleOf(session), s.ownerCell(session), last, mutedStyle.Render(ago(lastActive(session))), mutedStyle.Render(when(session.CreatedAt)), mutedStyle.Render(sessionTokens(session))})
	}
	s.list.setTable([]string{"", "Session", "Owner", "Last turn", "Last activity", "Created", "Tokens"}, cells, 1, ids)
}

// sessionTokens returns the tokens that the session has used in all.
func sessionTokens(session v1.Session) string {
	if session.Usage.TotalTokens == 0 {
		return ""
	}
	return tokens(uint64(session.Usage.TotalTokens))
}

// ownerCell says who owns the session: "you" for the caller.
func (s *agentScreen) ownerCell(session v1.Session) string {
	switch {
	case session.Owner == nil:
		return ""
	case ownsSession(s.env.me, session):
		return "you"
	}
	return ownerOf(session)
}

// lastActive returns when the session was last active: when its newest turn
// last changed, or else when it began.
func lastActive(session v1.Session) time.Time {
	at := session.CreatedAt
	if turn := session.LastTurn; turn != nil {
		at = latest(at, turn.CreatedAt)
		if turn.StartedAt != nil {
			at = latest(at, *turn.StartedAt)
		}
		if turn.EndedAt != nil {
			at = latest(at, *turn.EndedAt)
		}
	}
	return at
}

// latest returns the later of the times.
func latest(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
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
	who := ""
	if s.env.me.Kind == "person" {
		who = "everyone's, "
		if s.mine {
			who = "yours, "
		}
	}
	order := "the last active first"
	if s.created {
		order = "the newest first"
	}
	if s.ended {
		return "  " + who + "ended too, " + order
	}
	return "  " + who + "those that go on, " + order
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
		model += mutedStyle.Render(" · MCP: ") + strings.Join(s.held.serverNames(a), ", ")
	}
	lines = append(lines, " "+cut(model, width-2))
	open, yours, awake := 0, 0, 0
	for _, session := range s.sessions {
		if session.EndedAt == nil {
			open++
			if ownsSession(s.env.me, session) {
				yours++
			}
		}
		if session.Sandbox == "awake" {
			awake++
		}
	}
	counts := fmt.Sprintf("%d sessions go on", open)
	if open == 1 {
		counts = "1 session goes on"
	}
	if s.env.me.Kind == "person" {
		counts += fmt.Sprintf(", %d yours", yours)
	}
	counts = fmt.Sprintf("%s, %d awake", counts, awake)
	if a.Usage.TotalTokens > 0 {
		counts += ", " + tokens(uint64(a.Usage.TotalTokens)) + " tokens over its sessions"
	}
	lines = append(lines, " "+mutedStyle.Render(counts))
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
	hints := []hint{{"n", "new session"}, {"enter", "open"}, {"/", "filter"}, {"f", "fork"}, {"x", "end"}, {"a", "ended too"}}
	if s.env.me.Kind == "person" {
		hints = append(hints, hint{"m", "mine or all"})
	}
	hints = append(hints, hint{"o", "order"}, hint{"t", "title"}, hint{"y", "copy ID"})
	if edits(s.env.me, s.space) {
		hints = append(hints, hint{"e", "edit agent"})
	}
	return append(hints, hint{"r", "reload"})
}

func (s *agentScreen) help() []helpSection {
	return helpOf("Agent", []hint{
		{"n", "begin a session"}, {"enter", "open the session under the cursor: others' sessions are read-only"}, {"/", "filter by title: enter opens the row, esc clears"},
		{"f", "fork the session into a new one that goes on from its last turn, and open it"}, {"x", "end the session and delete its sandbox"},
		{"a", "show the sessions that ended too, or hide them"}, {"m", "list only your sessions, or everyone's"}, {"o", "order the sessions by when they were active last, or began"}, {"t", "retitle the session"}, {"y", "copy the session's ID"}, {"e", "change the agent, for the space's editors"}, {"r", "reload"},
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
	case "starting", "waking":
		return warnStyle.Render("◌")
	}
	return " "
}
