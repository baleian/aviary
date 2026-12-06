package cmd

import (
	"context"
	"errors"
	"io"
	"os"

	"github.com/spf13/cobra"
	"golang.org/x/term"
	"k8s.io/klog/v2"

	"aviary/cli/internal/client"
	"aviary/cli/internal/tui"
)

func tuiCommand(o *options) *cobra.Command {
	return &cobra.Command{
		Use:   "tui",
		Short: "Go through the installation, register agents and talk to them in a terminal UI",
		Long: `Open a terminal UI: the spaces that you see, and in each its agents, model
providers, MCP servers and secret store. Editors of a space register and
change what it holds, and everyone with a role talks to its agents, in new
sessions or in those that go on.

With --space or $AVIARY_SPACE, the UI opens that space.`,
		Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
				return errors.New("aviary tui needs a terminal")
			}
			// What the cluster's client logs would break the screen.
			klog.SetOutput(io.Discard)
			klog.LogToStderr(false)
			return o.run(command, func(ctx context.Context, api *client.Client) error {
				talk := func(ctx context.Context, agent string) (tui.Remote, error) {
					return o.remote(ctx, api, agent)
				}
				connection := "API " + api.Address()
				if api.Forwarded {
					kubeContext := o.cluster.Context
					if kubeContext == "" {
						kubeContext = "(current)"
					}
					connection = "kube context " + kubeContext + " · port-forward"
				}
				return tui.Run(ctx, tui.Config{API: api, Space: o.spaceName(), Talk: talk, Connection: connection})
			})
		},
	}
}
