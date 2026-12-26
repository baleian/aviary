package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"

	"github.com/spf13/cobra"

	"aviary/cli/internal/client"
)

func readTurnCommand(o *options) *cobra.Command {
	var after, item int
	var at string
	var decode bool
	var revision, offset int64
	cmd := &cobra.Command{
		Use: "read SESSION SEQ", Short: "Read a turn page as JSON, or write one of its long values to stdout",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			seq, err := strconv.Atoi(args[1])
			if err != nil || seq < 1 || seq >= math.MaxInt32 {
				return errors.New("specify the turn number in the session")
			}
			if after < 0 || item < 0 || offset < 0 || (at == "" && (item != 0 || offset != 0 || decode)) || (after != 0 && at != "") {
				return errors.New("specify either --after or --at with its item number")
			}
			if decode && offset != 0 {
				return errors.New("specify either --offset or --decode")
			}
			if (after != 0 || offset != 0) && revision < 0 {
				return errors.New("continue with --revision from the turn page")
			}
			return o.run(cmd, func(ctx context.Context, api *client.Client) error {
				page, err := api.Turns(ctx, args[0], seq+1, 1)
				if err != nil {
					return err
				}
				if len(page) != 1 || page[0].Seq != seq {
					return errors.New("turn not found")
				}
				t := page[0]
				if t.Revision == nil {
					return errors.New("missing turn revision")
				}
				if revision >= 0 && *t.Revision != revision {
					return errors.New("turn changed, read the first page again")
				}
				out := cmd.OutOrStdout()
				if after > 0 {
					more, err := api.Items(ctx, args[0], t.ID, *t.Revision, after)
					if err != nil {
						return err
					}
					return json.NewEncoder(out).Encode(more)
				}
				if at == "" {
					return json.NewEncoder(out).Encode(t)
				}
				if item > len(t.Items) {
					more, err := api.Items(ctx, args[0], t.ID, *t.Revision, item-1)
					if err != nil {
						return err
					}
					t.Excerpts = more.Excerpts
				}
				for _, ref := range t.Excerpts {
					if ref.Item == item && ref.At == at {
						if decode {
							return api.WriteFile(ctx, args[0], ref, out)
						}
						return api.WriteBody(ctx, args[0], ref, offset, ref.End, out)
					}
				}
				return errors.New("no such excerpt on the turn")
			})
		},
	}
	flags := cmd.Flags()
	flags.IntVar(&after, "after", 0, "continue after this item number (next_item)")
	flags.Int64Var(&revision, "revision", -1, "require this turn revision when continuing a read")
	flags.IntVar(&item, "item", 0, "the item from 1, or 0 for the message and the failure")
	flags.StringVar(&at, "at", "", "write the whole value at this place, as the excerpts of the page tell it")
	flags.Int64Var(&offset, "offset", 0, "start at this byte of the value")
	flags.BoolVar(&decode, "decode", false, "write the file that the value is the base64 of")
	return cmd
}
