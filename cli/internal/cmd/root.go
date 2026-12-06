// Package cmd is the aviary command, which registers the agents of an Aviary
// installation and talks to them.
package cmd

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"aviary/cli/internal/client"
)

// Execute runs the command with the process's arguments, and returns the
// process's exit status.
func Execute() int {
	command := root()
	if err := command.ExecuteContext(context.Background()); err != nil {
		fmt.Fprintln(command.ErrOrStderr(), "Error:", err)
		return 1
	}
	return 0
}

// options are the flags that every command takes.
type options struct {
	server    string
	tokenFile string
	cluster   client.Cluster
	output    string
	space     string
}

// transport returns what sends the requests to the API: with the token in
// the token file, if there is one.
func (o *options) transport() http.RoundTripper {
	file := o.tokenFile
	if file == "" {
		file = os.Getenv("AVIARY_TOKEN_FILE")
	}
	if file == "" {
		return http.DefaultTransport
	}
	return client.Bearer{File: file, Next: http.DefaultTransport}
}

// spaceName returns the space that the command works in, or empty for the
// default space when it creates, and for every space when it lists.
func (o *options) spaceName() string {
	if o.space != "" {
		return o.space
	}
	return os.Getenv("AVIARY_SPACE")
}

func root() *cobra.Command {
	o := &options{}
	command := &cobra.Command{
		Use:   "aviary",
		Short: "Register the agents of an Aviary installation, and talk to them",
		Long: `aviary registers the model providers, MCP servers and agents of an Aviary
installation, lists their sessions and talks to the agents.

It reaches the API at --server or $AVIARY_SERVER. Without either, it forwards
a local port to the Supervisors of the cluster that the kubeconfig names, as
kubectl port-forward does. Installed as kubectl-aviary on the PATH, it is
also kubectl aviary.

Where callers sign in, it sends the token in the file at --token-file or
$AVIARY_TOKEN_FILE: a token of one of the installation's identity providers.
It reads the file for each request, so that a token renewed in the file is
sent from then on.

Commands that take an agent, a provider or an MCP server take its ID, the
beginning of its ID, or its name, as long as these name one.

What is registered is in a space. With --space or $AVIARY_SPACE, commands
create in that space, list only what is in it, and find names in it.
Without either, they create in the default space and list from every
space.`,
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(*cobra.Command, []string) error {
			switch o.output {
			case "table", "json", "yaml":
				return nil
			}
			return fmt.Errorf("--output must be table, json or yaml, not %q", o.output)
		},
	}
	flags := command.PersistentFlags()
	flags.StringVar(&o.server, "server", "", "address of the Aviary API, such as https://aviary.example.com (default $AVIARY_SERVER)")
	flags.StringVar(&o.tokenFile, "token-file", "", "file of the token to send, where callers sign in (default $AVIARY_TOKEN_FILE)")
	flags.StringVar(&o.cluster.Kubeconfig, "kubeconfig", "", "kubeconfig file of the cluster, when there is no server")
	flags.StringVar(&o.cluster.Context, "context", "", "kubeconfig context of the cluster")
	flags.StringVarP(&o.cluster.Namespace, "namespace", "n", "aviary-system", "namespace of the Aviary installation in the cluster")
	flags.StringVarP(&o.output, "output", "o", "table", "output format: table, json or yaml")
	flags.StringVar(&o.space, "space", "", "the space to create in and to list (default $AVIARY_SPACE)")
	command.AddCommand(
		harnessesCommand(o), spacesCommand(o), providersCommand(o), mcpCommand(o), agentsCommand(o), sessionsCommand(o),
		chatCommand(o), tuiCommand(o), whoamiCommand(o),
	)
	return command
}

// connect returns a client of the API, and a function that stops what
// connect started to reach it.
func (o *options) connect(ctx context.Context) (*client.Client, func(), error) {
	address, err := client.Server(o.server, os.Getenv("AVIARY_SERVER"))
	if err != nil {
		return nil, nil, err
	}
	stop := func() {}
	forwarded := address == ""
	if forwarded {
		if address, stop, err = client.Forward(ctx, o.cluster); err != nil {
			return nil, nil, err
		}
	}
	api := client.New(address, &http.Client{Transport: o.transport()})
	api.Forwarded = forwarded
	return api, stop, nil
}

func whoamiCommand(o *options) *cobra.Command {
	return &cobra.Command{
		Use:   "whoami",
		Short: "Show who the API takes you for",
		Long: `Show who the API takes you for: a person or a service with a token of
an identity provider, by its issuer, subject and name, or anyone where
callers do not sign in. ADMIN tells whether you may do everything, and ROLES
your roles in spaces.`,
		Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return o.run(command, func(ctx context.Context, api *client.Client) error {
				me, err := api.Me(ctx)
				if err != nil {
					return err
				}
				var roles []string
				for _, space := range slices.Sorted(maps.Keys(me.Roles)) {
					roles = append(roles, space+"="+me.Roles[space])
				}
				row := []string{me.Kind, orNone(me.Issuer), orNone(me.Subject), orNone(me.Name), fmt.Sprint(me.Admin), orNone(strings.Join(roles, ","))}
				return o.show(command.OutOrStdout(), me, []string{"KIND", "ISSUER", "SUBJECT", "NAME", "ADMIN", "ROLES"}, [][]string{row})
			})
		},
	}
}

// run runs do with a client of the API.
func (o *options) run(command *cobra.Command, do func(context.Context, *client.Client) error) error {
	ctx := command.Context()
	api, stop, err := o.connect(ctx)
	if err != nil {
		return err
	}
	defer stop()
	return do(ctx, api)
}
