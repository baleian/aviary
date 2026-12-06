// Package tui is aviary tui: a terminal UI in which a person goes through
// the spaces of an Aviary installation and what is in them, registers model
// providers, MCP servers and agents, and talks to agents.
package tui

import (
	"context"
	"errors"

	tea "charm.land/bubbletea/v2"

	"aviary/cli/internal/client"
)

// Config is what the UI works with.
type Config struct {
	// API is the client of the installation's API.
	API *client.Client
	// Space is the name of the space to open first, or empty for the list
	// of spaces.
	Space string
}

// Run shows the UI until the person quits or ctx is done.
func Run(ctx context.Context, config Config) error {
	e := &env{ctx: ctx, api: config.API, config: config}
	first := []screen{newHome(e)}
	if config.Space != "" {
		first = append(first, newSpaceNamed(e, config.Space))
	}
	_, err := tea.NewProgram(newApp(e, first...), tea.WithContext(ctx)).Run()
	if errors.Is(err, tea.ErrProgramKilled) && ctx.Err() != nil {
		return nil
	}
	return err
}
