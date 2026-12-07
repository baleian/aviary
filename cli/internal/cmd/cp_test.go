package cmd

import (
	"archive/tar"
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/coder/websocket"

	"aviary/cli/internal/client"
)

// archived returns a tar archive of the entries, each a header and the
// content of a file.
func archived(t *testing.T, entries ...any) []byte {
	t.Helper()
	var archive bytes.Buffer
	w := tar.NewWriter(&archive)
	for i := 0; i < len(entries); i += 2 {
		header, content := entries[i].(tar.Header), entries[i+1].(string)
		header.Size = int64(len(content))
		if header.Mode == 0 {
			header.Mode = 0o644
		}
		if err := w.WriteHeader(&header); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return archive.Bytes()
}

// read returns the content of the file, or empty if it cannot be read.
func read(path string) string {
	content, _ := os.ReadFile(path)
	return string(content)
}

// Only the files and folders inside what is copied are written, as cp -r
// writes them: into a folder that exists, or else in place of the path.
func TestUnpacking(t *testing.T) {
	dir := t.TempDir()
	folder := archived(t,
		tar.Header{Name: "out/", Typeflag: tar.TypeDir, Mode: 0o755}, "",
		tar.Header{Name: "out/a.txt", Typeflag: tar.TypeReg}, "one",
		tar.Header{Name: "out/sub/b.txt", Typeflag: tar.TypeReg, Mode: 0o755}, "two",
		tar.Header{Name: "out/link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}, "",
		tar.Header{Name: "out/hard", Typeflag: tar.TypeLink, Linkname: "out/a.txt"}, "",
		tar.Header{Name: "out/device", Typeflag: tar.TypeChar}, "",
		tar.Header{Name: "out/../escaped.txt", Typeflag: tar.TypeReg}, "three",
		tar.Header{Name: "/escaped.txt", Typeflag: tar.TypeReg}, "four",
		tar.Header{Name: "other.txt", Typeflag: tar.TypeReg}, "five",
	)
	var told strings.Builder
	if err := unpack(bytes.NewReader(folder), "out", filepath.Join(dir, "new"), &told); err != nil {
		t.Fatal(err)
	}
	if a, b := read(filepath.Join(dir, "new", "a.txt")), read(filepath.Join(dir, "new", "sub", "b.txt")); a != "one" || b != "two" {
		t.Errorf("the folder copied to a new path holds %q and %q", a, b)
	}
	if info, err := os.Stat(filepath.Join(dir, "new", "sub", "b.txt")); err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Errorf("a file that runs is copied as one that does not: %v, %v", info, err)
	}
	written, _ := filepath.Glob(filepath.Join(dir, "*"))
	inNew, _ := filepath.Glob(filepath.Join(dir, "new", "*"))
	if len(written) != 1 || len(inNew) != 2 {
		t.Errorf("wrote %v, and in the folder %v; want only the files and folders", written, inNew)
	}
	for _, skipped := range []string{"out/link", "out/hard", "out/device", "out/../escaped.txt", "/escaped.txt", "other.txt"} {
		if !strings.Contains(told.String(), "Skipped "+skipped+":") {
			t.Errorf("%s is not named as skipped in %q", skipped, told.String())
		}
	}

	if err := unpack(bytes.NewReader(folder), "out", dir, &strings.Builder{}); err != nil || read(filepath.Join(dir, "out", "a.txt")) != "one" {
		t.Errorf("the folder copied to a folder: %v, want it inside", err)
	}
	file := archived(t, tar.Header{Name: "notes.md", Typeflag: tar.TypeReg}, "notes")
	if err := unpack(bytes.NewReader(file), "notes.md", dir, &strings.Builder{}); err != nil || read(filepath.Join(dir, "notes.md")) != "notes" {
		t.Errorf("a file copied to a folder: %v, want it inside", err)
	}
	if err := unpack(bytes.NewReader(file), "notes.md", filepath.Join(dir, "renamed.md"), &strings.Builder{}); err != nil ||
		read(filepath.Join(dir, "renamed.md")) != "notes" {
		t.Errorf("a file copied to a new path: %v, want it there", err)
	}
	if err := unpack(bytes.NewReader(folder), "out", filepath.Join(dir, "notes.md"), &strings.Builder{}); err == nil {
		t.Error("a folder was copied to a file")
	}
	workspace := archived(t, tar.Header{Name: "./", Typeflag: tar.TypeDir}, "", tar.Header{Name: "./c.txt", Typeflag: tar.TypeReg}, "six")
	if err := unpack(bytes.NewReader(workspace), ".", dir, &strings.Builder{}); err != nil || read(filepath.Join(dir, "c.txt")) != "six" {
		t.Errorf("the workspace copied to a folder: %v, want what it holds there", err)
	}
}

// cp runs tar in the session's sandbox on the parent of the path, and
// unpacks what it writes; tar's failure fails cp.
func TestCopying(t *testing.T) {
	var asked []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Query()["command"]
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{client.ExecProtocol}})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		ctx := r.Context()
		if asked[len(asked)-1] == "missing" {
			conn.Write(ctx, websocket.MessageBinary, append([]byte{2}, "tar: missing: Cannot stat: No such file or directory\n"...))
			conn.Write(ctx, websocket.MessageBinary, append([]byte{3}, `{"metadata": {}, "status": "Failure", "reason": "NonZeroExitCode",`+
				` "details": {"causes": [{"reason": "ExitCode", "message": "2"}]}}`...))
		} else {
			conn.Write(ctx, websocket.MessageBinary, append([]byte{1}, archived(t, tar.Header{Name: "notes.md", Typeflag: tar.TypeReg}, "notes")...))
			conn.Write(ctx, websocket.MessageBinary, append([]byte{3}, `{"metadata": {}, "status": "Success"}`...))
		}
		conn.Close(websocket.StatusNormalClosure, "")
	}))
	defer server.Close()

	dir := t.TempDir()
	if _, err := run(t, server.URL, "cp", "s1:/home/workspace/notes.md", dir); err != nil || read(filepath.Join(dir, "notes.md")) != "notes" {
		t.Errorf("cp of a file: %v, want it copied", err)
	}
	if want := []string{"tar", "-C", "/home/workspace", "-cf", "-", "--", "notes.md"}; !reflect.DeepEqual(asked, want) {
		t.Errorf("cp ran %q, want %q", asked, want)
	}
	if _, err := run(t, server.URL, "cp", "s1:.", dir); err != nil || !reflect.DeepEqual(asked, []string{"tar", "-C", ".", "-cf", "-", "--", "."}) {
		t.Errorf("cp of the workspace ran %q, %v", asked, err)
	}
	out, err := run(t, server.URL, "cp", "s1:missing", dir)
	if err == nil || err.Error() != "tar exited with 2 in the sandbox" || !strings.Contains(out, "Cannot stat") {
		t.Errorf("cp of a path that does not exist: %q, %v", out, err)
	}
	if _, err := run(t, server.URL, "cp", "notes.md", dir); err == nil || !strings.Contains(err.Error(), "SESSION:PATH") {
		t.Errorf("cp without the session: %v", err)
	}
}
