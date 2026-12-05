package cmd

import (
	"context"
	"time"

	"github.com/spf13/cobra"

	v1 "aviary/api/v1"
	"aviary/cli/internal/client"
)

func sessionsCommand(o *options) *cobra.Command {
	command := &cobra.Command{Use: "sessions", Short: "List and end the sessions of agents"}
	show := func(command *cobra.Command, value any, sessions ...v1.Session) error {
		var rows [][]string
		for _, s := range sessions {
			last, ended := "-", "-"
			if s.LastTurn != nil {
				last = s.LastTurn.State
				if s.LastTurn.Waiting {
					last += ", waiting for an answer"
				}
			}
			if s.EndedAt != nil {
				ended = s.EndedAt.Local().Format(time.DateTime)
			}
			rows = append(rows, []string{s.ID, orNone(s.Title), s.CreatedAt.Local().Format(time.DateTime), last, orNone(s.Sandbox), ended})
		}
		return o.show(command.OutOrStdout(), value, []string{"ID", "TITLE", "CREATED", "LAST TURN", "SANDBOX", "ENDED"}, rows)
	}
	var limit int
	var before string
	list := &cobra.Command{
		Use:   "list AGENT",
		Short: "List the sessions of an agent, newest first",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			return o.run(command, func(ctx context.Context, api *client.Client) error {
				agent, err := findAgent(ctx, api, o.spaceName(), args[0])
				if err != nil {
					return err
				}
				sessions, err := api.Sessions(ctx, agent, before, limit)
				if err != nil {
					return err
				}
				return show(command, v1.Sessions{Sessions: sessions}, sessions...)
			})
		},
	}
	list.Flags().IntVar(&limit, "limit", 20, "the most sessions to list, up to 100")
	list.Flags().StringVar(&before, "before", "", "list the sessions older than the one with this ID")
	command.AddCommand(list, &cobra.Command{
		Use:   "get SESSION",
		Short: "Show a session by its ID",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			return o.run(command, func(ctx context.Context, api *client.Client) error {
				session, err := api.Session(ctx, args[0])
				if err != nil {
					return err
				}
				return show(command, session, session)
			})
		},
	}, &cobra.Command{
		Use:   "delete SESSION",
		Short: "End a session by its ID, and delete its sandbox",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			return o.run(command, func(ctx context.Context, api *client.Client) error {
				session, err := api.EndSession(ctx, args[0])
				if err != nil {
					return err
				}
				return show(command, session, session)
			})
		},
	})
	return command
}
