package shell

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

const protocol = "v5.channel.k8s.io"

// command opens the WebSocket of a command that runs as do does, at the
// other end.
func command(t *testing.T, do func(ctx context.Context, conn *websocket.Conn)) *websocket.Conn {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{protocol}})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		do(r.Context(), conn)
		conn.Close(websocket.StatusNormalClosure, "")
	}))
	t.Cleanup(server.Close)
	conn, _, err := websocket.Dial(context.Background(), server.URL, &websocket.DialOptions{Subprotocols: []string{protocol}})
	if err != nil {
		t.Fatal(err)
	}
	return conn
}

// send sends data on the channel.
func send(ctx context.Context, conn *websocket.Conn, channel byte, data string) {
	_ = conn.Write(ctx, websocket.MessageBinary, append([]byte{channel}, data...))
}

// run runs the command with the input, and returns its exit code, output and
// error output.
func run(t *testing.T, conn *websocket.Conn, in io.Reader, sizes <-chan Size) (int, string, string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out, errs strings.Builder
	code, err := Run(ctx, conn, in, &out, &errs, sizes)
	return code, out.String(), errs.String(), err
}

// A command gets the input until it ends, and each size of the terminal; its
// outputs and exit code come back.
func TestACommandRuns(t *testing.T) {
	file := filepath.Join(t.TempDir(), "input")
	if err := os.WriteFile(file, []byte("typed"), 0o600); err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	sizes := make(chan Size, 1)
	sizes <- Size{Width: 80, Height: 24}
	var got, size string
	conn := command(t, func(ctx context.Context, conn *websocket.Conn) {
		for closed := false; !closed || size == ""; {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			switch data[0] {
			case input:
				got += string(data[1:])
			case resize:
				size = string(data[1:])
			case closing:
				closed = data[1] == input
			}
		}
		send(ctx, conn, output, "out")
		send(ctx, conn, errorOutput, "err")
		send(ctx, conn, status, `{"metadata": {}, "status": "Failure", "message": "command terminated with non-zero exit code: 3",`+
			` "reason": "NonZeroExitCode", "details": {"causes": [{"reason": "ExitCode", "message": "3"}]}}`)
	})
	code, out, errs, err := run(t, conn, in, sizes)
	if code != 3 || out != "out" || errs != "err" || err != nil {
		t.Errorf("Run = %d, %q, %q, %v; want 3, out, err", code, out, errs, err)
	}
	if got != "typed" || size != `{"Width":80,"Height":24}` {
		t.Errorf("the command got the input %q and the size %s", got, size)
	}
}

// A command that does not start, and one whose WebSocket closes before it
// ends, say why.
func TestACommandFails(t *testing.T) {
	conn := command(t, func(ctx context.Context, conn *websocket.Conn) {
		send(ctx, conn, status, `{"metadata": {}, "status": "Failure", "reason": "InternalError", "message": "start nonesuch: No such file or directory"}`)
	})
	if _, _, _, err := run(t, conn, strings.NewReader(""), nil); err == nil || err.Error() != "start nonesuch: No such file or directory" {
		t.Errorf("a command that did not start: %v", err)
	}
	conn = command(t, func(ctx context.Context, conn *websocket.Conn) {
		conn.Close(websocket.StatusNormalClosure, "no input or output for 5m30s")
	})
	if _, _, _, err := run(t, conn, strings.NewReader(""), nil); err == nil || err.Error() != "no input or output for 5m30s" {
		t.Errorf("a command that was closed: %v", err)
	}
}

// A read of the input that waits ends with the command, and leaves what the
// input gets next to what reads it after.
func TestTheInputIsLeftWhenTheCommandEnds(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("only the console's reads are cancelled on Windows")
	}
	in, typed, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	defer typed.Close()
	conn := command(t, func(ctx context.Context, conn *websocket.Conn) {
		send(ctx, conn, status, `{"metadata": {}, "status": "Success"}`)
	})
	if code, _, _, err := run(t, conn, in, nil); code != 0 || err != nil {
		t.Fatalf("Run = %d, %v", code, err)
	}
	if _, err := typed.Write([]byte("next")); err != nil {
		t.Fatal(err)
	}
	next := make([]byte, 4)
	if _, err := io.ReadFull(in, next); err != nil || string(next) != "next" {
		t.Errorf("read %q, %v after the command; want next", next, err)
	}
}
