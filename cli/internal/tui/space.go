package tui

import (
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "aviary/api/v1"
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

func newSpace(e *env, space v1.Space) *spaceScreen {
	return &spaceScreen{env: e, space: space}
}

// newSpaceNamed returns the screen of the space with the name, which it looks
// up as it loads.
func newSpaceNamed(e *env, name string) *spaceScreen {
	return &spaceScreen{env: e, space: v1.Space{Name: name}, named: true}
}

func (s *spaceScreen) title() string { return s.space.Name }

func (s *spaceScreen) init() tea.Cmd { return s.load() }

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
	case spaceLoaded:
		s.loaded, s.err = true, msg.err
		if msg.me != nil {
			s.env.me = *msg.me
		}
		if msg.err != nil {
			return refused(msg.err)
		}
		if msg.space != nil {
			s.space, s.named = *msg.space, false
		}
		s.held = msg.held
		s.menu.set(s.entries())
	case tea.KeyPressMsg:
		if s.menu.key(msg) {
			return nil
		}
		if !s.loaded || s.err != nil {
			return nil
		}
		switch shortcut(msg) {
		case "enter":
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
	servers := pad(strconv.Itoa(len(h.servers)), 5) + names(len(h.servers), func(i int) string { return h.servers[i].Name })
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
		return " " + errorStyle.Render(explain(s.err))
	case !s.loaded:
		return " " + mutedStyle.Render("Loading…")
	}
	role := roleOf(s.env.me, s.space)
	if role == "" {
		role = "anyone"
	}
	lines := []string{
		" " + titleStyle.Render(s.space.Name) + mutedStyle.Render("  ·  your role: ") + role, "",
		s.menu.view(width-1, 4), "",
	}
	if !edits(s.env.me, s.space) {
		lines = append(lines, " "+mutedStyle.Render("Only the space's editors see and change its model providers and MCP servers."))
	}
	return strings.Join(lines, "\n")
}

func (s *spaceScreen) hints() []hint {
	return []hint{{"↑↓", "move"}, {"enter", "open"}, {"a p m s", "agents, providers, MCP, secrets"}, {"r", "reload"}}
}

// vaultOf returns the Vault secret that the space's secret store is, if it
// has one.
func vaultOf(space v1.Space) *v1.VaultSecret {
	if space.SecretProvider == nil {
		return nil
	}
	return space.SecretProvider.Vault
}
