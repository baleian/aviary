package chat

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/url"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/errordetails"
)

// The SDK caps individual SSE lines. One snapshot can contain
// the same message in history, artifacts and activity. Limit the whole
// event instead, and drop its buffer before waiting for the next one.
const maxTaskEvent = 128 << 20

// Agent uses the A2A client for unary calls and reads larger streaming responses.
type Agent struct {
	*a2aclient.Client
	address string
	http    *http.Client
}

// extending sends requests that ask for A2A extensions.
type extending struct {
	next http.RoundTripper
}

func (e extending) RoundTrip(request *http.Request) (*http.Response, error) {
	request = request.Clone(request.Context())
	request.Header.Set(a2a.SvcParamExtensions, Activity)
	return e.next.RoundTrip(request)
}

// NewAgent connects chat and the TUI to the same HTTP+JSON endpoint.
func NewAgent(ctx context.Context, address string, next http.RoundTripper) (*Agent, error) {
	transport := extending{next: next}
	httpClient := &http.Client{Transport: transport}
	served := []*a2a.AgentInterface{a2a.NewAgentInterface(address, a2a.TransportProtocolHTTPJSON)}
	remote, err := a2aclient.NewFromEndpoints(ctx, served, a2aclient.WithRESTTransport(httpClient))
	if err != nil {
		return nil, err
	}
	return &Agent{Client: remote, address: address, http: httpClient}, nil
}

func (c *Agent) SendStreamingMessage(ctx context.Context, request *a2a.SendMessageRequest) iter.Seq2[a2a.Event, error] {
	return c.stream(ctx, "/message:stream", request)
}

func (c *Agent) SubscribeToTask(ctx context.Context, request *a2a.SubscribeToTaskRequest) iter.Seq2[a2a.Event, error] {
	return c.stream(ctx, "/tasks/"+url.PathEscape(string(request.ID))+":subscribe", nil)
}

type httpRefusal struct{ error }

func (c *Agent) stream(ctx context.Context, path string, message *a2a.SendMessageRequest) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		var body io.Reader
		if message != nil {
			data, err := json.Marshal(message)
			if err != nil {
				yield(nil, err)
				return
			}
			body = bytes.NewReader(data)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.address+path, body)
		if err != nil {
			yield(nil, err)
			return
		}
		req.Header.Set(a2a.SvcParamVersion, string(a2a.Version))
		req.Header.Set("Accept", "text/event-stream, application/json")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := c.http.Do(req)
		if err != nil {
			yield(nil, err)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			var status error = errors.New(resp.Status)
			if resp.StatusCode >= 400 && resp.StatusCode < 500 {
				status = httpRefusal{status}
			}
			yield(nil, streamError(data, status))
			return
		}
		reader := bufio.NewReader(resp.Body)
		for {
			event, err := readTaskEvent(reader, maxTaskEvent)
			if err == io.EOF {
				return
			}
			if !yield(event, err) || err != nil {
				return
			}
		}
	}
}

// A refusal can arrive as an HTTP error or as an event after a keepalive.
// Keep its A2A reason and details, including any task ID for recovery.
func streamError(data []byte, fallback error) error {
	var reply struct {
		Error struct {
			Message string
			Details []*errordetails.Typed
		}
	}
	if json.Unmarshal(data, &reply) != nil || reply.Error.Message == "" {
		return fallback
	}
	err := a2a.NewError(a2a.ErrInternalError, reply.Error.Message)
	for _, detail := range reply.Error.Details {
		if detail == nil {
			continue
		}
		err.WithTypedDetails(detail)
		if detail.TypeURL != errordetails.ErrorInfoType || detail.Value["domain"] != a2a.ProtocolDomain {
			continue
		}
		for _, kind := range []error{
			a2a.ErrInvalidParams, a2a.ErrInvalidRequest, a2a.ErrServerError, a2a.ErrTaskNotFound,
			a2a.ErrUnsupportedOperation, a2a.ErrUnsupportedContentType, a2a.ErrUnauthenticated,
			a2a.ErrUnauthorized, a2a.ErrExtensionSupportRequired, a2a.ErrVersionNotSupported,
		} {
			if detail.Value["reason"] == a2a.ErrorReason(kind) {
				err.Err = kind
				break
			}
		}
	}
	return err
}

func readTaskEvent(reader *bufio.Reader, limit int) (a2a.Event, error) {
	var data bytes.Buffer
	for {
		line, more, err := reader.ReadLine()
		if err != nil && (err != io.EOF || data.Len() == 0) {
			return nil, err
		}
		line = bytes.TrimPrefix(line, []byte("\xef\xbb\xbf"))
		if len(line) == 0 && !more {
			if data.Len() == 0 {
				continue
			}
			var response a2a.StreamResponse
			if err := json.Unmarshal(data.Bytes(), &response); err != nil {
				return nil, streamError(data.Bytes(), err)
			}
			return response.Event, nil
		}
		value, field := bytes.CutPrefix(line, []byte("data:"))
		value = bytes.TrimPrefix(value, []byte(" "))
		if field && data.Len() != 0 {
			data.WriteByte('\n')
		}
		for {
			if field {
				if len(value) > limit-data.Len() {
					return nil, fmt.Errorf("A2A stream event exceeds %d bytes", limit)
				}
				data.Write(value)
			}
			if !more {
				break
			}
			value, more, err = reader.ReadLine()
			if err != nil {
				return nil, err
			}
		}
	}
}
