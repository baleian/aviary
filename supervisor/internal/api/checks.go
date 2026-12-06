package api

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/outbound"
	"aviary/supervisor/internal/store"
)

const (
	// checkWait is how long a model provider or an MCP server may take to
	// answer a check.
	checkWait = 10 * time.Second
	// maxListBytes limits how much of a provider's list of models is read.
	maxListBytes = 1 << 20
	// maxTools limits the tools of an MCP server that a check lists.
	maxTools = 1000
	// maxRefusalBytes limits how much of a refusal is read, and maxSaid how
	// many characters of what it says are told.
	maxRefusalBytes = 64 << 10
	maxSaid         = 200
)

// checkProvider checks the provider that the request gives, as POST
// /v1/providers takes one, or as PUT /v1/providers/{provider} does with the
// provider's id, without keeping it: whether its endpoint answers, and the
// models that it lists.
func (a *api) checkProvider(w http.ResponseWriter, r *http.Request) error {
	var request v1.Provider
	if err := decode(w, r, &request); err != nil {
		return err
	}
	var had *store.Provider
	if request.ID != "" {
		id, err := uuid.Parse(request.ID)
		if err != nil {
			return invalid("id must be the ID of a model provider")
		}
		found, err := a.store.Provider(r.Context(), id)
		if err != nil {
			return err
		}
		if err := a.mayIn(r.Context(), found.Space, editorRole); err != nil {
			return err
		}
		had = &found
	}
	provider, err := a.providerOf(r.Context(), request, had)
	if err != nil {
		return err
	}
	space, err := a.spaceName(r.Context(), provider.Space)
	if err != nil {
		return err
	}
	checked, err := a.reachProvider(r, provider, space)
	if err != nil {
		return err
	}
	respond(w, http.StatusOK, checked)
	return nil
}

// reachProvider asks the provider's endpoint for its models, at GET
// {url}/models in the OpenAI API's form, with the key and the headers that
// the turns' model requests carry.
func (a *api) reachProvider(r *http.Request, provider store.Provider, space string) (v1.Check, error) {
	ctx, cancel := context.WithTimeout(r.Context(), checkWait)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(provider.URL, "/")+"/models", nil)
	if err != nil {
		return v1.Check{Reason: "the provider's URL is not one"}, nil
	}
	switch {
	case provider.Auth == store.AuthUserToken:
		token, found := a.callersToken(r, provider.URL)
		if !found {
			return v1.Check{Reason: "the provider takes the token of the person who asks, and the request carries none that it may get"}, nil
		}
		request.Header.Set("Authorization", "Bearer "+token)
	case !provider.APIKey.IsZero():
		key, err := a.open(ctx, provider.APIKey, provider.KeyPlace(), space)
		if err != nil {
			slog.ErrorContext(ctx, "open the key of a model provider", "provider", provider.ID, "error", err)
			return v1.Check{Reason: "the provider's key cannot be read"}, nil
		}
		request.Header.Set("Authorization", "Bearer "+key)
	}
	for _, header := range provider.Headers {
		value, err := a.open(ctx, header.Credential, provider.HeaderPlace(header.Name), space)
		if err != nil {
			slog.ErrorContext(ctx, "open a header of a model provider", "provider", provider.ID, "header", header.Name, "error", err)
			return v1.Check{Reason: "the provider's header " + header.Name + " cannot be read"}, nil
		}
		request.Header.Set(header.Name, value)
	}
	answer, err := a.reach.Do(request)
	if err != nil {
		if r.Context().Err() != nil {
			return v1.Check{}, r.Context().Err()
		}
		return v1.Check{Reason: unreached(ctx, err, "the provider")}, nil
	}
	defer answer.Body.Close()
	checked := v1.Check{Reached: true, Status: answer.StatusCode}
	if answer.StatusCode != http.StatusOK {
		checked.Reason = fmt.Sprintf("the provider answered %d %s to its list of models", answer.StatusCode, http.StatusText(answer.StatusCode))
		refusal, _ := io.ReadAll(io.LimitReader(answer.Body, maxRefusalBytes))
		checked.Message = refusalOf(refusal)
		return checked, nil
	}
	var listed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if json.NewDecoder(io.LimitReader(answer.Body, maxListBytes)).Decode(&listed) != nil || listed.Data == nil {
		checked.Reason = "the provider's answer is not a list of models"
		return checked, nil
	}
	models := []string{}
	for _, model := range listed.Data {
		if model.ID != "" {
			models = append(models, model.ID)
		}
	}
	slices.Sort(models)
	checked.Models = slices.Compact(models)
	return checked, nil
}

// checkMcpServer checks the MCP server that the request gives, as POST
// /v1/mcp-servers takes one, or as PUT /v1/mcp-servers/{server} does with the
// server's id, without keeping it: whether it answers, and the tools that it
// lists. Only a server at a URL is checked: the harness runs one over stdio
// in the sandbox.
func (a *api) checkMcpServer(w http.ResponseWriter, r *http.Request) error {
	var request v1.McpServer
	if err := decode(w, r, &request); err != nil {
		return err
	}
	var had *store.McpServer
	if request.ID != "" {
		id, err := uuid.Parse(request.ID)
		if err != nil {
			return invalid("id must be the ID of an MCP server")
		}
		found, err := a.store.McpServer(r.Context(), id)
		if err != nil {
			return err
		}
		if err := a.mayIn(r.Context(), found.Space, editorRole); err != nil {
			return err
		}
		had = &found
	}
	server, err := a.serverOf(r.Context(), request, had)
	if err != nil {
		return err
	}
	if server.Transport != store.TransportHTTP {
		return invalid("only an MCP server at a URL is checked: the harness runs a server over stdio in the sandbox")
	}
	space, err := a.spaceName(r.Context(), server.Space)
	if err != nil {
		return err
	}
	checked, err := a.reachMcpServer(r, server, space)
	if err != nil {
		return err
	}
	respond(w, http.StatusOK, checked)
	return nil
}

// headed puts the server's headers into an MCP client's requests, and keeps
// whether the server answered, with its first status that was not a success
// and what it said with it.
type headed struct {
	headers http.Header
	next    http.RoundTripper

	mu       sync.Mutex
	answered bool
	status   int
	said     string
}

func (h *headed) RoundTrip(request *http.Request) (*http.Response, error) {
	onward := request.Clone(request.Context())
	for name, values := range h.headers {
		onward.Header[name] = values
	}
	answer, err := h.next.RoundTrip(onward)
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.answered = true
	if (answer.StatusCode < 200 || answer.StatusCode > 299) && h.status == 0 {
		// The client reads the refusal after it.
		refusal, _ := io.ReadAll(io.LimitReader(answer.Body, maxRefusalBytes))
		answer.Body.Close()
		answer.Body = io.NopCloser(bytes.NewReader(refusal))
		h.status, h.said = answer.StatusCode, refusalOf(refusal)
	}
	return answer, nil
}

// reachMcpServer asks the MCP server for its tools, with the headers that
// the turns' requests to it carry, as a harness would.
func (a *api) reachMcpServer(r *http.Request, server store.McpServer, space string) (v1.Check, error) {
	ctx, cancel := context.WithTimeout(r.Context(), checkWait)
	defer cancel()
	headers := http.Header{}
	for _, header := range server.Headers {
		value, err := a.open(ctx, header.Credential, server.HeaderPlace(header.Name), space)
		if err != nil {
			slog.ErrorContext(ctx, "open a header of an MCP server", "server", server.ID, "header", header.Name, "error", err)
			return v1.Check{Reason: "the server's header " + header.Name + " cannot be read"}, nil
		}
		headers.Set(header.Name, value)
	}
	if server.Auth == store.AuthUserToken {
		token, found := a.callersToken(r, server.URL)
		if !found {
			return v1.Check{Reason: "the server takes the token of the person who asks, and the request carries none that it may get"}, nil
		}
		headers.Set("Authorization", "Bearer "+token)
	}
	through := &headed{headers: headers, next: a.reach.Transport}
	client := &http.Client{Transport: through, CheckRedirect: a.reach.CheckRedirect}
	transport := &mcp.StreamableClientTransport{Endpoint: server.URL, HTTPClient: client, MaxRetries: -1, DisableStandaloneSSE: true}
	tools, err := toolsAt(ctx, transport)
	through.mu.Lock()
	defer through.mu.Unlock()
	switch {
	case r.Context().Err() != nil:
		return v1.Check{}, r.Context().Err()
	case err == nil:
		// A status that is not a success after the tools are listed, as from
		// a server that does not end sessions, does not matter.
		return v1.Check{Reached: true, Status: http.StatusOK, Tools: tools}, nil
	case !through.answered:
		return v1.Check{Reason: unreached(ctx, err, "the server")}, nil
	case through.status != 0:
		return v1.Check{Reached: true, Status: through.status, Message: through.said,
			Reason: fmt.Sprintf("the server answered %d %s", through.status, http.StatusText(through.status))}, nil
	}
	// A gateway in front of servers may answer so when those behind it fail.
	var refused *jsonrpc.Error
	if errors.As(err, &refused) {
		return v1.Check{Reached: true, Status: http.StatusOK, Reason: "the server answered with an error",
			Message: firstLineOf(refused.Message)}, nil
	}
	slog.InfoContext(ctx, "an MCP server did not list its tools", "server", server.ID, "error", err)
	return v1.Check{Reached: true, Status: http.StatusOK, Reason: "the server does not answer as an MCP server does"}, nil
}

// toolsAt connects to an MCP server with the transport, and returns the
// names of the tools that it lists, sorted.
func toolsAt(ctx context.Context, transport mcp.Transport) ([]string, error) {
	session, err := mcp.NewClient(&mcp.Implementation{Name: "aviary"}, nil).Connect(ctx, transport, nil)
	if err != nil {
		return nil, err
	}
	defer session.Close()
	tools := []string{}
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			return nil, err
		}
		if len(tools) == maxTools {
			break
		}
		tools = append(tools, tool.Name)
	}
	slices.Sort(tools)
	return tools, nil
}

// refusalOf returns what an endpoint said as it refused a request: the
// message of an error in JSON, as the APIs of models, their gateways and MCP
// servers give it, or else the first line of a text, cut to maxSaid
// characters. It is empty for an answer that says nothing, or says it in
// HTML.
func refusalOf(refusal []byte) string {
	text := strings.TrimSpace(string(refusal))
	var answer struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
		Detail  json.RawMessage `json:"detail"`
	}
	if json.Unmarshal(refusal, &answer) == nil {
		var inner struct {
			Message string `json:"message"`
		}
		var plain string
		switch {
		case json.Unmarshal(answer.Error, &inner) == nil && inner.Message != "":
			text = inner.Message
		case json.Unmarshal(answer.Error, &plain) == nil && plain != "":
			text = plain
		case answer.Message != "":
			text = answer.Message
		case json.Unmarshal(answer.Detail, &plain) == nil && plain != "":
			text = plain
		default:
			text = ""
		}
	} else if strings.HasPrefix(text, "<") {
		text = ""
	}
	return firstLineOf(text)
}

// firstLineOf returns the first line of what an endpoint said, without
// control characters, cut to maxSaid characters.
func firstLineOf(text string) string {
	text, _, _ = strings.Cut(strings.TrimSpace(text), "\n")
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.TrimSpace(text))
	if runes := []rune(text); len(runes) > maxSaid {
		text = string(runes[:maxSaid-1]) + "…"
	}
	return text
}

// unreached says why the endpoint, which what names, was not reached.
func unreached(ctx context.Context, err error, what string) string {
	var unknownName *net.DNSError
	var unknownAuthority x509.UnknownAuthorityError
	var invalidCertificate x509.CertificateInvalidError
	var otherHost x509.HostnameError
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return what + " did not answer in " + checkWait.String()
	case outbound.Refused(err):
		return what + "'s address is not one that the Supervisor reaches"
	case errors.As(err, &unknownName):
		return what + "'s host name is not found"
	case errors.Is(err, syscall.ECONNREFUSED):
		return what + " refused the connection"
	case errors.As(err, &unknownAuthority), errors.As(err, &invalidCertificate), errors.As(err, &otherHost):
		return what + "'s TLS certificate is not trusted"
	}
	slog.InfoContext(ctx, "reach an endpoint", "error", err)
	return what + " cannot be reached"
}

// callersToken returns the bearer token of the request, for an endpoint at
// the address that takes the users' tokens: only if a person sent the
// request, and the installation sends the users' tokens to the address.
func (a *api) callersToken(r *http.Request, address string) (string, bool) {
	token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if callerOf(r.Context()).person == nil || !bearer || token == "" || a.userTokens(address) != nil {
		return "", false
	}
	return token, true
}

// open returns the value in plain text: as it is, opened for the place where
// it was sealed, or read from the secret store of the space.
func (a *api) open(ctx context.Context, value store.Credential, place, space string) (string, error) {
	switch {
	case value.Ref != "":
		return a.secrets.Stores.Value(ctx, space, value.Ref)
	case len(value.Sealed) == 0:
		return value.Plain, nil
	case a.secrets.Keys == nil:
		return "", errors.New("a value is sealed, and the installation has no encryption key")
	}
	return a.secrets.Keys.Open(value.Sealed, place)
}
