package client

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"

	v1 "aviary/api/v1"
)

// Events is a stream of a session's events.
type Events struct {
	stream
	last string
}

// stream is a stream of server-sent events.
type stream struct {
	body    io.ReadCloser
	scanner *bufio.Scanner
}

// openStream opens the stream of server-sent events at the path, after the
// event whose ID is after if it is not empty.
func (c *Client) openStream(ctx context.Context, path, after string) (stream, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.address+path, nil)
	if err != nil {
		return stream{}, err
	}
	request.Header.Set("Accept", "text/event-stream")
	if after != "" {
		request.Header.Set("Last-Event-ID", after)
	}
	response, err := c.http.Do(request)
	if err != nil {
		return stream{}, err
	}
	if response.StatusCode >= 300 {
		defer response.Body.Close()
		answer, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		var body v1.Error
		// A response that is not the API's has only its status.
		_ = json.Unmarshal(answer, &body)
		return stream{}, &Error{Status: response.StatusCode, Code: body.Code, Message: body.Message}
	}
	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	return stream{body: response.Body, scanner: scanner}, nil
}

// next returns the stream's next event: its ID, which may be empty, its
// name and its data. It returns io.EOF where the stream ends.
func (s stream) next() (id, name, data string, err error) {
	var lines []string
	for s.scanner.Scan() {
		line := s.scanner.Text()
		if line == "" {
			if len(lines) > 0 {
				return id, name, strings.Join(lines, "\n"), nil
			}
			id, name = "", ""
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "id":
			id = value
		case "event":
			name = value
		case "data":
			lines = append(lines, value)
		}
	}
	if err := s.scanner.Err(); err != nil {
		return "", "", "", err
	}
	return "", "", "", io.EOF
}

// Close ends the stream.
func (s stream) Close() error {
	return s.body.Close()
}

// SessionEvents streams the session's events: those after the event whose
// ID is after, or those from now on if after is empty.
func (c *Client) SessionEvents(ctx context.Context, session, after string) (*Events, error) {
	opened, err := c.openStream(ctx, "/v1/sessions/"+url.PathEscape(session)+"/events", after)
	if err != nil {
		return nil, err
	}
	return &Events{stream: opened, last: after}, nil
}

// Event is an event of a session: the session as it is now, in Session, a
// turn that was queued, in Task, how full the context of the session's
// harness is, in Context, or how the session's sandbox is readied for a
// turn, in Sandbox.
type Event struct {
	Session *v1.Session
	Task    *v1.SessionEvent
	Context *v1.ContextWindow
	Sandbox *v1.SandboxEvent
}

// Next returns the stream's next event, of those that it knows. It returns
// io.EOF where the stream ends.
func (e *Events) Next() (Event, error) {
	for {
		id, name, data, err := e.next()
		if err != nil {
			return Event{}, err
		}
		var event Event
		var into any
		switch name {
		case "", "task":
			event.Task = &v1.SessionEvent{}
			into = event.Task
		case "context":
			event.Context = &v1.ContextWindow{}
			into = event.Context
		case "sandbox":
			event.Sandbox = &v1.SandboxEvent{}
			into = event.Sandbox
		case "session":
			event.Session = &v1.Session{}
			into = event.Session
		default:
			continue
		}
		if err := json.Unmarshal([]byte(data), into); err != nil {
			return Event{}, err
		}
		if id != "" {
			e.last = id
		}
		return event, nil
	}
}

// Last returns the ID of the last event that the stream returned, from which
// another stream goes on.
func (e *Events) Last() string {
	return e.last
}

// SpaceEvents is a stream of a space's events.
type SpaceEvents struct {
	stream
}

// SpaceEvents streams what changes in the space from now on, as the caller
// may see it.
func (c *Client) SpaceEvents(ctx context.Context, space string) (*SpaceEvents, error) {
	opened, err := c.openStream(ctx, "/v1/spaces/"+url.PathEscape(space)+"/events", "")
	if err != nil {
		return nil, err
	}
	return &SpaceEvents{stream: opened}, nil
}

// SpaceEvent is an event of a space: what changed, as it is now, in the field
// of its kind, or what is gone, in Deleted.
type SpaceEvent struct {
	Space     *v1.Space
	Agent     *v1.Agent
	Provider  *v1.Provider
	McpServer *v1.McpServer
	Session   *v1.Session
	Deleted   *v1.Deleted
}

// Next returns the stream's next event, of those that it knows. It returns
// io.EOF where the stream ends.
func (e *SpaceEvents) Next() (SpaceEvent, error) {
	for {
		_, name, data, err := e.next()
		if err != nil {
			return SpaceEvent{}, err
		}
		var event SpaceEvent
		var into any
		switch name {
		case "space":
			event.Space = &v1.Space{}
			into = event.Space
		case "agent":
			event.Agent = &v1.Agent{}
			into = event.Agent
		case "provider":
			event.Provider = &v1.Provider{}
			into = event.Provider
		case "mcp_server":
			event.McpServer = &v1.McpServer{}
			into = event.McpServer
		case "session":
			event.Session = &v1.Session{}
			into = event.Session
		case "deleted":
			event.Deleted = &v1.Deleted{}
			into = event.Deleted
		default:
			continue
		}
		if err := json.Unmarshal([]byte(data), into); err != nil {
			return SpaceEvent{}, err
		}
		return event, nil
	}
}
