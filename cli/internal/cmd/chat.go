package cmd

import (
	"context"
	"os"
	"os/signal"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"aviary/cli/internal/chat"
	"aviary/cli/internal/client"
)

func (o *options) remote(ctx context.Context, api *client.Client, agent string) (*chat.Agent, error) {
	return chat.NewAgent(ctx, api.Address()+"/a2a/agents/"+agent, o.transport())
}

func chatCommand(o *options) *cobra.Command {
	var session, message string
	var history int
	command := &cobra.Command{
		Use:   "chat AGENT [--session SESSION] [-m MESSAGE]",
		Short: "Talk to an agent",
		Long: `Talk to an agent over A2A: each line is a message, and the agent's answer
streams back, with a line for each of its tool calls, thoughts and plans.
The first message begins a session, whose ID the command shows, and titles
it until the agent's harness gives a title: --session continues it later,
and shows its latest turns first. When the agent's harness asks for
permission, the command shows the options and sends the one chosen. Ctrl-C
cancels the agent's turn, and ends the conversation between turns.

With -m, the command sends just that message, and writes the agent's answer
to the standard output.`,
		Args: cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			return o.run(command, func(ctx context.Context, api *client.Client) error {
				agent, err := findAgent(ctx, api, o.spaceName(), args[0])
				if err != nil {
					return err
				}
				remote, err := o.remote(ctx, api, agent)
				if err != nil {
					return err
				}
				defer remote.Destroy()
				interrupts := make(chan os.Signal, 1)
				signal.Notify(interrupts, os.Interrupt)
				defer signal.Stop(interrupts)
				conversation := &chat.Conversation{
					Records: api, Remote: remote, Session: session, Out: command.OutOrStdout(), Notes: command.ErrOrStderr(),
					Prompt: term.IsTerminal(int(os.Stdin.Fd())), Interrupts: interrupts,
					Retitle: func(ctx context.Context, session, title string) error {
						_, err := api.TitleSession(ctx, session, title)
						return err
					},
				}
				conversation.Listen(command.InOrStdin())
				if message != "" {
					return conversation.Say(ctx, message)
				}
				if session != "" && history > 0 {
					turns, err := api.History(ctx, session, history)
					if err != nil {
						return err
					}
					conversation.Recall(turns)
				}
				return conversation.Run(ctx)
			})
		},
	}
	command.Flags().StringVar(&session, "session", "", "the ID of a session of the agent to continue")
	command.Flags().StringVarP(&message, "message", "m", "", "send just this message")
	command.Flags().IntVar(&history, "history", 10, "how many of the session's latest turns to show when continuing it")
	return command
}
