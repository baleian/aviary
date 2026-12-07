package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/sandbox"
)

// A person runs commands in a session's sandbox, as its agent's user, over a
// WebSocket that speaks Kubernetes' exec protocol, which the Supervisor
// passes on to the sandbox's runner: a terminal, or a command such as the tar
// that copies files out.

const (
	// execReadLimit is the most bytes of a message of the WebSocket.
	execReadLimit = 1 << 20
	// execPing is how often both ends of the WebSocket are pinged, so that
	// what lies between does not close the connection for being idle.
	execPing = 30 * time.Second
	// execStatus is the channel of the message that tells how the command
	// ended.
	execStatus = 3
	// execLost is why a command's WebSocket closes when the runner's does
	// before the command's status, as when the sandbox or the router between
	// goes away.
	execLost = "the connection to the sandbox was lost"
)

var (
	errNotExec = refusal(http.StatusBadRequest, "invalid",
		"the request must open a WebSocket that speaks "+sandbox.ExecProtocol)
	errNoSandbox = refusal(http.StatusConflict, "no_sandbox",
		"the session has no sandbox: its next message gets one")
	errNoRoom = refusal(http.StatusServiceUnavailable, "no_room",
		"no worker has room for the session's sandbox; retry later")
	errSandboxBusy = refusal(http.StatusServiceUnavailable, "sandbox_busy",
		"the session's sandbox cannot wake up now; retry later")
)

// exec runs a command in the session's sandbox, as the query's command, tty
// and stdin ask, over the WebSocket that the request opens. Who may send the
// session a message may run commands in it.
func (a *api) exec(w http.ResponseWriter, r *http.Request) error {
	session, err := a.sessionToAct(r)
	if err != nil {
		return err
	}
	if !offers(r, sandbox.ExecProtocol) {
		return errNotExec
	}
	ctx := r.Context()
	workspace, err := a.driver.Workspace(ctx, session.ID)
	switch {
	case errors.Is(err, driver.ErrNoSandbox):
		return errNoSandbox
	case errors.Is(err, sandbox.ErrNoWorker):
		return errNoRoom
	case errors.Is(err, sandbox.ErrCrashed), errors.Is(err, sandbox.ErrOperating):
		return errSandboxBusy
	case err != nil:
		return err
	}
	defer workspace.Close()
	asked := url.Values{}
	for _, name := range []string{"command", "tty", "stdin"} {
		if values, found := r.URL.Query()[name]; found {
			asked[name] = values
		}
	}
	runner, err := workspace.Exec(ctx, asked)
	if err != nil {
		return err
	}
	defer runner.CloseNow()
	runner.SetReadLimit(execReadLimit)
	client, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{sandbox.ExecProtocol}})
	if err != nil {
		// Accept has answered.
		return nil
	}
	defer client.CloseNow()
	client.SetReadLimit(execReadLimit)

	began := time.Now()
	attributes := []any{"session", session.ID, "command", asked["command"], "tty", asked.Get("tty") == "true"}
	if person := callerOf(ctx).person; person != nil {
		attributes = append(attributes, "user", person.Subject, "issuer", person.Issuer)
	}
	slog.InfoContext(ctx, "command opened in a sandbox", attributes...)
	running, stop := a.untilStopping(ctx)
	defer stop()
	passed := relay(running, client, runner, a.driver.Idle())
	attributes = append(attributes, "duration", time.Since(began), "sent", passed.sent, "received", passed.received, "ended", passed.ended)
	slog.InfoContext(ctx, "command closed in a sandbox", attributes...)
	return nil
}

// offers reports whether the request asks for a WebSocket of the protocol.
func offers(r *http.Request, protocol string) bool {
	for _, offered := range r.Header.Values("Sec-WebSocket-Protocol") {
		for name := range strings.SplitSeq(offered, ",") {
			if strings.TrimSpace(name) == protocol {
				return true
			}
		}
	}
	return false
}

// relayed is what a relay passed: the bytes that the client sent and
// received, and why the relay ended.
type relayed struct {
	sent, received int64
	ended          string
}

// relay passes the messages of the client's WebSocket to the runner's and
// back, until either closes, and then closes the other. It closes both if no
// message passes for idle, unless idle is zero, and when ctx is done.
func relay(ctx context.Context, client, runner *websocket.Conn, idle time.Duration) relayed {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var sent, received, last atomic.Int64
	last.Store(time.Now().UnixNano())
	// told is set once the runner has passed on the command's status.
	var told atomic.Bool
	// A side's error ends the relay: the end of the command, the loss of the
	// runner's WebSocket, or the client going away.
	ended := make(chan string, 3)
	pass := func(from, to *websocket.Conn, count *atomic.Int64, gone func() string) {
		for {
			kind, data, err := from.Read(ctx)
			if err != nil {
				ended <- gone()
				return
			}
			last.Store(time.Now().UnixNano())
			count.Add(int64(len(data)))
			if from == runner && len(data) > 0 && data[0] == execStatus {
				told.Store(true)
			}
			if err := to.Write(ctx, kind, data); err != nil {
				ended <- gone()
				return
			}
		}
	}
	go pass(client, runner, &sent, func() string { return "the client closed the connection" })
	go pass(runner, client, &received, func() string {
		if told.Load() {
			return "the command ended"
		}
		return execLost
	})
	go func() {
		pinged := time.NewTicker(execPing)
		defer pinged.Stop()
		for {
			select {
			case <-pinged.C:
				if !answers(ctx, client) {
					ended <- "the client did not answer a ping"
					return
				}
				if !answers(ctx, runner) {
					ended <- execLost
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()

	look := time.NewTicker(time.Second)
	defer look.Stop()
	for {
		select {
		case why := <-ended:
			// The command's end reaches the client as it reached the
			// Supervisor, and the loss of the runner's WebSocket with why;
			// the client's going away hangs the command up.
			if why == execLost {
				client.Close(websocket.StatusGoingAway, why)
			} else {
				client.Close(websocket.StatusNormalClosure, "")
			}
			runner.Close(websocket.StatusNormalClosure, "")
			return relayed{sent.Load(), received.Load(), why}
		case <-look.C:
			if quiet := time.Since(time.Unix(0, last.Load())); idle > 0 && quiet >= idle {
				why := "no input or output for " + idle.String()
				client.Close(websocket.StatusNormalClosure, why)
				runner.Close(websocket.StatusNormalClosure, "")
				return relayed{sent.Load(), received.Load(), why}
			}
		case <-ctx.Done():
			why := "the Supervisor is stopping"
			client.Close(websocket.StatusGoingAway, why)
			runner.Close(websocket.StatusGoingAway, "")
			return relayed{sent.Load(), received.Load(), why}
		}
	}
}

// answers reports whether the other end of conn answers a ping in time.
func answers(ctx context.Context, conn *websocket.Conn) bool {
	answered, done := context.WithTimeout(ctx, execPing)
	defer done()
	return conn.Ping(answered) == nil
}
