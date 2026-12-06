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
	body    io.ReadCloser
	scanner *bufio.Scanner
	last    string
}

// SessionEvents streams the session's events: those after the event whose
// ID is after, or those from now on if after is empty.
func (c *Client) SessionEvents(ctx context.Context, session, after string) (*Events, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.address+"/v1/sessions/"+url.PathEscape(session)+"/events", nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "text/event-stream")
	if after != "" {
		request.Header.Set("Last-Event-ID", after)
	}
	response, err := c.http.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode >= 300 {
		defer response.Body.Close()
		answer, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		var body v1.Error
		// A response that is not the API's has only its status.
		_ = json.Unmarshal(answer, &body)
		return nil, &Error{Status: response.StatusCode, Code: body.Code, Message: body.Message}
	}
	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	return &Events{body: response.Body, scanner: scanner, last: after}, nil
}

// Event is an event of a session: the session as it is now, in Session, a
// turn that was queued, in Task, or how full the context of the session's
// harness is, in Context.
type Event struct {
	Session *v1.Session
	Task    *v1.SessionEvent
	Context *v1.ContextWindow
}

// Next returns the stream's next event, of those that it knows. It returns
// io.EOF where the stream ends.
func (e *Events) Next() (Event, error) {
	var id, kind string
	var data []string
	for e.scanner.Scan() {
		line := e.scanner.Text()
		if line == "" {
			var event Event
			var into any
			switch {
			case len(data) == 0:
			case kind == "" || kind == "task":
				event.Task = &v1.SessionEvent{}
				into = event.Task
			case kind == "context":
				event.Context = &v1.ContextWindow{}
				into = event.Context
			case kind == "session":
				event.Session = &v1.Session{}
				into = event.Session
			}
			if into != nil {
				if err := json.Unmarshal([]byte(strings.Join(data, "\n")), into); err != nil {
					return Event{}, err
				}
				if id != "" {
					e.last = id
				}
				return event, nil
			}
			id, kind, data = "", "", nil
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "id":
			id = value
		case "event":
			kind = value
		case "data":
			data = append(data, value)
		}
	}
	if err := e.scanner.Err(); err != nil {
		return Event{}, err
	}
	return Event{}, io.EOF
}

// Last returns the ID of the last event that the stream returned, from which
// another stream goes on.
func (e *Events) Last() string {
	return e.last
}

// Close ends the stream.
func (e *Events) Close() error {
	return e.body.Close()
}
