package cmd

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/coder/websocket"

	"aviary/cli/internal/client"
)

// shell runs a command in the session's sandbox with its input and outputs,
// and exits with the command's exit code.
func TestShell(t *testing.T) {
	var asked url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/sessions/s1/exec" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"code": "not_found", "message": "no such session"}`))
			return
		}
		asked = r.URL.Query()
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{client.ExecProtocol}})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		// The command writes what it reads, and exits with 3.
		ctx := r.Context()
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			if data[0] == 255 {
				break
			}
			conn.Write(ctx, websocket.MessageBinary, append([]byte{1}, data[1:]...))
		}
		conn.Write(ctx, websocket.MessageBinary, append([]byte{3}, `{"metadata": {}, "status": "Failure", "reason": "NonZeroExitCode",`+
			` "details": {"causes": [{"reason": "ExitCode", "message": "3"}]}}`...))
		conn.Close(websocket.StatusNormalClosure, "")
	}))
	defer server.Close()

	command := root()
	var out bytes.Buffer
	command.SetIn(strings.NewReader("typed"))
	command.SetOut(&out)
	command.SetErr(&out)
	command.SetArgs([]string{"--server", server.URL, "shell", "s1", "--", "sh", "-c", "cat; exit 3"})
	var exited exitCode
	if err := command.Execute(); !errors.As(err, &exited) || exited != 3 || out.String() != "typed" {
		t.Errorf("shell -- sh = %q, %v; want typed, and the exit code 3", out.String(), err)
	}
	if !reflect.DeepEqual(asked["command"], []string{"sh", "-c", "cat; exit 3"}) || asked.Get("stdin") != "true" || asked.Get("tty") != "false" {
		t.Errorf("shell asked for %v", asked)
	}
	if _, err := run(t, server.URL, "shell", "s1", "ls"); err == nil || !strings.Contains(err.Error(), "after --") {
		t.Errorf("shell with a command before --: %v", err)
	}
	if _, err := run(t, server.URL, "shell", "s2"); err == nil || !strings.Contains(err.Error(), "no such session") {
		t.Errorf("shell in a session that does not exist: %v", err)
	}
}
