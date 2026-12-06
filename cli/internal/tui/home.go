package tui

import (
	"errors"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "aviary/api/v1"
	"aviary/cli/internal/client"
)

// home is the first screen: who calls the API, and the spaces that they see.
type home struct {
	env    *env
	spaces []v1.Space
	list   list
	loaded bool
	err    error
}

type homeLoaded struct {
	me     v1.Me
	spaces []v1.Space
	err    error
}

func newHome(e *env) *home {
	return &home{env: e}
}

func (h *home) title() string { return "Spaces" }

func (h *home) init() tea.Cmd { return h.load() }

func (h *home) resume() tea.Cmd { return h.load() }

func (h *home) load() tea.Cmd {
	e := h.env
	return func() tea.Msg {
		me, err := e.api.Me(e.ctx)
		var spaces []v1.Space
		if err == nil {
			spaces, err = e.api.Spaces(e.ctx)
		}
		return toMsg{h, homeLoaded{me, spaces, err}}
	}
}

func (h *home) update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case homeLoaded:
		h.loaded, h.err = true, msg.err
		if msg.err != nil {
			return nil
		}
		h.env.me, h.spaces = msg.me, msg.spaces
		cells := make([][]string, len(h.spaces))
		for i, space := range h.spaces {
			cells[i] = []string{space.Name, roleOf(h.env.me, space), mutedStyle.Render(storeOf(space))}
		}
		h.list.setTable([]string{"Space", "Role", "Secret store"}, cells, 2)
	case tea.KeyPressMsg:
		if h.list.key(msg) {
			return nil
		}
		switch shortcut(msg) {
		case "enter":
			if len(h.spaces) > 0 {
				return push(newSpace(h.env, h.spaces[h.list.cursor]))
			}
		case "r":
			return h.load()
		}
	}
	return nil
}

func (h *home) view(width, height int) string {
	var lines []string
	where := ""
	if connection := h.env.config.Connection; connection != "" {
		where = " " + mutedStyle.Render(connection)
	}
	switch {
	case h.err != nil:
		return h.unreached(width, where)
	case !h.loaded:
		return " " + mutedStyle.Render("Loading…")
	}
	lines = append(lines, " "+whoIs(h.env.me))
	if where != "" {
		lines = append(lines, where)
	}
	lines = append(lines, "", " "+headingStyle.Render("Spaces"))
	if len(h.spaces) == 0 {
		lines = append(lines, " "+mutedStyle.Render("You have no role in any space. Ask an administrator for access."))
		return strings.Join(lines, "\n")
	}
	lines = append(lines, h.list.view(width-1, height-len(lines)))
	return strings.Join(lines, "\n")
}

// unreached returns the body for a failed request: why, and, if the API could
// not be reached, what to check.
func (h *home) unreached(width int, where string) string {
	var refusal *client.Error
	if errors.As(h.err, &refusal) {
		return errorView(h.err, width)
	}
	lines := []string{where, " " + errorStyle.Render("Cannot reach the API."), errorView(h.err, width), "",
		" " + "Check --server, $AVIARY_SERVER or the kubeconfig, then press r."}
	if where == "" {
		lines = lines[1:]
	}
	return strings.Join(lines, "\n")
}

func (h *home) hints() []hint {
	if h.err != nil || len(h.spaces) == 0 && h.loaded {
		return []hint{{"r", "reload"}}
	}
	return []hint{{"↑↓", "move"}, {"enter", "open"}, {"r", "reload"}}
}

func (h *home) help() []helpSection {
	return helpOf("Spaces", []hint{{"enter", "open the space under the cursor"}, {"r", "reload"}}, true)
}

// whoIs says who the API takes the caller for.
func whoIs(me v1.Me) string {
	if me.Kind != "person" {
		return mutedStyle.Render("No sign-in: every caller may do everything.")
	}
	who := "Signed in as " + headingStyle.Render(me.Subject) + mutedStyle.Render(" at "+me.Issuer)
	if me.Admin {
		who += " · " + warnStyle.Render("administrator")
	}
	return who
}

// roleOf returns the caller's role in the space, as a person reads it.
func roleOf(me v1.Me, space v1.Space) string {
	switch {
	case space.Role != "":
		return space.Role
	case me.Admin:
		return "admin"
	}
	return ""
}

// storeOf says whether the space has a secret store.
func storeOf(space v1.Space) string {
	if space.SecretProvider == nil {
		return ""
	}
	return "◆ secret store"
}

// edits reports whether the caller may register what the space holds.
func edits(me v1.Me, space v1.Space) bool {
	return me.Admin || space.Role == "editor"
}
