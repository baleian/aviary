package cmd

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"

	"github.com/spf13/cobra"

	"aviary/cli/internal/client"
)

func loginCommand(o *options) *cobra.Command {
	return &cobra.Command{
		Use:   "login",
		Short: "Sign in to the installation's identity provider, for the other commands",
		Long: `Sign in to the identity provider that the installation names for the
command line, and keep the token in the token file, ~/.config/aviary/token
unless --token-file or $AVIARY_TOKEN_FILE names another, with a refresh
token next to it. The other commands send the token, and renew it with the
refresh token before it expires.

Where the identity provider takes device codes, the command shows a page to
open in a browser, on any device, and a code to enter there, which also
works over SSH. Otherwise it shows a page to open in a browser on this
machine.`,
		Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			file, _ := o.tokenPath()
			if file == "" {
				return errors.New("no home directory for the token file: name one with --token-file")
			}
			ctx := command.Context()
			// Without a token: the one in the file may have expired.
			api, stop, err := o.connectWith(ctx, http.DefaultTransport)
			if err != nil {
				return err
			}
			defer stop()
			told, err := api.Auth(ctx)
			switch {
			case err != nil:
				return err
			case len(told.Issuers) == 0:
				return errors.New("callers of this installation do not sign in")
			case told.CLI == nil:
				return errors.New("the installation names no client of its identity provider for the command line, " +
					"in the chart's value auth.cli: give a token in a file with --token-file")
			}
			if err := client.SignIn(ctx, *told.CLI, file, command.ErrOrStderr()); err != nil {
				return err
			}
			signed := client.New(api.Address(), &http.Client{Transport: &client.Bearer{File: file, Next: http.DefaultTransport}})
			me, err := signed.Me(ctx)
			if err != nil {
				return fmt.Errorf("the API refuses the token of your sign-in: %w", err)
			}
			fmt.Fprintf(command.OutOrStdout(), "Signed in as %s.\n", cmp.Or(me.Name, me.Subject))
			return nil
		},
	}
}

func logoutCommand(o *options) *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Delete the token file and the refresh token next to it",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			file, _ := o.tokenPath()
			if file == "" {
				return nil
			}
			return client.DeleteToken(file)
		},
	}
}
