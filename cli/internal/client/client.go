// Package client calls the Aviary API under /v1, and finds what a reference
// names among the API's resources.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	v1 "aviary/api/v1"
)

// Client calls the API at an address.
type Client struct {
	address string
	http    *http.Client
	// Forwarded reports that the client reaches the API through a port that
	// it forwarded, at an address that no one else reaches.
	Forwarded bool
}

// New returns a client of the API at address, such as http://127.0.0.1:8080.
func New(address string, client *http.Client) *Client {
	return &Client{address: strings.TrimSuffix(address, "/"), http: client}
}

// Address returns the API's address.
func (c *Client) Address() string {
	return c.address
}

// Error is a response of the API that refuses a request: its status, and
// the code and the message of its body.
type Error struct {
	Status        int
	Code, Message string
}

func (e *Error) Error() string {
	if e.Message == "" {
		return http.StatusText(e.Status)
	}
	return e.Message
}

// NotFound reports whether err is a refusal for a resource that does not
// exist.
func NotFound(err error) bool {
	var refusal *Error
	return errors.As(err, &refusal) && refusal.Status == http.StatusNotFound
}

// Changed reports whether err refuses to replace a resource because it was
// replaced after the client read it.
func Changed(err error) bool {
	var refusal *Error
	return errors.As(err, &refusal) && refusal.Status == http.StatusPreconditionFailed
}

// do sends a request with body as JSON, if it is not nil, and decodes the
// response's body into into, if it is not nil.
func (c *Client) do(ctx context.Context, method, path string, body, into any) error {
	return c.send(ctx, method, path, nil, body, into)
}

// replace sends a PUT request that replaces the resource at path with body,
// as do does. If updated, the UpdatedAt of the resource as the client read
// it, is not zero, the API replaces the resource only if it was not replaced
// since.
func (c *Client) replace(ctx context.Context, path string, updated time.Time, body, into any) error {
	header := http.Header{}
	if !updated.IsZero() {
		header.Set("If-Match", v1.ETag(updated))
	}
	return c.send(ctx, http.MethodPut, path, header, body, into)
}

// send sends a request with the header, as do does.
func (c *Client) send(ctx context.Context, method, path string, header http.Header, body, into any) error {
	var sent io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		sent = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.address+path, sent)
	if err != nil {
		return err
	}
	for name, values := range header {
		request.Header[name] = values
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	return c.exchange(request, into)
}

// exchange sends the request, and decodes the response's body into into, if
// it is not nil.
func (c *Client) exchange(request *http.Request, into any) error {
	response, err := c.http.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusOK {
		switch into.(type) {
		case *v1.Turns, *v1.ItemPage:
			// Legacy error reporting buffers the whole page before
			// decoding, including every tool preview.
			page := io.LimitedReader{R: response.Body, N: (128 << 20) + 1}
			err := jsonv2.UnmarshalRead(&page, into, json.DefaultOptionsV1(), json.ReportErrorsWithLegacySemantics(false))
			if page.N == 0 {
				return errors.New("history response exceeds 128 MiB")
			}
			return err
		}
	}
	answer, err := io.ReadAll(io.LimitReader(response.Body, 16<<20))
	if err != nil {
		return err
	}
	if response.StatusCode >= 300 {
		var body v1.Error
		// A response that is not the API's has only its status.
		_ = json.Unmarshal(answer, &body)
		return &Error{Status: response.StatusCode, Code: body.Code, Message: body.Message}
	}
	if into == nil || response.StatusCode == http.StatusNoContent {
		return nil
	}
	return json.Unmarshal(answer, into)
}

// UploadFile uploads the file, of size bytes, under the name and the media
// type, for a message to the agent to name, and returns it.
func (c *Client) UploadFile(ctx context.Context, agent, name, mediaType string, file io.Reader, size int64) (v1.File, error) {
	path := "/v1/agents/" + url.PathEscape(agent) + "/files?" + url.Values{"name": {name}}.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.address+path, file)
	if err != nil {
		return v1.File{}, err
	}
	request.ContentLength = size
	request.Header.Set("Content-Type", mediaType)
	var uploaded v1.File
	return uploaded, c.exchange(request, &uploaded)
}

// AgentAddress returns the address at which the agent's card says that
// clients call it over A2A.
func (c *Client) AgentAddress(ctx context.Context, agent string) (string, error) {
	var card struct {
		Interfaces []struct {
			URL string `json:"url"`
		} `json:"supportedInterfaces"`
	}
	err := c.do(ctx, http.MethodGet, "/a2a/agents/"+url.PathEscape(agent)+"/.well-known/agent-card.json", nil, &card)
	if err != nil {
		return "", err
	}
	if len(card.Interfaces) == 0 {
		return "", errors.New("the agent's card names no address")
	}
	return card.Interfaces[0].URL, nil
}

// Auth returns how callers sign in, which the API tells without a token.
func (c *Client) Auth(ctx context.Context) (v1.Auth, error) {
	var told v1.Auth
	return told, c.do(ctx, http.MethodGet, "/v1/auth", nil, &told)
}

// Me returns who the API takes the caller for.
func (c *Client) Me(ctx context.Context) (v1.Me, error) {
	var me v1.Me
	return me, c.do(ctx, http.MethodGet, "/v1/me", nil, &me)
}

func (c *Client) Spaces(ctx context.Context) ([]v1.Space, error) {
	var listed v1.Spaces
	return listed.Spaces, c.do(ctx, http.MethodGet, "/v1/spaces", nil, &listed)
}

// CheckSecretStore reads the secret store of the space by its name: whether
// it can be read, and which of the keys that the space's values name it has,
// without the values.
func (c *Client) CheckSecretStore(ctx context.Context, space string) (v1.SecretStoreCheck, error) {
	var checked v1.SecretStoreCheck
	return checked, c.do(ctx, http.MethodPost, "/v1/spaces/"+url.PathEscape(space)+"/secret-store/check", nil, &checked)
}

// ofSpace returns the path of a list, which asks for the space if it is not
// empty.
func ofSpace(path, space string) string {
	if space == "" {
		return path
	}
	return path + "?space=" + url.QueryEscape(space)
}

func (c *Client) Harnesses(ctx context.Context) ([]v1.Harness, error) {
	var listed v1.Harnesses
	return listed.Harnesses, c.do(ctx, http.MethodGet, "/v1/harnesses", nil, &listed)
}

// Providers lists those of the space, or of every space if space is empty.
func (c *Client) Providers(ctx context.Context, space string) ([]v1.Provider, error) {
	var listed v1.Providers
	return listed.Providers, c.do(ctx, http.MethodGet, ofSpace("/v1/providers", space), nil, &listed)
}

func (c *Client) Provider(ctx context.Context, id string) (v1.Provider, error) {
	var provider v1.Provider
	return provider, c.do(ctx, http.MethodGet, "/v1/providers/"+url.PathEscape(id), nil, &provider)
}

func (c *Client) CreateProvider(ctx context.Context, provider v1.Provider) (v1.Provider, error) {
	var created v1.Provider
	return created, c.do(ctx, http.MethodPost, "/v1/providers", provider, &created)
}

// ReplaceProvider replaces the provider, only if it was not replaced since
// provider.UpdatedAt unless that is zero.
func (c *Client) ReplaceProvider(ctx context.Context, id string, provider v1.Provider) (v1.Provider, error) {
	var replaced v1.Provider
	return replaced, c.replace(ctx, "/v1/providers/"+url.PathEscape(id), provider.UpdatedAt, provider, &replaced)
}

func (c *Client) DeleteProvider(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/providers/"+url.PathEscape(id), nil, nil)
}

// McpServers lists those of the space, or of every space if space is empty.
func (c *Client) McpServers(ctx context.Context, space string) ([]v1.McpServer, error) {
	var listed v1.McpServers
	return listed.McpServers, c.do(ctx, http.MethodGet, ofSpace("/v1/mcp-servers", space), nil, &listed)
}

func (c *Client) McpServer(ctx context.Context, id string) (v1.McpServer, error) {
	var server v1.McpServer
	return server, c.do(ctx, http.MethodGet, "/v1/mcp-servers/"+url.PathEscape(id), nil, &server)
}

func (c *Client) CreateMcpServer(ctx context.Context, server v1.McpServer) (v1.McpServer, error) {
	var created v1.McpServer
	return created, c.do(ctx, http.MethodPost, "/v1/mcp-servers", server, &created)
}

// ReplaceMcpServer replaces the server, only if it was not replaced since
// server.UpdatedAt unless that is zero.
func (c *Client) ReplaceMcpServer(ctx context.Context, id string, server v1.McpServer) (v1.McpServer, error) {
	var replaced v1.McpServer
	return replaced, c.replace(ctx, "/v1/mcp-servers/"+url.PathEscape(id), server.UpdatedAt, server, &replaced)
}

func (c *Client) DeleteMcpServer(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/mcp-servers/"+url.PathEscape(id), nil, nil)
}

// Agents lists those of the space, or of every space if space is empty.
func (c *Client) Agents(ctx context.Context, space string) ([]v1.Agent, error) {
	var listed v1.Agents
	return listed.Agents, c.do(ctx, http.MethodGet, ofSpace("/v1/agents", space), nil, &listed)
}

func (c *Client) Agent(ctx context.Context, id string) (v1.Agent, error) {
	var agent v1.Agent
	return agent, c.do(ctx, http.MethodGet, "/v1/agents/"+url.PathEscape(id), nil, &agent)
}

func (c *Client) CreateAgent(ctx context.Context, agent v1.Agent) (v1.Agent, error) {
	var created v1.Agent
	return created, c.do(ctx, http.MethodPost, "/v1/agents", agent, &created)
}

// ReplaceAgent replaces the agent, only if it was not replaced since
// agent.UpdatedAt unless that is zero.
func (c *Client) ReplaceAgent(ctx context.Context, id string, agent v1.Agent) (v1.Agent, error) {
	var replaced v1.Agent
	return replaced, c.replace(ctx, "/v1/agents/"+url.PathEscape(id), agent.UpdatedAt, agent, &replaced)
}

// CheckProvider checks the provider, which the API does not keep: whether
// its endpoint answers, and the models that it lists. A provider with an ID
// is checked with the values that the API keeps for it.
func (c *Client) CheckProvider(ctx context.Context, provider v1.Provider) (v1.Check, error) {
	var checked v1.Check
	return checked, c.do(ctx, http.MethodPost, "/v1/providers/check", provider, &checked)
}

// CheckMcpServer checks the MCP server at a URL, which the API does not
// keep: whether it answers, and the tools that it lists. A server with an ID
// is checked with the values that the API keeps for it.
func (c *Client) CheckMcpServer(ctx context.Context, server v1.McpServer) (v1.Check, error) {
	var checked v1.Check
	return checked, c.do(ctx, http.MethodPost, "/v1/mcp-servers/check", server, &checked)
}

func (c *Client) DeleteAgent(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/agents/"+url.PathEscape(id), nil, nil)
}

// Sessions returns up to limit sessions of the agent, newest first, with IDs
// below before if it is not empty.
func (c *Client) Sessions(ctx context.Context, agentID, before string, limit int) ([]v1.Session, error) {
	return c.ListSessions(ctx, SessionQuery{Agent: agentID, Before: before, Limit: limit})
}

// OwnSessions returns the sessions of the agent that the caller owns, as
// Sessions does, where callers sign in.
func (c *Client) OwnSessions(ctx context.Context, agentID, before string, limit int) ([]v1.Session, error) {
	return c.ListSessions(ctx, SessionQuery{Agent: agentID, Mine: true, Before: before, Limit: limit})
}

// SessionQuery asks for a page of sessions, the newest first.
type SessionQuery struct {
	// Agent is the ID of the agent whose sessions to list. Without one,
	// Space names the space whose agents' sessions to list.
	Agent, Space string
	// Mine lists only the caller's own sessions, where callers sign in.
	Mine bool
	// Active lists the sessions that were active last first, rather than
	// those that began last.
	Active bool
	// Before is where the page begins, as Next sets it, or empty for the
	// first page.
	Before string
	// Limit is the most sessions of the page, or 0 for the API's default.
	Limit int
}

// Next returns the query for the page after the one that ends with last.
func (q SessionQuery) Next(last v1.Session) SessionQuery {
	q.Before = last.ID
	if q.Active {
		q.Before = last.ActiveAt.Format(time.RFC3339Nano) + "," + last.ID
	}
	return q
}

// ListSessions returns the page of sessions that the query asks for.
func (c *Client) ListSessions(ctx context.Context, q SessionQuery) ([]v1.Session, error) {
	query := url.Values{}
	if q.Before != "" {
		query.Set("before", q.Before)
	}
	if q.Limit > 0 {
		query.Set("limit", strconv.Itoa(q.Limit))
	}
	if q.Mine {
		query.Set("mine", "true")
	}
	if q.Active {
		query.Set("order", "active")
	}
	path := "/v1/agents/" + url.PathEscape(q.Agent) + "/sessions"
	if q.Agent == "" {
		path = "/v1/spaces/" + url.PathEscape(q.Space) + "/sessions"
	}
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	var listed v1.Sessions
	return listed.Sessions, c.do(ctx, http.MethodGet, path, nil, &listed)
}

func (c *Client) Session(ctx context.Context, id string) (v1.Session, error) {
	var session v1.Session
	return session, c.do(ctx, http.MethodGet, "/v1/sessions/"+url.PathEscape(id), nil, &session)
}

// History collects the requested number of turns across short pages.
func (c *Client) History(ctx context.Context, session string, limit int) ([]v1.Turn, error) {
	var turns []v1.Turn
	before := 0
	for len(turns) < limit {
		page, err := c.Turns(ctx, session, before, limit-len(turns))
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			break
		}
		if before != 0 && page[0].Seq >= before {
			return nil, errors.New("turn history did not advance")
		}
		turns = append(turns, page...)
		before = page[len(page)-1].Seq
		if before <= 1 {
			break
		}
	}
	return turns, nil
}

// Turns returns up to limit turns of the session, newest first, with
// numbers below before if it is above 0, each with what was said and done in
// it.
func (c *Client) Turns(ctx context.Context, session string, before, limit int) ([]v1.Turn, error) {
	query := url.Values{}
	if before > 0 {
		query.Set("before", strconv.Itoa(before))
	}
	if limit > 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/sessions/" + url.PathEscape(session) + "/turns"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	var listed v1.Turns
	if err := c.do(ctx, http.MethodGet, path, nil, &listed); err != nil {
		return nil, err
	}
	return listed.Turns, nil
}

// TitleSession gives the session the title, or takes its title away if the
// title is empty, and returns the session.
func (c *Client) TitleSession(ctx context.Context, id, title string) (v1.Session, error) {
	body := struct {
		Title string `json:"title"`
	}{title}
	var titled v1.Session
	return titled, c.do(ctx, http.MethodPut, "/v1/sessions/"+url.PathEscape(id), body, &titled)
}

// SetSessionMcpServer turns an MCP server of the space on or off for the
// session's next turns, and returns the session.
func (c *Client) SetSessionMcpServer(ctx context.Context, session, server string, enabled bool) (v1.Session, error) {
	var set v1.Session
	return set, c.do(ctx, http.MethodPut, "/v1/sessions/"+url.PathEscape(session)+"/mcp-servers/"+url.PathEscape(server),
		v1.McpServerSwitch{Enabled: &enabled}, &set)
}

// ResetSessionMcpServers gives the session's next turns its agent's MCP
// servers again, and returns the session.
func (c *Client) ResetSessionMcpServers(ctx context.Context, session string) (v1.Session, error) {
	var reset v1.Session
	return reset, c.do(ctx, http.MethodDelete, "/v1/sessions/"+url.PathEscape(session)+"/mcp-servers", nil, &reset)
}

// ForkSession opens a session that goes on from the session's last turn,
// with copies of its turns and its sandbox, and returns it.
func (c *Client) ForkSession(ctx context.Context, id string) (v1.Session, error) {
	var forked v1.Session
	return forked, c.do(ctx, http.MethodPost, "/v1/sessions/"+url.PathEscape(id)+"/fork", nil, &forked)
}

// EndSession ends the session and returns it.
func (c *Client) EndSession(ctx context.Context, id string) (v1.Session, error) {
	var session v1.Session
	return session, c.do(ctx, http.MethodDelete, "/v1/sessions/"+url.PathEscape(id), nil, &session)
}

// Find returns the ID of the one item that ref names: by its ID, by the
// beginning of its ID, or by its name. kind names the items in errors.
func Find[T any](items []T, ref, kind string, id, name func(T) string) (string, error) {
	var prefixed, named []string
	for _, item := range items {
		switch {
		case id(item) == ref:
			return ref, nil
		case strings.HasPrefix(id(item), ref):
			prefixed = append(prefixed, id(item))
		case name(item) == ref:
			named = append(named, id(item))
		}
	}
	switch {
	case len(prefixed) == 1 && len(named) == 0:
		return prefixed[0], nil
	case len(named) == 1 && len(prefixed) == 0:
		return named[0], nil
	case len(prefixed)+len(named) == 0:
		return "", fmt.Errorf("no %s is %q", kind, ref)
	}
	return "", fmt.Errorf("%q names more than one %s: %s; give more of the ID", ref, kind, strings.Join(append(prefixed, named...), ", "))
}
