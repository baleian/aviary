package cmd

import (
	"cmp"
	"context"
	"errors"
	"time"

	"github.com/spf13/cobra"

	v1 "aviary/api/v1"
	"aviary/cli/internal/client"
)

func sessionsCommand(o *options) *cobra.Command {
	command := &cobra.Command{Use: "sessions", Short: "List, title, fork and end the sessions of agents"}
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
			owner := "-"
			if s.Owner != nil {
				owner = cmp.Or(s.Owner.Name, s.Owner.Subject)
			}
			rows = append(rows, []string{
				s.ID, orNone(s.Title), owner, s.CreatedAt.Local().Format(time.DateTime), s.ActiveAt.Local().Format(time.DateTime),
				last, orNone(s.Sandbox), ended,
			})
		}
		return o.show(command.OutOrStdout(), value, []string{"ID", "TITLE", "OWNER", "CREATED", "ACTIVE", "LAST TURN", "SANDBOX", "ENDED"}, rows)
	}
	var limit int
	var before, order string
	var mine bool
	list := &cobra.Command{
		Use:   "list [AGENT]",
		Short: "List the sessions of an agent, or of the agents of the space that --space names, newest first",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			if order != "created" && order != "active" {
				return errors.New("--order takes created or active")
			}
			if len(args) == 0 && o.spaceName() == "" {
				return errors.New("list takes an agent, or --space for the sessions of the space's agents")
			}
			return o.run(command, func(ctx context.Context, api *client.Client) error {
				query := client.SessionQuery{Space: o.spaceName(), Mine: mine, Active: order == "active", Limit: limit}
				if len(args) > 0 {
					agent, err := findAgent(ctx, api, o.spaceName(), args[0])
					if err != nil {
						return err
					}
					query.Agent = agent
				}
				if before != "" {
					// The page after a session by activity begins where it
					// was active last.
					last := v1.Session{ID: before}
					if query.Active {
						var err error
						if last, err = api.Session(ctx, before); err != nil {
							return err
						}
					}
					query = query.Next(last)
				}
				sessions, err := api.ListSessions(ctx, query)
				if err != nil {
					return err
				}
				return show(command, v1.Sessions{Sessions: sessions}, sessions...)
			})
		},
	}
	list.Flags().IntVar(&limit, "limit", 20, "the most sessions to list, up to 100")
	list.Flags().StringVar(&before, "before", "", "list the sessions after the one with this ID")
	list.Flags().StringVar(&order, "order", "created", "created, for the sessions that began last first, or active, for those that were active last first")
	list.Flags().BoolVar(&mine, "mine", false, "list only the sessions that you opened, where callers sign in")
	var title string
	update := &cobra.Command{
		Use:   "update SESSION",
		Short: "Give a session by its ID a title, or take its title away with an empty one",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			if !command.Flags().Changed("title") {
				return errors.New(`update takes --title: the session's title, or "" to take it away`)
			}
			return o.run(command, func(ctx context.Context, api *client.Client) error {
				session, err := api.TitleSession(ctx, args[0], title)
				if err != nil {
					return err
				}
				return show(command, session, session)
			})
		},
	}
	update.Flags().StringVar(&title, "title", "", "the session's title, at most 200 characters")
	command.AddCommand(list, update, readTurnCommand(o), &cobra.Command{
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
		Use:   "fork SESSION",
		Short: "Fork a session by its ID: open a session that goes on from its last turn",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			return o.run(command, func(ctx context.Context, api *client.Client) error {
				session, err := api.ForkSession(ctx, args[0])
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
