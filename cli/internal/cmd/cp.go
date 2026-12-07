package cmd

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"aviary/cli/internal/client"
	"aviary/cli/internal/shell"
)

func cpCommand(o *options) *cobra.Command {
	return &cobra.Command{
		Use:   "cp SESSION:PATH LOCAL",
		Short: "Copy a file or a folder out of a session's sandbox",
		Long: `Copy a file or a folder out of the sandbox of a session by its ID, as
cp -r does: into LOCAL if it is a folder, or else as LOCAL. A relative PATH
is in /home/workspace.

The sandbox is the agent's to write, so only files and folders are copied:
links, devices and paths that lead outside PATH are skipped, and named on
the error output.`,
		Args: cobra.ExactArgs(2),
		RunE: func(command *cobra.Command, args []string) error {
			session, from, found := strings.Cut(args[0], ":")
			if !found || session == "" || from == "" {
				return errors.New("give what to copy as SESSION:PATH")
			}
			return o.run(command, func(ctx context.Context, api *client.Client) error {
				return copyOut(ctx, api, session, from, args[1], command.ErrOrStderr())
			})
		},
	}
}

// copyOut copies the file or folder at from in the session's sandbox to to,
// with tar, and tells errs what it skips, and then what tar said.
func copyOut(ctx context.Context, api *client.Client, session, from, to string, errs io.Writer) error {
	from = path.Clean(from)
	parent, name := path.Dir(from), path.Base(from)
	if name == "." || name == ".." || name == "/" {
		parent, name = from, "."
	}
	conn, err := api.Exec(ctx, session, url.Values{"command": {"tar", "-C", parent, "-cf", "-", "--", name}})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	archive, sent := io.Pipe()
	unpacked := make(chan error, 1)
	go func() {
		err := unpack(archive, name, to, errs)
		if err == nil {
			// What follows the end of the archive is padding.
			_, err = io.Copy(io.Discard, archive)
		} else {
			cancel()
		}
		archive.CloseWithError(err)
		unpacked <- err
	}()
	var said strings.Builder
	code, err := shell.Run(ctx, conn, nil, sent, &said, nil)
	sent.CloseWithError(err)
	failed := <-unpacked
	io.WriteString(errs, said.String())
	switch {
	case code != 0:
		return fmt.Errorf("tar exited with %d in the sandbox", code)
	case failed != nil:
		return failed
	}
	return err
}

// unpack writes the file or folder that the archive holds as name to to, as
// cp -r does. It writes only files and folders inside name, and tells errs
// what else the archive holds.
func unpack(r io.Reader, name, to string, errs io.Writer) error {
	archive := tar.NewReader(r)
	root := ""
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		below, inside := within(header.Name, name)
		if !inside {
			fmt.Fprintf(errs, "Skipped %s: it is outside %s.\n", header.Name, name)
			continue
		}
		if header.Typeflag != tar.TypeDir && header.Typeflag != tar.TypeReg {
			fmt.Fprintf(errs, "Skipped %s: it is not a file or a folder.\n", header.Name)
			continue
		}
		if root == "" {
			if root, err = rootOf(name, to, header.Typeflag == tar.TypeDir || below != ""); err != nil {
				return err
			}
		}
		target := filepath.Join(root, filepath.FromSlash(below))
		if header.Typeflag == tar.TypeDir {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := write(target, archive, header.FileInfo().Mode().Perm()); err != nil {
			return err
		}
	}
}

// within returns the path below name of an entry of the archive, empty for
// name itself, and whether the entry is name or inside it.
func within(entry, name string) (string, bool) {
	entry = strings.TrimSuffix(entry, "/")
	if entry == name {
		return "", true
	}
	below, found := strings.CutPrefix(entry, name+"/")
	return below, found && filepath.IsLocal(filepath.FromSlash(below))
}

// rootOf returns where the file or folder name goes when it is copied to to:
// into to if to is a folder, or else as to.
func rootOf(name, to string, folder bool) (string, error) {
	info, err := os.Stat(to)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return to, nil
	case err != nil:
		return "", err
	case !info.IsDir() && folder:
		return "", fmt.Errorf("cannot copy the folder %s to the file %s", name, to)
	case info.IsDir() && name != ".":
		return filepath.Join(to, name), nil
	}
	return to, nil
}

// write writes what r holds to the file at target, which it makes with the
// permissions if it does not exist.
func write(target string, r io.Reader, perm fs.FileMode) error {
	file, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(file, r); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}
