package cmd

import (
	"context"
	"net/http"
	"os"
	"os/signal"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"aviary/cli/internal/chat"
	"aviary/cli/internal/client"
)

// extending sends requests that ask for A2A extensions.
type extending struct {
	extensions string
	next       http.RoundTripper
}

func (e extending) RoundTrip(request *http.Request) (*http.Response, error) {
	request = request.Clone(request.Context())
	request.Header.Set("A2A-Extensions", e.extensions)
	return e.next.RoundTrip(request)
}

// remote returns an A2A client of the agent with the ID, which asks for the
// activity extension.
func (o *options) remote(ctx context.Context, api *client.Client, agent string) (*a2aclient.Client, error) {
	transport := extending{extensions: chat.Activity, next: o.transport()}
	served := []*a2a.AgentInterface{a2a.NewAgentInterface(api.Address()+"/a2a/agents/"+agent, a2a.TransportProtocolHTTPJSON)}
	return a2aclient.NewFromEndpoints(ctx, served, a2aclient.WithRESTTransport(&http.Client{Transport: transport}))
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
					Remote: remote, Session: session, Out: command.OutOrStdout(), Notes: command.ErrOrStderr(),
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
					turns, err := api.Turns(ctx, session, 0, history, false)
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
