package cmd

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strconv"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"aviary/cli/internal/client"
	"aviary/cli/internal/shell"
)

// exitCode is the exit code of a command that aviary ran, with which aviary
// exits too.
type exitCode int

func (e exitCode) Error() string {
	return "the command exited with " + strconv.Itoa(int(e))
}

func shellCommand(o *options) *cobra.Command {
	return &cobra.Command{
		Use:   "shell SESSION [-- COMMAND [ARG...]]",
		Short: "Open a shell, or run a command, in a session's sandbox",
		Long: `Open a shell in the sandbox of a session by its ID, as the agent's user, in
/home/workspace. With a command after --, run that command instead, as in
aviary shell SESSION -- ls /home/.attachments.

When this command's input and output are a terminal, the shell or the command
runs in one. Otherwise the command reads this command's input and writes to
its output and error output. aviary shell exits with the command's exit code.

Where callers sign in, only the session's owner and administrators run
commands in its sandbox. A command with no input or output for as long as an
idle sandbox stays awake is closed.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			if dash := command.ArgsLenAtDash(); dash != -1 && dash != 1 || dash == -1 && len(args) > 1 {
				return errors.New("give the session, and the command after --")
			}
			session, run := args[0], args[1:]
			return o.run(command, func(ctx context.Context, api *client.Client) error {
				in, out, errs := command.InOrStdin(), command.OutOrStdout(), command.ErrOrStderr()
				inFile, outFile := terminal(in), terminal(out)
				tty := inFile != nil && outFile != nil
				query := url.Values{"stdin": {"true"}, "tty": {strconv.FormatBool(tty)}}
				if len(run) > 0 {
					query["command"] = run
				}
				conn, err := api.Exec(ctx, session, query)
				if err != nil {
					return err
				}
				var sizes <-chan shell.Size
				if tty {
					var restore func()
					if sizes, restore, err = shell.Terminal(inFile, outFile); err != nil {
						conn.CloseNow()
						return err
					}
					defer restore()
				}
				code, err := shell.Run(ctx, conn, in, out, errs, sizes)
				if err != nil {
					return err
				}
				if code != 0 {
					return exitCode(code)
				}
				return nil
			})
		},
	}
}

// terminal returns the file of the stream if it is a terminal, or nil.
func terminal(stream any) *os.File {
	if file, isFile := stream.(*os.File); isFile && term.IsTerminal(int(file.Fd())) {
		return file
	}
	return nil
}
