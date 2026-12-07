// Package tui is aviary tui: a terminal UI in which a person goes through
// the spaces of an Aviary installation and what is in them, registers model
// providers, MCP servers and agents, and talks to agents.
package tui

import (
	"context"
	"errors"
	"iter"
	"os"

	tea "charm.land/bubbletea/v2"
	"github.com/a2aproject/a2a-go/v2/a2a"

	"aviary/cli/internal/client"
)

// Config is what the UI works with.
type Config struct {
	// API is the client of the installation's API.
	API *client.Client
	// Space is the name of the space to open first, or empty for the list
	// of spaces.
	Space string
	// Talk returns an A2A client of the agent with the ID, which asks for
	// the activity extension.
	Talk func(ctx context.Context, agent string) (Remote, error)
	// Connection says in a few words where the UI is connected, such as
	// "API https://aviary.example.com".
	Connection string
}

// Remote is what the UI uses of an A2A client of an agent.
type Remote interface {
	SendStreamingMessage(ctx context.Context, request *a2a.SendMessageRequest) iter.Seq2[a2a.Event, error]
	SubscribeToTask(ctx context.Context, request *a2a.SubscribeToTaskRequest) iter.Seq2[a2a.Event, error]
	CancelTask(ctx context.Context, request *a2a.CancelTaskRequest) (*a2a.Task, error)
}

// Run shows the UI until the person quits or ctx is done.
func Run(ctx context.Context, config Config) error {
	e := &env{ctx: ctx, api: config.API, config: config}
	// Without a working folder, mentions are relative to the process's.
	e.dir, _ = os.Getwd()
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
