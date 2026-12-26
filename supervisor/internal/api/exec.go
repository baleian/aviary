package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/sandbox"
)

// A person runs commands in a session's sandbox, as its agent's user, over a
// WebSocket that speaks Kubernetes' exec protocol, which the Supervisor
// passes on to the sandbox's runner: a terminal, or a command such as the tar
// that copies files out. A command reaches out only through a proxy in the
// runner, and the Supervisor logs the runner's record of each request
// instead of passing it on.

const (
	// execReadLimit is the most bytes of a message of the WebSocket.
	execReadLimit = 1 << 20
	// execPing is how often both ends of the WebSocket are pinged, so that
	// what lies between does not close the connection for being idle.
	execPing = 30 * time.Second
	// execStatus is the channel of the message that tells how the command
	// ended.
	execStatus = 3
	// execRecords is the channel on which the runner tells the record of each
	// request that the command made through the proxy of its network.
	execRecords = 5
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
		"the session's sandbox is busy, retry later")
)

// exec runs a command in the session's sandbox, as the query's command, tty
// and stdin ask, over the WebSocket that the request opens. Who may send the
// session a message may run commands in it.
func (a *api) exec(w http.ResponseWriter, r *http.Request) error {
	session, err := a.ownedSession(r, memberRole)
	if err != nil {
		return err
	}
	if !offers(r, sandbox.ExecProtocol) {
		return errNotExec
	}
	ctx := r.Context()
	origin, _, err := a.store.SandboxOrigin(ctx, session.ID)
	if err != nil {
		return err
	}
	// The sandbox may have to wake up first.
	if err := a.stayOpen(ctx); err != nil {
		return err
	}
	workspace, err := a.driver.Workspace(ctx, session.ID, personOf(ctx))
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
	finishLookup(ctx)
	ctx = workspace.Context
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
	// Each request of the command is logged with its session, agent, space
	// and sandbox, and the person who runs the command.
	whose := []any{"session", session.ID, "agent", origin.AgentID, "space", origin.Space, "sandbox", origin.Sandbox}
	if person := callerOf(ctx).person; person != nil {
		attributes = append(attributes, "user", person.Subject, "issuer", person.Issuer)
		whose = append(whose, "user", person.Subject, "issuer", person.Issuer)
	}
	slog.InfoContext(ctx, "command opened in a sandbox", attributes...)
	running, stop := a.untilStopping(ctx)
	defer stop()
	passed := relay(running, client, runner, a.driver.Idle(), func(record []byte) { logRequest(ctx, whose, record) })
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

// execRecord is the runner's record of a request that a command made through
// the proxy of its network.
type execRecord struct {
	Method     string `json:"method"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	Path       string `json:"path"`
	Address    string `json:"address"`
	Status     int    `json:"status"`
	Sent       int64  `json:"sent"`
	Received   int64  `json:"received"`
	DurationMs int64  `json:"duration_ms"`
	Error      string `json:"error"`
}

// logRequest logs the runner's record of a request that a command made, with
// whose the command is.
func logRequest(ctx context.Context, whose []any, data []byte) {
	var record execRecord
	if err := json.Unmarshal(data, &record); err != nil {
		slog.WarnContext(ctx, "the record of a command's request is not JSON", append(slices.Clone(whose), "error", err)...)
		return
	}
	attributes := append(slices.Clone(whose), "method", record.Method, "host", record.Host, "port", record.Port)
	if record.Path != "" {
		attributes = append(attributes, "path", record.Path)
	}
	if record.Address != "" {
		attributes = append(attributes, "address", record.Address)
	}
	attributes = append(attributes, "status", record.Status, "sent", record.Sent, "received", record.Received, "duration_ms", record.DurationMs)
	if record.Error != "" {
		attributes = append(attributes, "error", record.Error)
	}
	slog.InfoContext(ctx, "request of a command in a sandbox", attributes...)
}

// relay passes the messages of the client's WebSocket to the runner's and
// back, until either closes, and then closes the other, but gives the
// runner's records of the command's requests to record. It closes both if
// no message passes for idle, unless idle is zero, and when ctx is done.
func relay(ctx context.Context, client, runner *websocket.Conn, idle time.Duration, record func([]byte)) relayed {
	var workers sync.WaitGroup
	defer workers.Wait()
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
			if from == runner && len(data) > 0 && data[0] == execRecords {
				record(data[1:])
				continue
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
	workers.Go(func() {
		pass(client, runner, &sent, func() string { return "the client closed the connection" })
	})
	workers.Go(func() {
		pass(runner, client, &received, func() string {
			if told.Load() {
				return "the command ended"
			}
			return execLost
		})
	})
	workers.Go(func() {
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
	})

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
