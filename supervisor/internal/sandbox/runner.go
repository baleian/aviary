package sandbox

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
)

const (
	// eventLimit is the most bytes of an event. Clients get each event of a
	// turn in a line of a stream, and may not read a much longer one.
	eventLimit = 8 << 20
	// told is the timeout of requests that the runner answers at once.
	told = 30 * time.Second
)

// Refusal is an error response from a runner.
type Refusal struct {
	Who, Asked string
	Status     int
	Said       string
}

func (r *Refusal) Error() string {
	return fmt.Sprintf("%s returned %d %s for %s: %s", r.Who, r.Status, http.StatusText(r.Status), r.Asked, r.Said)
}

// Is reports a 404 response as ErrNotFound.
func (r *Refusal) Is(target error) bool {
	return target == ErrNotFound && r.Status == http.StatusNotFound
}

// ErrBusy means the requested start conflicts with the runner's current turn.
var ErrBusy = errors.New("runner refused a conflicting start")

// ErrEventTooLarge is returned by Events for an event that is larger than an
// event may be. Reading the events again returns it again.
var ErrEventTooLarge = errors.New("the runner sent an event larger than 8 MiB")

// Runner is a client of the runner in a sandbox. Its responses come from the
// sandbox, which the agent controls, so they are not trusted.
type Runner struct {
	address string
	// target names the sandbox to the router at address, which forwards each
	// request to it. It is empty when address is the runner itself.
	target string
	http   *http.Client
	// quiet is how long an event stream may stay silent before it is
	// abandoned.
	quiet time.Duration
}

// stream is the HTTP client of the Runners that RunnerAt returns. It has no
// timeout, since an event stream lasts as long as its turn.
var stream = &http.Client{}

// RunnerAt returns a client of the runner at address.
func RunnerAt(address string) *Runner {
	return &Runner{address: address, http: stream, quiet: time.Minute}
}

// Turn is a turn as the runner receives it. The runner starts a new harness
// for a turn whose instructions, environment or MCP servers differ from those
// that the running harness started with.
type Turn struct {
	// Prompt is the user's message as the harness is given it: ACP content
	// blocks, in order.
	Prompt []json.RawMessage `json:"prompt"`
	// Instructions are given to the agent before every turn.
	Instructions string `json:"instructions"`
	// Environment holds environment variables of the harness, such as the
	// agent's model.
	Environment map[string]string `json:"environment"`
	// McpServers are the MCP servers that the harness can use in the turn.
	McpServers []McpServer `json:"mcp_servers,omitempty"`
	// BatchMilliseconds is how long the runner gathers what the agent says
	// or thinks before it reports it as one event. With zero, it reports
	// each piece that the harness sends.
	BatchMilliseconds int64 `json:"batch_milliseconds,omitempty"`
	// ResourcesMilliseconds is how often the runner reports how much of the
	// sandbox's CPU and memory is in use while the turn runs. With zero, it
	// reports none.
	ResourcesMilliseconds int64 `json:"resources_milliseconds,omitempty"`
	// Surfaces gives the harness the runner's MCP server, whose tool draws
	// surfaces in the conversation, and the skill that teaches it to draw.
	Surfaces bool `json:"surfaces,omitempty"`
	// Action is the action of a button on a surface of an earlier turn, if
	// the turn's message reports one, which the agent is told after the
	// message's text.
	Action *Action `json:"action,omitempty"`
}

// Action is the action of a button on a surface: its name, with its context.
type Action struct {
	Surface string         `json:"surface"`
	Name    string         `json:"name"`
	Context map[string]any `json:"context,omitempty"`
}

// McpServer is an MCP server as a harness reaches or runs it.
type McpServer struct {
	// ID identifies the server in the turn's events.
	ID uuid.UUID `json:"id"`
	// Name names the server, and its tools, to the harness.
	Name string `json:"name"`
	// Transport is "http" for a server at URL, over Streamable HTTP, or
	// "stdio" for one that the harness runs as Command.
	Transport string `json:"transport"`
	URL       string `json:"url,omitempty"`
	// Headers go with every request to the server. Each has a placeholder
	// for its value, which the egress gateway replaces.
	Headers []McpHeader `json:"headers,omitempty"`
	// Command, Args and Env are the command, its arguments and its
	// environment variables.
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// McpHeader is a header of the requests to an MCP server.
type McpHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Event is an event of a turn as reported by the runner.
type Event struct {
	// Seq numbers the events of a turn from 1.
	Seq  uint64
	Name string
	// Data is valid JSON.
	Data json.RawMessage
}

// Start can be retried with the same input. A conflict leaves the current
// turn alone.
func (r *Runner) Start(ctx context.Context, turn uuid.UUID, start Turn) error {
	err := r.tell(ctx, http.MethodPut, "/turns/"+turn.String(), start)
	var refusal *Refusal
	if errors.As(err, &refusal) && refusal.Status == http.StatusConflict {
		return fmt.Errorf("%w: %w", ErrBusy, err)
	}
	return err
}

// Cancel asks the runner to stop the turn. It returns ErrNotFound if the
// runner does not have the turn.
func (r *Runner) Cancel(ctx context.Context, turn uuid.UUID) error {
	return r.tell(ctx, http.MethodPost, "/turns/"+turn.String()+"/cancel", nil)
}

// Answer sends the runner the option that a person chose for one of the
// turn's approval requests. It returns ErrNotFound if the runner does not
// have the turn.
func (r *Runner) Answer(ctx context.Context, turn uuid.UUID, request, option string) error {
	path := "/turns/" + turn.String() + "/approvals/" + url.PathEscape(request)
	return r.tell(ctx, http.MethodPut, path, map[string]string{"option_id": option})
}

// AnswerSurface gives the call of show that waits on request a person's
// answer on its surface, as the call returns it.
func (r *Runner) AnswerSurface(ctx context.Context, turn uuid.UUID, request string, reply json.RawMessage) error {
	path := "/turns/" + turn.String() + "/surfaces/" + url.PathEscape(request)
	return r.tell(ctx, http.MethodPut, path, reply)
}

// ErrNoRoom is returned by PutFile when the sandbox has no room for the file.
var ErrNoRoom = errors.New("the sandbox has no room for the file")

// PutFile has the runner write a file of a message, of size bytes, at the
// path below the home's files, in place of a file there, and returns the
// file's URI in the sandbox. The path is relative, with slashes between its
// elements. It returns ErrNoRoom if the sandbox has no room for the file.
func (r *Runner) PutFile(ctx context.Context, path string, file io.Reader, size int64) (string, error) {
	elements := strings.Split(path, "/")
	for i, element := range elements {
		elements[i] = url.PathEscape(element)
	}
	asked := "/files/" + strings.Join(elements, "/")
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, r.address+asked, file)
	if err != nil {
		return "", err
	}
	r.name(request)
	request.ContentLength = size
	answer, err := r.http.Do(request)
	if err != nil {
		return "", fmt.Errorf("runner: %w", err)
	}
	defer answer.Body.Close()
	switch {
	case answer.StatusCode == http.StatusInsufficientStorage:
		return "", ErrNoRoom
	case answer.StatusCode < 200 || answer.StatusCode > 299:
		return "", refused(answer, http.MethodPut+" "+asked)
	}
	var written struct {
		URI string `json:"uri"`
	}
	if err := json.NewDecoder(answer.Body).Decode(&written); err != nil || written.URI == "" {
		return "", fmt.Errorf("runner: %s answered without the file's URI", asked)
	}
	return written.URI, nil
}

// ExecProtocol is the protocol of the WebSocket of a command in a sandbox:
// Kubernetes' exec protocol.
const ExecProtocol = "v5.channel.k8s.io"

// Exec starts a command in the runner's sandbox, as the query of the runner's
// exec request names it, and returns the WebSocket over which it runs. The
// caller closes it.
func (r *Runner) Exec(ctx context.Context, query url.Values) (*websocket.Conn, error) {
	header := http.Header{}
	if r.target != "" {
		header.Set("ate-target-actor", r.target)
	}
	conn, _, err := websocket.Dial(ctx, r.address+"/exec?"+query.Encode(), &websocket.DialOptions{
		HTTPClient: r.http, HTTPHeader: header, Subprotocols: []string{ExecProtocol},
	})
	if err != nil {
		return nil, fmt.Errorf("runner: exec: %w", err)
	}
	if conn.Subprotocol() != ExecProtocol {
		conn.CloseNow()
		return nil, fmt.Errorf("runner: exec: the runner does not speak %s", ExecProtocol)
	}
	return conn, nil
}

// Events calls each for the events of the turn after the one numbered after,
// in order, until the stream ends or breaks or each returns an error. The
// runner ends the stream once the turn has ended. To resume, call Events
// again with the number of the last event received. It returns ErrNotFound
// if the runner does not have the turn.
func (r *Runner) Events(ctx context.Context, turn uuid.UUID, after uint64, each func(Event) error) error {
	return r.readEvents(ctx, after, each, func(ctx context.Context) (*http.Response, error) {
		path := "/turns/" + turn.String() + "/events"
		request, err := r.request(ctx, http.MethodGet, path, nil)
		if err != nil {
			return nil, err
		}
		request.Header.Set("Accept", "text/event-stream")
		if after > 0 {
			request.Header.Set("Last-Event-ID", strconv.FormatUint(after, 10))
		}
		answer, err := r.http.Do(request)
		if err != nil {
			return nil, r.cut(ctx, err)
		}
		if answer.StatusCode != http.StatusOK {
			defer answer.Body.Close()
			return nil, refused(answer, http.MethodGet+" "+path)
		}
		return answer, nil
	})
}

func (r *Runner) readEvents(ctx context.Context, after uint64, each func(Event) error, open func(context.Context) (*http.Response, error)) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	// The runner sends keepalives on an idle stream, so silence means that
	// it is gone.
	silence := time.AfterFunc(r.quiet, func() { cancel(errSilent) })
	defer silence.Stop()

	answer, err := open(ctx)
	if err != nil {
		return err
	}
	defer answer.Body.Close()
	lines := bufio.NewScanner(answer.Body)
	lines.Buffer(nil, eventLimit)
	var event Event
	for lines.Scan() {
		silence.Reset(r.quiet)
		line := lines.Bytes()
		if len(line) == 0 {
			// A blank line ends an event. Blocks without an event name, such
			// as comments, are skipped.
			whole := event
			event = Event{}
			if whole.Name == "" {
				continue
			}
			if whole.Seq != after+1 || whole.Seq == 0 || whole.Seq > math.MaxInt64 || !json.Valid(whole.Data) {
				return fmt.Errorf("invalid runner event after event %d", after)
			}
			if err := each(whole); err != nil {
				return err
			}
			after = whole.Seq
			continue
		}
		field, value, _ := bytes.Cut(line, []byte(":"))
		value = bytes.TrimPrefix(value, []byte(" "))
		switch string(field) {
		case "id":
			event.Seq, _ = strconv.ParseUint(string(value), 10, 64)
		case "event":
			event.Name = string(value)
		case "data":
			if len(event.Data)+len(value)+1 > eventLimit {
				return ErrEventTooLarge
			}
			if event.Data != nil {
				event.Data = append(event.Data, '\n')
			}
			event.Data = append(event.Data, value...)
		}
	}
	if err := lines.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return ErrEventTooLarge
		}
		return r.cut(ctx, err)
	}
	return nil
}

// errSilent is the cause of abandoning an event stream that stayed silent
// for longer than quiet.
var errSilent = errors.New("runner sent nothing")

// cut returns the error that ended an event stream, reporting silence as
// errSilent.
func (r *Runner) cut(ctx context.Context, err error) error {
	if context.Cause(ctx) == errSilent {
		return fmt.Errorf("%w for %s", errSilent, r.quiet)
	}
	return fmt.Errorf("runner: %w", err)
}

// tell sends a request that the runner answers at once, and returns an error
// unless the response is a success.
func (r *Runner) tell(ctx context.Context, method, path string, body any) error {
	ctx, cancel := context.WithTimeout(ctx, told)
	defer cancel()
	request, err := r.request(ctx, method, path, body)
	if err != nil {
		return err
	}
	answer, err := r.http.Do(request)
	if err != nil {
		return fmt.Errorf("runner: %w", err)
	}
	defer answer.Body.Close()
	if answer.StatusCode < 200 || answer.StatusCode > 299 {
		return refused(answer, method+" "+path)
	}
	return nil
}

func (r *Runner) request(ctx context.Context, method, path string, body any) (*http.Request, error) {
	var sent io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		sent = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, r.address+path, sent)
	if err != nil {
		return nil, err
	}
	r.name(request)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	return request, nil
}

// name names the runner's sandbox in the request, for the router.
func (r *Runner) name(request *http.Request) {
	if r.target != "" {
		request.Header.Set("ate-target-actor", r.target)
	}
}

// refused returns the Refusal for an error response.
func refused(answer *http.Response, asked string) error {
	said, _ := io.ReadAll(io.LimitReader(answer.Body, 4<<10))
	return &Refusal{Who: "runner", Asked: asked, Status: answer.StatusCode, Said: strings.TrimSpace(string(said))}
}
