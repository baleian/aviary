package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/sandbox"
)

// atLocalhost returns the URL of a test server at the local host, which the
// installation of the tests takes.
func atLocalhost(server *httptest.Server) string {
	return strings.Replace(server.URL, "127.0.0.1", "localhost", 1)
}

// gone returns a URL at the local host where nothing listens. Port 1 is never
// handed out as a free port, so no other test's server can take it, as one
// can take the port of a server that has closed.
func gone() string {
	return "http://localhost:1"
}

// checking returns a Supervisor whose installation takes URLs at the local
// host, where the tests' endpoints are, and lets sandboxes reach it at the
// ports of the URLs, and a function that checks with it.
func checking(t *testing.T, path string, at ...string) (*supervisor, func(body string) v1.Check) {
	s := install(t, func(c *driver.Config) {
		c.Localhost = "host.example.com"
		for _, address := range at {
			parsed, err := url.Parse(address)
			if err != nil {
				t.Fatal(err)
			}
			port, err := strconv.Atoi(parsed.Port())
			if err != nil {
				t.Fatal(err)
			}
			c.Hosts = append(c.Hosts, sandbox.Host{Name: c.Localhost, Port: port})
		}
	}).supervisor()
	return s, func(body string) v1.Check {
		t.Helper()
		var checked v1.Check
		if status := s.request("POST", path, body, &checked); status != http.StatusOK {
			t.Fatalf("POST %s %s: status %d", path, body, status)
		}
		return checked
	}
}

// A check of a provider tells whether its endpoint answered, whatever it
// answered, and the models that it listed, asked with the key and the
// headers that a request gives or that a kept provider has. It keeps
// nothing.
func TestCheckingAProvider(t *testing.T) {
	t.Parallel()
	asked := make(chan http.Header, 4)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			select {
			case asked <- r.Header.Clone():
			default:
			}
			_, _ = w.Write([]byte(`{"object": "list", "data": [{"id": "small"}, {"id": "big"}, {"id": "small"}]}`))
		case "/refusing/models":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error": {"message": "invalid key", "type": "invalid_request_error"}}`))
		default:
			_, _ = w.Write([]byte(`<html>models</html>`))
		}
	}))
	t.Cleanup(endpoint.Close)
	away := gone()
	s, check := checking(t, "/v1/providers/check", atLocalhost(endpoint), away)
	provider := func(path string) string {
		return `{"name": "models", "url": "` + atLocalhost(endpoint) + path + `", "api_key": {"secret": {"value": "sk-1"}},
			"headers": [{"name": "x-team", "value": "a"}]}`
	}
	asks := func(key string) {
		t.Helper()
		select {
		case header := <-asked:
			if header.Get("Authorization") != "Bearer "+key || header.Get("X-Team") != "a" {
				t.Errorf("the endpoint was asked with %v", header)
			}
		default:
			t.Error("the endpoint was not asked")
		}
	}
	if checked := check(provider("/v1")); !checked.Reached || checked.Status != http.StatusOK || !slices.Equal(checked.Models, []string{"big", "small"}) {
		t.Errorf("the check = %+v", checked)
	}
	asks("sk-1")
	var listed v1.Providers
	if s.request("GET", "/v1/providers", "", &listed); len(listed.Providers) != 0 {
		t.Errorf("a check kept the provider: %+v", listed.Providers)
	}

	// A kept provider is checked with the key that it keeps.
	var created v1.Provider
	if status := s.request("POST", "/v1/providers", provider("/v1"), &created); status != http.StatusCreated {
		t.Fatalf("POST /v1/providers: status %d", status)
	}
	kept, _ := json.Marshal(created)
	if checked := check(string(kept)); !checked.Reached || len(checked.Models) != 2 {
		t.Errorf("the check of a kept provider = %+v", checked)
	}
	asks("sk-1")

	for body, want := range map[string]v1.Check{
		provider("/refusing"):                     {Reached: true, Status: http.StatusUnauthorized, Reason: "the provider answered 401 Unauthorized to its list of models", Message: "invalid key"},
		provider("/html"):                         {Reached: true, Status: http.StatusOK, Reason: "the provider's answer is not a list of models"},
		`{"name": "gone", "url": "` + away + `"}`: {Reason: "the provider refused the connection"},
	} {
		if checked := check(body); !reflect.DeepEqual(checked, want) {
			t.Errorf("the check of %s = %+v, want %+v", body, checked, want)
		}
	}
}

// toolInput is the input of the tests' MCP tools.
type toolInput struct {
	Query string `json:"query"`
}

// A check of an MCP server tells whether it answered, and the tools that it
// listed, asked with the server's headers as a harness asks. A server over
// stdio is not checked.
func TestCheckingAnMcpServer(t *testing.T) {
	t.Parallel()
	tools := mcp.NewServer(&mcp.Implementation{Name: "tools", Version: "1.0"}, nil)
	for _, name := range []string{"search", "fetch"} {
		mcp.AddTool(tools, &mcp.Tool{Name: name}, func(context.Context, *mcp.CallToolRequest, toolInput) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{}, nil, nil
		})
	}
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return tools }, nil)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mcp-key" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error": "missing token"}`))
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(endpoint.Close)
	// A gateway whose servers all fail answers the list with an error.
	failing := mcp.NewServer(&mcp.Implementation{Name: "gateway", Version: "1.0"}, nil)
	failing.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
			if method == "tools/list" {
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "Every MCP server in scope failed to list tools"}
			}
			return next(ctx, method, request)
		}
	})
	gateway := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return failing }, nil))
	t.Cleanup(gateway.Close)
	away := gone()
	s, check := checking(t, "/v1/mcp-servers/check", atLocalhost(endpoint), atLocalhost(gateway), away)
	server := func(url, key string) string {
		return `{"name": "tools", "transport": "http", "url": "` + url + `",
			"headers": [{"name": "authorization", "secret": {"value": "Bearer ` + key + `"}}]}`
	}
	if checked := check(server(atLocalhost(endpoint), "mcp-key")); !checked.Reached || checked.Status != http.StatusOK ||
		!slices.Equal(checked.Tools, []string{"fetch", "search"}) {
		t.Errorf("the check = %+v", checked)
	}
	for body, want := range map[string]v1.Check{
		server(atLocalhost(endpoint), "wrong"): {Reached: true, Status: http.StatusUnauthorized, Reason: "the server answered 401 Unauthorized", Message: "missing token"},
		server(away, "mcp-key"):                {Reason: "the server refused the connection"},
		server(atLocalhost(gateway), "mcp-key"): {Reached: true, Status: http.StatusOK, Reason: "the server answered with an error",
			Message: "Every MCP server in scope failed to list tools"},
	} {
		if checked := check(body); !reflect.DeepEqual(checked, want) {
			t.Errorf("the check of %s = %+v, want %+v", body, checked, want)
		}
	}
	if code := s.refused(http.StatusBadRequest, "POST", "/v1/mcp-servers/check", `{"name": "local", "transport": "stdio", "command": "uvx"}`); code != "invalid_request" {
		t.Errorf("a check of a server over stdio: %s, want invalid_request", code)
	}
}
