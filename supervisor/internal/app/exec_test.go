package app

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/coder/websocket"
	"github.com/google/uuid"

	"aviary/supervisor/internal/driver"
)

// execProtocol is the protocol of the WebSocket of a command.
const execProtocol = "v5.channel.k8s.io"

// opened opens a command in the session's sandbox, as the query asks.
func (s *supervisor) opened(session, query string) (*websocket.Conn, error) {
	s.t.Helper()
	conn, answer, err := websocket.Dial(context.Background(), s.api+"/v1/sessions/"+session+"/exec?"+query,
		&websocket.DialOptions{Subprotocols: []string{execProtocol}})
	if answer != nil && answer.Body != nil {
		answer.Body.Close()
	}
	return conn, err
}

// sent is what a command sent until its WebSocket closed: its output, its
// status, the channels of its other messages, and how the WebSocket closed.
type sent struct {
	output, status string
	others         []byte
	closed         websocket.CloseError
}

// read reads what the command sends until its WebSocket closes.
func read(t *testing.T, conn *websocket.Conn) sent {
	t.Helper()
	var got sent
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			if !errors.As(err, &got.closed) {
				t.Fatalf("read: %v", err)
			}
			return got
		}
		switch data[0] {
		case 1:
			got.output += string(data[1:])
		case 3:
			got.status = string(data[1:])
		default:
			got.others = append(got.others, data[0])
		}
	}
}

// writeTo writes data on the channel of the command's WebSocket.
func writeTo(t *testing.T, conn *websocket.Conn, channel byte, data string) {
	t.Helper()
	if err := conn.Write(context.Background(), websocket.MessageBinary, append([]byte{channel}, data...)); err != nil {
		t.Fatal(err)
	}
}

// sessionThatRan returns the session of a turn that has ended, which has a
// sandbox.
func (s *supervisor) sessionThatRan() string {
	s.t.Helper()
	remote := s.remote(s.agent(), a2a.TransportProtocolHTTPJSON)
	sent := tell(s.t, remote, saying("", "hello"))
	given := s.service.TurnWith(s.t, string(sent.ID))
	given.Tell("started", started)
	given.Tell("finished", finished)
	eventually(s.t, "the turn ends", func() bool {
		return task(s.t, remote, sent.ID).Status.State == a2a.TaskStateCompleted
	})
	return sent.ContextID
}

// idleSandboxes returns the sessions whose sandboxes are idle.
func (s *supervisor) idleSandboxes() map[uuid.UUID]bool {
	s.t.Helper()
	idle, err := s.store.IdleSandboxes(context.Background(), 100)
	if err != nil {
		s.t.Fatal(err)
	}
	sessions := map[uuid.UUID]bool{}
	for _, each := range idle {
		sessions[each.SessionID] = true
	}
	return sessions
}

// A person runs commands in a session's sandbox over a WebSocket, which says
// why if the sandbox's connection drops first, and which does not pass on the
// records of the command's requests. The sandbox is not idle while a command
// runs in it.
func TestRunningCommandsInASandbox(t *testing.T) {
	t.Parallel()
	s := install(t, func(config *driver.Config) { config.Idle = time.Hour }).supervisor()
	session := s.sessionThatRan()
	id := uuid.MustParse(session)

	echo, err := s.opened(session, "command=echo&command=hello&command=there")
	if err != nil {
		t.Fatal(err)
	}
	if got := read(t, echo); got.output != "hello there\n" || got.status != `{"metadata": {}, "status": "Success"}` ||
		got.closed.Code != websocket.StatusNormalClosure {
		t.Errorf("echo sent %+v", got)
	}

	cat, err := s.opened(session, "command=cat&stdin=true")
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the sandbox is used", func() bool { return !s.idleSandboxes()[id] })
	writeTo(t, cat, 0, "to do")
	writeTo(t, cat, 255, "\x00")
	if got := read(t, cat); got.output != "to do" || got.closed.Code != websocket.StatusNormalClosure {
		t.Errorf("cat sent %+v", got)
	}

	// The runner's records of the command's requests are the Supervisor's.
	fetch, err := s.opened(session, "command=fetch")
	if err != nil {
		t.Fatal(err)
	}
	if got := read(t, fetch); got.output != "fetched\n" || len(got.others) > 0 {
		t.Errorf("fetch sent %+v, want only its output and its status", got)
	}

	drop, err := s.opened(session, "command=drop")
	if err != nil {
		t.Fatal(err)
	}
	if got := read(t, drop); got.closed.Code != websocket.StatusGoingAway || got.closed.Reason != "the connection to the sandbox was lost" {
		t.Errorf("a command whose sandbox's connection dropped closed with %+v", got.closed)
	}
	eventually(t, "the sandbox is idle again", func() bool { return s.idleSandboxes()[id] })
}

// A command without input or output for as long as a sandbox may go unused
// is closed, and the sandbox that it woke up sleeps again.
func TestAQuietCommandIsClosed(t *testing.T) {
	t.Parallel()
	s := install(t, func(config *driver.Config) { config.Idle = 500 * time.Millisecond }).supervisor()
	session := s.sessionThatRan()
	ran, err := s.store.Session(context.Background(), uuid.MustParse(session))
	if err != nil {
		t.Fatal(err)
	}
	sandbox := ran.Sandbox
	eventually(t, "the sandbox sleeps", func() bool { return s.service.State(sandbox) == "Asleep" })

	cat, err := s.opened(session, "command=cat&stdin=true")
	if err != nil {
		t.Fatal(err)
	}
	if state := s.service.State(sandbox); state != "Running" {
		t.Errorf("the sandbox of an open command is %s, want it woken", state)
	}
	got := read(t, cat)
	if got.closed.Code != websocket.StatusNormalClosure || got.closed.Reason != "no input or output for 500ms" {
		t.Errorf("a quiet command closed with %+v", got.closed)
	}
	eventually(t, "the sandbox sleeps again", func() bool { return s.service.State(sandbox) == "Asleep" })
}

// A command is refused without the protocol, and in a session that has ended.
func TestRefusedCommands(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	session := s.sessionThatRan()

	refused, err := http.NewRequest("GET", s.api+"/v1/sessions/"+session+"/exec", nil)
	if err != nil {
		t.Fatal(err)
	}
	if answer, err := httpClient.Do(refused); err != nil || answer.StatusCode != http.StatusBadRequest {
		t.Errorf("a command without the protocol = %v, %v; want 400", answer, err)
	}
	if status := s.request("DELETE", "/v1/sessions/"+session, "", nil); status != http.StatusOK {
		t.Fatalf("end the session: %d", status)
	}
	if _, err := s.opened(session, "command=echo"); err == nil {
		t.Error("a command in a session that has ended was opened")
	}
	if _, err := s.opened(uuid.NewString(), "command=echo"); err == nil {
		t.Error("a command in a session that does not exist was opened")
	}
}
