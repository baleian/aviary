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

// agentsServers is the value of the last option of the form of a session's
// MCP servers, which gives the session its agent's servers again. No server
// has it as its ID.
const agentsServers = "agent's servers"

// mcpForm returns the form that sets the MCP servers of the session's next
// turns: those of the listed servers of the space that the person picks,
// each with what its check found, or, with the last option, its agent's.
func mcpForm(e *env, agent v1.Agent, session v1.Session, listed []v1.McpServer) *formScreen {
	var on []string
	for _, server := range session.McpServers {
		on = append(on, server.ID)
	}
	chosen := slices.Clone(on)
	checked := checkAll(e, held{servers: listed})
	options := func() []huh.Option[string] {
		var options []huh.Option[string]
		for _, server := range listed {
			label := server.Name
			if slices.Contains(agent.McpServers, server.ID) {
				label += "  " + mutedStyle.Render("the agent's")
			}
			status := mutedStyle.Render("stdio, runs in the sandbox")
			if server.Transport == v1.TransportHTTP {
				status = checked.label(server.ID, "tool")
			}
			// The field's border, the cursor and the mark come before an
			// option.
			options = append(options, huh.NewOption(optionIn(label+"  "+status, e.width, 6), server.ID).Selected(slices.Contains(on, server.ID)))
		}
		return append(options, huh.NewOption(keyStyle.Render("↺")+" Back to the agent's servers", agentsServers))
	}
	return &formScreen{
		env:  e,
		name: "MCP servers",
		build: func() *huh.Form {
			return huh.NewForm(huh.NewGroup(
				// The height holds the title, the description and the options.
				huh.NewMultiSelect[string]().Title("MCP servers of the session").
					Description("From its next message. space or x picks; the last one takes back every change.").
					OptionsFunc(options, &session.ID).Value(&chosen).Height(min(len(listed)+1, 10) + 3),
			))
		},
		send: func() (string, error) {
			if slices.Contains(chosen, agentsServers) {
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
