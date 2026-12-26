// Package runnertest provides fake runners that serve the runner's HTTP API,
// with turns that the test drives.
package runnertest

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"

	v1 "aviary/api/v1"
)

// patience is how long the wait helpers wait before they fail the test.
const patience = 5 * time.Second

// Runners is a set of fake runners. It records the turns given to them.
type Runners struct {
	SessionControl func(http.ResponseWriter, *http.Request, string, json.RawMessage)
	closed         chan struct{}

	mu sync.Mutex
	// given holds the turns in the order in which they were given, and taken
	// counts those that Turn has returned.
	activations int
	given       []*Turn
	taken       int
	// files holds the files written into the sandboxes, by sandbox and path.
	files map[string][]byte
	// homes holds the workspaces of the sandboxes, by sandbox.
	homes map[string]*home
}

// New returns an empty set of runners. Open event streams end when the test
// ends.
func New(t testing.TB) *Runners {
	rs := &Runners{closed: make(chan struct{})}
	t.Cleanup(func() { close(rs.closed) })
	return rs
}

// File returns the file written at the path below the home's files of the
// named sandbox, if one is.
func (rs *Runners) File(sandbox, path string) ([]byte, bool) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	file, found := rs.files[sandbox+"/"+path]
	return file, found
}

// Runner returns a new runner for the named sandbox.
func (rs *Runners) Runner(sandbox string) *Runner {
	return &Runner{runners: rs, sandbox: sandbox}
}

// Turn waits for the next turn given to any of the runners and returns it.
func (rs *Runners) Turn(t testing.TB) *Turn {
	t.Helper()
	for end := time.Now().Add(patience); ; time.Sleep(5 * time.Millisecond) {
		rs.mu.Lock()
		if rs.taken < len(rs.given) {
			rs.taken++
			turn := rs.given[rs.taken-1]
			rs.mu.Unlock()
			return turn
		}
		rs.mu.Unlock()
		if time.Now().After(end) {
			t.Fatal("timed out waiting for a turn")
		}
	}
}

// TurnWith waits until a runner is given the turn with the ID and returns
// it.
func (rs *Runners) TurnWith(t testing.TB, id string) *Turn {
	t.Helper()
	for end := time.Now().Add(patience); ; time.Sleep(5 * time.Millisecond) {
		rs.mu.Lock()
		for _, turn := range rs.given {
			if turn.ID == id {
				rs.mu.Unlock()
				return turn
			}
		}
		rs.mu.Unlock()
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for turn %s", id)
		}
	}
}

// Given returns the IDs of the turns given to the runners, in order.
func (rs *Runners) Given() []string {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	ids := []string{}
	for _, turn := range rs.given {
		ids = append(ids, turn.ID)
	}
	return ids
}

// Runner is a fake runner, an http.Handler that serves the runner's API.
type Runner struct {
	runners *Runners
	sandbox string
	mu      sync.Mutex
	// turn is the last turn given to the runner.
	turn    *Turn
	control control
}

// Gone cuts off the event streams of the runner's turn, as when its sandbox
// goes to sleep or is lost.
func (rn *Runner) Gone() {
	rn.mu.Lock()
	turn := rn.turn
	rn.mu.Unlock()
	if turn != nil {
		turn.Cut()
	}
}

// Turn is a turn given to a fake runner, which the test drives.
type Turn struct {
	SessionEvents bool `json:"session_events"`
	// Fresh reports whether the turn needs a new harness.
	Fresh bool `json:"-"`
	// Sandbox is the name of the runner's sandbox.
	Sandbox string `json:"-"`
	ID      string `json:"-"`
	// The request that started the turn.
	Prompt       []json.RawMessage `json:"prompt"`
	Instructions string            `json:"instructions"`
	// Text is the text of the prompt's text blocks, with a blank line
	// between them.
	Text        string                        `json:"-"`
	Environment map[string]string             `json:"environment"`
	McpServers  []McpServer                   `json:"mcp_servers"`
	OutputLimit struct{ Events, Bytes int64 } `json:"output_limit"`
	// BatchMilliseconds is how long the runner is to gather text.
	BatchMilliseconds int64 `json:"batch_milliseconds"`
	// SampleMilliseconds is how often the runner is to report the resources
	// of its sandbox that are in use, and to count time without progress.
	SampleMilliseconds int64 `json:"sample_milliseconds"`
	// Surfaces reports whether the agent draws surfaces in the turn.
	Surfaces bool `json:"surfaces"`
	// Action is the action of a button on a surface that the turn's message
	// reports, if it reports one.
	Action json.RawMessage `json:"action"`

	closed chan struct{}

	fingerprint [sha256.Size]byte
	mu          sync.Mutex
	events      []event
	// The runner has only the events after those confirmed, and the digest of
	// these.
	confirmed int
	digest    [sha256.Size]byte
	ended     bool
	waiting   []string
	// progressed is when the harness last told of work or was answered.
	progressed time.Time
	// stops counts the cancellations, answers holds the request and the
	// option of each answer, and replies the request and the body of each
	// answer on a surface. seenStops, seenAnswers and seenReplies count those
	// that the test has waited for. left tells whether a cancellation said
	// that the turn's record had ended before.
	stops, seenStops int
	left             bool
	answers          [][2]string
	seenAnswers      int
	replies          []reply
	seenReplies      int
	// cuts counts the times the event streams were cut off.
	cuts int
	// changed is closed when there is more to read.
	changed chan struct{}
}

// McpServer is an MCP server of a turn.
type McpServer struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Transport string            `json:"transport"`
	URL       string            `json:"url"`
	Headers   []McpHeader       `json:"headers"`
	Command   string            `json:"command"`
	Args      []string          `json:"args"`
	Env       map[string]string `json:"env"`
}

// McpHeader is a header of the requests to an MCP server.
type McpHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type event struct {
	name string
	data []byte
}

// reply is an answer on the surface on which a call waits.
type reply struct {
	request string
	body    json.RawMessage
}

func (rn *Runner) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /control", rn.command)
	mux.HandleFunc("PUT /files/{path...}", func(w http.ResponseWriter, r *http.Request) {
		file, err := io.ReadAll(r.Body)
		if err != nil || int64(len(file)) != r.ContentLength {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		rn.runners.mu.Lock()
		if rn.runners.files == nil {
			rn.runners.files = map[string][]byte{}
		}
		rn.runners.files[rn.sandbox+"/"+r.PathValue("path")] = file
		rn.runners.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]string{"uri": "file:///home/.attachments/" + r.PathValue("path")})
	})
	rn.workspace(mux)
	mux.HandleFunc("GET /exec", exec)
	mux.ServeHTTP(w, r)
}

// exec runs a pretend command over a WebSocket of Kubernetes' exec protocol:
// "echo" says its arguments, "cat" says its input back until the input
// closes, "fetch" tells the record of a request, as the proxy of a command's
// network does, and says that it fetched, "drop" drops the connection
// without a word, as a sandbox that goes away does, and any other command
// fails to start.
func exec(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"v5.channel.k8s.io"}})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx := r.Context()
	send := func(channel byte, data []byte) {
		_ = conn.Write(ctx, websocket.MessageBinary, append([]byte{channel}, data...))
	}
	end := func(status string) {
		send(3, []byte(`{"metadata": {}, "status": "`+status+`"}`))
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}
	command := r.URL.Query()["command"]
	switch {
	case len(command) > 0 && command[0] == "echo":
		send(1, []byte(strings.Join(command[1:], " ")+"\n"))
		end("Success")
	case len(command) > 0 && command[0] == "cat":
		for {
			_, data, err := conn.Read(ctx)
			switch {
			case err != nil:
				return
			case len(data) > 1 && data[0] == 0:
				send(1, data[1:])
			case len(data) == 2 && data[0] == 255 && data[1] == 0:
				end("Success")
				return
			}
		}
	case len(command) > 0 && command[0] == "fetch":
		send(5, []byte(`{"method": "GET", "host": "example.com", "port": 80, "path": "/", "status": 200, "sent": 40, "received": 120, "duration_ms": 3}`))
		send(1, []byte("fetched\n"))
		end("Success")
	case len(command) > 0 && command[0] == "drop":
	default:
		end("Failure")
	}
}

func (rn *Runner) input(id string, body []byte) *Turn {
	turn := &Turn{
		Sandbox: rn.sandbox,
		ID:      id,
		closed:  rn.runners.closed,
		changed: make(chan struct{}),
	}
	if json.Unmarshal(body, turn) != nil || len(turn.Prompt) == 0 {
		return nil
	}
	turn.fingerprint = sha256.Sum256(body)
	var texts []string
	for _, block := range turn.Prompt {
		var text struct{ Type, Text string }
		if json.Unmarshal(block, &text) == nil && text.Type == "text" {
			texts = append(texts, text.Text)
		}
	}
	turn.Text = strings.Join(texts, "\n\n")
	return turn
}

func (turn *Turn) stream(w http.ResponseWriter, r *http.Request, after int) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	turn.mu.Lock()
	cuts := turn.cuts
	turn.mu.Unlock()
	for {
		turn.mu.Lock()
		events := turn.events[min(after, len(turn.events)):]
		ended, changed, cut := turn.ended, turn.changed, turn.cuts != cuts
		turn.mu.Unlock()
		if cut {
			// Abort the response, as a lost sandbox would.
			panic(http.ErrAbortHandler)
		}
		for _, event := range events {
			after++
			fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", after, event.name, event.data)
		}
		w.(http.Flusher).Flush()
		if ended {
			return
		}
		select {
		case <-changed:
		case <-r.Context().Done():
			return
		case <-turn.closed:
			return
		}
	}
}

func (t *Turn) over() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.ended
}

// change wakes the event streams of the turn. t.mu must be held.
func (t *Turn) change() {
	close(t.changed)
	t.changed = make(chan struct{})
}

// Tell adds an event to the turn. A finished or failed event ends the turn,
// and later events are dropped.
func (t *Turn) Tell(name string, data any) {
	encoded, err := json.Marshal(data)
	if err != nil {
		panic(err)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ended {
		return
	}
	t.events = append(t.events, event{name, encoded})
	switch name {
	case "resources.update", "context.update", "session.update":
	default:
		t.progressed = time.Now()
	}
	switch name {
	case "approval.requested", "approval.resolved", "surface.waiting", "surface.answered", "surface.cancelled":
		var q struct{ ID, Request string }
		if json.Unmarshal(encoded, &q) == nil {
			id := q.ID
			if strings.HasPrefix(name, "surface.") {
				id = q.Request
			}
			if name == "approval.requested" || name == "surface.waiting" {
				t.waiting = append(t.waiting, id)
			} else if i := slices.Index(t.waiting, id); i >= 0 {
				t.waiting = slices.Delete(t.waiting, i, i+1)
			}
		}
	}
	t.ended = name == "finished" || name == "failed"
	t.change()
}

// Progress has the runner hear of work that it does not tell of yet, as when a
// command prints.
func (t *Turn) Progress() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.progressed = time.Now()
}

// Body tells the pieces of a long value, as the runner does ahead of the event
// that names it, and returns how that event names it at the place.
func (t *Turn) Body(at, value string) v1.Body {
	t.mu.Lock()
	id := strconv.Itoa(len(t.events) + 1)
	t.mu.Unlock()
	for start := 0; start < len(value); {
		end := min(start+256<<10, len(value))
		for end < len(value) && !utf8.RuneStart(value[end]) {
			end--
		}
		t.Tell("body", map[string]any{"body": id, "start": start, "text": value[start:end]})
		start = end
	}
	return v1.Body{At: at, ID: id, End: int64(len(value))}
}

// kill ends a turn whose harness did not stop in the time that it was given,
// as the runner does.
func (t *Turn) kill() {
	t.Tell("failed", map[string]string{"reason": "harness_error", "message": "The harness did not stop in time, so it was ended."})
}

// Cut breaks the open event streams of the turn.
func (t *Turn) Cut() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.cuts++
	t.change()
}

// Confirmed returns how many events of the turn the runner has dropped.
func (t *Turn) Confirmed() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.confirmed
}

// Left reports whether the runner was told to stop the turn after its record
// had ended.
func (t *Turn) Left() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.left
}

// Stopped waits for the next cancellation of the turn.
func (t *Turn) Stopped(tb testing.TB) {
	tb.Helper()
	for end := time.Now().Add(patience); ; time.Sleep(5 * time.Millisecond) {
		t.mu.Lock()
		if t.seenStops < t.stops {
			t.seenStops++
			t.mu.Unlock()
			return
		}
		t.mu.Unlock()
		if time.Now().After(end) {
			tb.Fatalf("turn %s was not cancelled", t.ID)
		}
	}
}

// AnswerCount counts both approval and surface commands, including retries.
func (t *Turn) AnswerCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.answers) + len(t.replies)
}

// Answered waits for the next answer to an approval request of the turn, and
// returns the request and the chosen option.
func (t *Turn) Answered(tb testing.TB) (request, option string) {
	tb.Helper()
	for end := time.Now().Add(patience); ; time.Sleep(5 * time.Millisecond) {
		t.mu.Lock()
		if t.seenAnswers < len(t.answers) {
			t.seenAnswers++
			answer := t.answers[t.seenAnswers-1]
			t.mu.Unlock()
			return answer[0], answer[1]
		}
		t.mu.Unlock()
		if time.Now().After(end) {
			tb.Fatalf("no approval request of turn %s was answered", t.ID)
		}
	}
}

// Replied waits for the next answer on a surface on which a call of the turn
// waits, and returns the request and the answer as the call returns it.
func (t *Turn) Replied(tb testing.TB) (request string, answer json.RawMessage) {
	tb.Helper()
	for end := time.Now().Add(patience); ; time.Sleep(5 * time.Millisecond) {
		t.mu.Lock()
		if t.seenReplies < len(t.replies) {
			t.seenReplies++
			replied := t.replies[t.seenReplies-1]
			t.mu.Unlock()
			return replied.request, replied.body
		}
		t.mu.Unlock()
		if time.Now().After(end) {
			tb.Fatalf("no surface of turn %s was answered", t.ID)
		}
	}
}
