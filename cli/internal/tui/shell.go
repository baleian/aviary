package tui

import (
	"context"
	"io"
	"net/url"
	"os"

	"aviary/cli/internal/client"
	"aviary/cli/internal/shell"
)

// sandboxShell is a shell in a session's sandbox, which runs in the terminal
// in place of the UI until it ends.
type sandboxShell struct {
	ctx     context.Context
	api     *client.Client
	session string
	in      io.Reader
	out     io.Writer
	errs    io.Writer
}

func (c *sandboxShell) SetStdin(in io.Reader)    { c.in = in }
func (c *sandboxShell) SetStdout(out io.Writer)  { c.out = out }
func (c *sandboxShell) SetStderr(errs io.Writer) { c.errs = errs }

func (c *sandboxShell) Run() error {
	in, isFile := c.in.(*os.File)
	if !isFile {
		in = os.Stdin
	}
	out, isFile := c.out.(*os.File)
	if !isFile {
		out = os.Stdout
	}
	conn, err := c.api.Exec(c.ctx, c.session, url.Values{"tty": {"true"}, "stdin": {"true"}})
	if err != nil {
		return err
	}
	sizes, restore, err := shell.Terminal(in, out)
	if err != nil {
		conn.CloseNow()
		return err
	}
	defer restore()
	_, err = shell.Run(c.ctx, conn, in, out, c.errs, sizes)
	return err
}
