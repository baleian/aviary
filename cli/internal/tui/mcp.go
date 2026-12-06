package tui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	v1 "aviary/api/v1"
)

// mcpServers shows the MCP servers of the session's next turns: to an editor
// of the space, the form that changes them, once the space's servers are
// listed, and to others which are on.
func (s *chatScreen) mcpServers() tea.Cmd {
	switch {
	case s.session.ID == "":
		return told("The first message begins the session: then its MCP servers change.")
	case s.session.EndedAt != nil:
		return nil
	case !edits(s.env.me, s.space):
		var names []string
		for _, server := range s.session.McpServers {
			names = append(names, server.Name)
		}
		on := "none"
		if len(names) > 0 {
			on = strings.Join(names, ", ")
		}
		return told("MCP servers: " + on + ". The space's editors change them.")
	}
	e, agent, session, space := s.env, s.agent, s.session, s.space.Name
	return tea.Batch(told("Listing the space's MCP servers…"), func() tea.Msg {
		listed, err := e.api.McpServers(e.ctx, space)
		if err != nil {
			return refused(err)()
		}
		return pushMsg{mcpForm(e, agent, session, listed)}
	})
}

// mcpForm returns the form that sets the MCP servers of the session's next
// turns: those of the listed servers of the space that the person picks, or
// its agent's.
func mcpForm(e *env, agent v1.Agent, session v1.Session, listed []v1.McpServer) *formScreen {
	var on []string
	for _, server := range session.McpServers {
		on = append(on, server.ID)
	}
	which, chosen := "choose", slices.Clone(on)
	var options []huh.Option[string]
	for _, server := range listed {
		label := server.Name
		if slices.Contains(agent.McpServers, server.ID) {
			label += "  " + mutedStyle.Render("the agent's")
		}
		// The field's border, the cursor and the mark come before an option.
		options = append(options, huh.NewOption(optionIn(label, e.width, 6), server.ID).Selected(slices.Contains(on, server.ID)))
	}
	return &formScreen{
		env:  e,
		name: "MCP servers",
		build: func() *huh.Form {
			return huh.NewForm(
				huh.NewGroup(
					huh.NewSelect[string]().Title("MCP servers of the session").
						Description("They change from the session's next message.").
						Options(huh.NewOption("Choose them", "choose"), huh.NewOption("The agent's", "agent")).Value(&which),
				),
				huh.NewGroup(
					// The height holds the title, the description and the options.
					huh.NewMultiSelect[string]().Title("MCP servers").Description("space or x picks a server.").
						Options(options...).Value(&chosen).Height(min(len(options), 10)+3),
				).WithHideFunc(func() bool { return which != "choose" || len(options) == 0 }),
			)
		},
		send: func() (string, error) {
			if which == "agent" {
				_, err := e.api.ResetSessionMcpServers(e.ctx, session.ID)
				return "The session takes its agent's MCP servers from its next message.", err
			}
			for _, server := range listed {
				was, is := slices.Contains(on, server.ID), slices.Contains(chosen, server.ID)
				if was == is {
					continue
				}
				if _, err := e.api.SetSessionMcpServer(e.ctx, session.ID, server.ID, is); err != nil {
					return "", err
				}
			}
			return "The session takes these MCP servers from its next message.", nil
		},
	}
}
