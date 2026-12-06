package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	v1 "aviary/api/v1"
	"aviary/cli/internal/client"
)

// spaceScreen is a space: what it holds, with a view of each.
type spaceScreen struct {
	env *env
	// space is the space, and named is set while the space is looked up by
	// its name.
	space  v1.Space
	named  bool
	held   held
	loaded bool
	err    error
	menu   list
	// recent are the newest sessions across the space's agents, which load
	// per agent: recentBy holds those that arrived, by agent, and gen counts
	// the loads. inRecent is set while the cursor is in them.
	recent   list
	recentBy map[string][]v1.Session
	shown    []v1.Session
	gen      int
	inRecent bool
	// ctx is done when the screen closes, which ends the stream of the
	// space's events. The screen reads the stream, once it is open, after
	// it has loaded what the space holds, and tells every screen that
	// follows the space what changes.
	ctx     context.Context
	stop    context.CancelFunc
	events  *client.SpaceEvents
	reading bool
	watched bool
}

// held is what a space holds, as far as the caller may see it.
type held struct {
	providers []v1.Provider
	servers   []v1.McpServer
	agents    []v1.Agent
}

type spaceLoaded struct {
	// me is who the API takes the caller for, if the screen had to ask.
	me    *v1.Me
	space *v1.Space
	held  held
	err   error
}

// Messages of the stream of a space's events.
type (
	spaceWatched struct {
		events *client.SpaceEvents
		err    error
	}
	spaceRead struct {
		events *client.SpaceEvents
		event  client.SpaceEvent
		err    error
	}
	watchAgain struct{}
)

func newSpace(e *env, space v1.Space) *spaceScreen {
	ctx, stop := context.WithCancel(e.ctx)
	return &spaceScreen{env: e, space: space, ctx: ctx, stop: stop, recent: list{nofilter: true}}
}

// Of the space's sessions, the screen shows the newest recentShown, of the
// newest of the space's agents recentAgents.
const (
	recentShown  = 5
	recentAgents = 20
)

// recentLoaded is the newest sessions of an agent.
type recentLoaded struct {
	gen      int
	agent    string
	sessions []v1.Session
	err      error
}

// newSpaceNamed returns the screen of the space with the name, which it looks
// up as it loads.
func newSpaceNamed(e *env, name string) *spaceScreen {
	s := newSpace(e, v1.Space{Name: name})
	s.named = true
	return s
}

func (s *spaceScreen) title() string { return s.space.Name }

// init opens the stream of the space's events, and then loads what the space
// holds, so that no change after the load goes untold.
func (s *spaceScreen) init() tea.Cmd { return s.watch() }

func (s *spaceScreen) close() { s.stop() }

// watch returns the command that opens the stream of the space's events.
func (s *spaceScreen) watch() tea.Cmd {
	e, ctx, name := s.env, s.ctx, s.space.Name
	return func() tea.Msg {
		events, err := e.api.SpaceEvents(ctx, name)
		return toMsg{s, spaceWatched{events, err}}
	}
}

// read returns the command that reads the space's next event.
func (s *spaceScreen) read(events *client.SpaceEvents) tea.Cmd {
	return func() tea.Msg {
		event, err := events.Next()
		return toMsg{s, spaceRead{events, event, err}}
	}
}

// after returns the command that gives the screen msg after a while.
func (s *spaceScreen) after(msg tea.Msg, wait time.Duration) tea.Cmd {
	return tea.Tick(wait, func(time.Time) tea.Msg { return toMsg{s, msg} })
}

// refusedForGood reports whether the API refused a request for a reason that
// asking again does not change.
func refusedForGood(err error) bool {
	var refusal *client.Error
	return errors.As(err, &refusal) && refusal.Status >= 400 && refusal.Status < 500
}

func (s *spaceScreen) resume() tea.Cmd { return s.load() }

func (s *spaceScreen) load() tea.Cmd {
	e, me, space, named := s.env, s.env.me, s.space, s.named
	return func() tea.Msg {
		loaded := spaceLoaded{}
		if named {
			if me.Kind == "" {
				var err error
				if me, err = e.api.Me(e.ctx); err != nil {
					return toMsg{s, spaceLoaded{err: err}}
				}
				loaded.me = &me
			}
			spaces, err := e.api.Spaces(e.ctx)
			if err != nil {
				return toMsg{s, spaceLoaded{err: err}}
			}
			for _, each := range spaces {
				if each.Name == space.Name {
					loaded.space = &each
				}
			}
			if loaded.space == nil {
				return toMsg{s, spaceLoaded{err: fmt.Errorf("you see no space named %q", space.Name)}}
			}
			space = *loaded.space
		}
		loaded.held, loaded.err = holdings(e, me, space)
		return toMsg{s, loaded}
	}
}

// holdings returns what the space holds, as far as the caller sees it: only
// the space's editors see its model providers and MCP servers.
func holdings(e *env, me v1.Me, space v1.Space) (held, error) {
	var h held
	var err error
	if h.agents, err = e.api.Agents(e.ctx, space.Name); err != nil || !edits(me, space) {
		return h, err
	}
	if h.providers, err = e.api.Providers(e.ctx, space.Name); err != nil {
		return h, err
	}
	h.servers, err = e.api.McpServers(e.ctx, space.Name)
	return h, err
}

func (s *spaceScreen) update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case spaceWatched:
		first := !s.watched
		s.watched = true
		var cmds []tea.Cmd
		switch {
		case msg.err != nil && refusedForGood(msg.err):
			// The screen goes on without the space's events.
		case msg.err != nil:
			cmds = append(cmds, s.after(watchAgain{}, 3*time.Second))
		default:
			s.events, s.reading = msg.events, false
		}
		if first {
			cmds = append(cmds, s.load())
		} else {
			// The screens read again what changed while no stream was open.
			cmds = append(cmds, func() tea.Msg { return spaceChange{space: s.space.Name} })
		}
		return tea.Batch(cmds...)
	case spaceRead:
		if msg.err != nil {
			msg.events.Close()
			s.events = nil
			if s.ctx.Err() != nil {
				return nil
			}
			return s.after(watchAgain{}, time.Second)
		}
		change := spaceChange{space: s.space.Name, event: &msg.event}
		return tea.Batch(func() tea.Msg { return change }, s.read(msg.events))
	case watchAgain:
		return s.watch()
	case spaceLoaded:
		s.loaded, s.err = true, msg.err
		if msg.me != nil {
			s.env.me = *msg.me
		}
		if msg.err != nil {
			return lost(msg.err)
		}
		if msg.space != nil {
			s.space, s.named = *msg.space, false
		}
		s.held = msg.held
		s.menu.set(s.entries())
		loading := s.loadRecent()
		if s.events != nil && !s.reading {
			// The events that came since the stream opened follow the load.
			s.reading = true
			return tea.Batch(loading, s.read(s.events))
		}
		return loading
	case recentLoaded:
		if msg.gen == s.gen && msg.err == nil {
			s.recentBy[msg.agent] = msg.sessions
			s.fillRecent()
		}
	case tea.KeyPressMsg:
		name := shortcut(msg)
		switch {
		case s.inRecent && (name == "up" || name == "k") && s.recent.cursor == 0:
			s.inRecent = false
			return nil
		case s.inRecent && s.recent.key(msg):
			return nil
		case !s.inRecent && (name == "down" || name == "j") && s.menu.cursor == len(s.menu.rows)-1 && len(s.recent.rows) > 0:
			s.inRecent = true
			s.recent.cursor = 0
			return nil
		case !s.inRecent && s.menu.key(msg):
			return nil
		}
		if !s.loaded || s.err != nil {
			return nil
		}
		switch name {
		case "enter":
			if s.inRecent {
				return s.openRecent()
			}
			return s.open(s.menu.cursor)
		case "a":
			return s.open(0)
		case "p":
			return s.open(1)
		case "m":
			return s.open(2)
		case "s":
			return s.open(3)
		case "r":
			return s.load()
		}
	}
	return nil
}

// follow takes what changed in the space.
func (s *spaceScreen) follow(change spaceChange) tea.Cmd {
	event := change.event
	switch {
	case change.space != s.space.Name:
		return nil
	case event == nil:
		return s.load()
	case event.Space != nil:
		s.space = *event.Space
	case event.Session != nil:
		if s.recentBy != nil {
			s.recentBy[event.Session.AgentID] = put(s.recentBy[event.Session.AgentID], *event.Session, func(each v1.Session) string { return each.ID })
			s.fillRecent()
		}
		return nil
	case event.Deleted != nil && event.Deleted.Kind == "space":
		s.err = errors.New("the space was deleted")
		return nil
	case !s.held.apply(*event):
		return nil
	}
	s.menu.set(s.entries())
	return nil
}

// loadRecent returns the commands that load the newest sessions of the
// space's agents, all at once, for the list of recent sessions.
func (s *spaceScreen) loadRecent() tea.Cmd {
	e, gen := s.env, s.gen+1
	s.gen, s.recentBy = gen, map[string][]v1.Session{}
	s.fillRecent()
	var cmds []tea.Cmd
	for _, agent := range s.held.agents[:min(len(s.held.agents), recentAgents)] {
		cmds = append(cmds, func() tea.Msg {
			sessions, err := e.api.Sessions(e.ctx, agent.ID, "", recentShown)
			return toMsg{s, recentLoaded{gen, agent.ID, sessions, err}}
		})
	}
	return tea.Batch(cmds...)
}

// fillRecent lays out the newest of the loaded sessions as the rows of a
// table.
func (s *spaceScreen) fillRecent() {
	var all []v1.Session
	for _, sessions := range s.recentBy {
		all = append(all, sessions...)
	}
	slices.SortStableFunc(all, func(a, b v1.Session) int { return b.CreatedAt.Compare(a.CreatedAt) })
	s.shown = all[:min(len(all), recentShown)]
	var cells [][]string
	for _, session := range s.shown {
		agent := session.AgentID
		for _, each := range s.held.agents {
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
		cells = append(cells, []string{agent, titleOf(session), last, mutedStyle.Render(ago(session.CreatedAt))})
	}
	s.recent.setTable([]string{"Agent", "Session", "Last turn", "Created"}, cells, 1)
	if len(cells) == 0 {
		s.inRecent = false
	}
}

// openRecent opens the conversation of the recent session under the cursor.
func (s *spaceScreen) openRecent() tea.Cmd {
	at := s.recent.index()
	if at < 0 {
		return nil
	}
	session := s.shown[at]
	for _, agent := range s.held.agents {
		if agent.ID == session.AgentID {
			return push(newChat(s.env, s.space, agent, session))
		}
	}
	return nil
}

// apply takes an event of the space into what it holds, and reports whether
// what it holds changed.
func (h *held) apply(event client.SpaceEvent) bool {
	switch {
	case event.Agent != nil:
		h.agents = put(h.agents, *event.Agent, func(a v1.Agent) string { return a.ID })
	case event.Provider != nil:
		h.providers = put(h.providers, *event.Provider, func(p v1.Provider) string { return p.ID })
	case event.McpServer != nil:
		h.servers = put(h.servers, *event.McpServer, func(m v1.McpServer) string { return m.ID })
	case event.Deleted == nil:
		return false
	case event.Deleted.Kind == "agent":
		h.agents = without(h.agents, event.Deleted.ID, func(a v1.Agent) string { return a.ID })
	case event.Deleted.Kind == "provider":
		h.providers = without(h.providers, event.Deleted.ID, func(p v1.Provider) string { return p.ID })
	case event.Deleted.Kind == "mcp_server":
		h.servers = without(h.servers, event.Deleted.ID, func(m v1.McpServer) string { return m.ID })
	default:
		return false
	}
	return true
}

// put returns the items with the item in place of the one with its ID, or
// after them if none has it. The screens share what they hold, so put
// changes a copy.
func put[T any](items []T, item T, id func(T) string) []T {
	i := slices.IndexFunc(items, func(each T) bool { return id(each) == id(item) })
	if i < 0 {
		return append(slices.Clip(items), item)
	}
	items = slices.Clone(items)
	items[i] = item
	return items
}

// without returns the items without the one with the ID, in a copy.
func without[T any](items []T, gone string, id func(T) string) []T {
	return slices.DeleteFunc(slices.Clone(items), func(each T) bool { return id(each) == gone })
}

// open opens the view of the menu's entry.
func (s *spaceScreen) open(entry int) tea.Cmd {
	s.menu.cursor = entry
	switch entry {
	case 0:
		return push(newAgents(s.env, s.space))
	case 1:
		return push(newProviders(s.env, s.space))
	case 2:
		return push(newServers(s.env, s.space))
	}
	return push(newSecretStore(s.env, s.space))
}

// entries returns the rows of the menu: each view, with what it holds.
func (s *spaceScreen) entries() []string {
	serverNames := serverNamesShown(s.held.servers)
	names := func(count int, name func(int) string) string {
		var shown []string
		for i := 0; i < count && i < 4; i++ {
			shown = append(shown, name(i))
		}
		if count > 4 {
			shown = append(shown, "…")
		}
		return mutedStyle.Render(strings.Join(shown, ", "))
	}
	h := s.held
	store := mutedStyle.Render("none")
	if vault := vaultOf(s.space); vault != nil {
		store = mutedStyle.Render(vault.Address + "  " + vault.Mount + "/" + vault.Path)
	}
	providers := pad(strconv.Itoa(len(h.providers)), 5) + names(len(h.providers), func(i int) string { return h.providers[i].Name })
	servers := pad(strconv.Itoa(len(h.servers)), 5) + names(len(h.servers), func(i int) string { return serverNames[i] })
	if !edits(s.env.me, s.space) {
		// The caller does not see them.
		providers, servers = pad("-", 5), pad("-", 5)
	}
	return []string{
		pad("Agents", 18) + pad(strconv.Itoa(len(h.agents)), 5) + names(len(h.agents), func(i int) string { return h.agents[i].Name }),
		pad("Model providers", 18) + providers,
		pad("MCP servers", 18) + servers,
		pad("Secret store", 23) + store,
	}
}

func (s *spaceScreen) view(width, height int) string {
	switch {
	case s.err != nil:
		return errorView(s.err, width)
	case !s.loaded:
		return " " + mutedStyle.Render("Loading…")
	}
	role := roleOf(s.env.me, s.space)
	if role == "" {
		role = "anyone"
	}
	s.menu.blur, s.recent.blur = s.inRecent, !s.inRecent
	lines := []string{
		" " + titleStyle.Render(s.space.Name) + mutedStyle.Render("  ·  your role: ") + role, "",
		s.menu.view(width-1, 4), "",
	}
	if len(s.recent.rows) > 0 {
		lines = append(lines, " "+headingStyle.Render("Recent sessions"), s.recent.view(width-1, height-len(lines)-2), "")
	}
	if !edits(s.env.me, s.space) {
		lines = append(lines, " "+mutedStyle.Render("Only the space's editors see and change its model providers and MCP servers."))
	}
	return strings.Join(lines, "\n")
}

func (s *spaceScreen) hints() []hint {
	return []hint{{"↑↓", "move"}, {"enter", "open"}, {"a p m s", "agents, providers, MCP, secrets"}, {"r", "reload"}}
}

func (s *spaceScreen) help() []helpSection {
	return helpOf("Space", []hint{
		{"enter", "open the view or the recent session under the cursor"}, {"↓ from the last view", "recent sessions, ↑ back"}, {"a", "agents"}, {"p", "model providers"}, {"m", "MCP servers"}, {"s", "secret store"}, {"r", "reload"},
	}, true)
}

// vaultOf returns the Vault secret that the space's secret store is, if it
// has one.
func vaultOf(space v1.Space) *v1.VaultSecret {
	if space.SecretProvider == nil {
		return nil
	}
	return space.SecretProvider.Vault
}
