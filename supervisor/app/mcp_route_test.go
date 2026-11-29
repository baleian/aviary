package app

import (
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"testing"

	"aviary/supervisor/internal/credentials"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/sandbox/runnertest"
)

// A harness reaches the MCP servers that its session has on at their URLs,
// with their headers. It gets a placeholder for each secret, and a request
// that names its server gets the server's headers from the egress gateway
// while the session has the server on.
func TestRequestsToTheMcpServersOfASession(t *testing.T) {
	t.Parallel()
	aviary := install(t)
	s := aviary.supervisor()
	project, other := s.project(), s.project()
	servers := "/v1/projects/" + project + "/mcp-servers"
	tracker := s.create(servers, `{"slug": "tracker", "url": "https://tracker.example.com/mcp", "transport": "http",
		"headers": [{"name": "authorization", "secret": {"value": "Bearer t0ken"}}, {"name": "x-team", "value": "a team"}]}`)
	docs := s.create(servers, `{"slug": "docs", "url": "http://docs.example.com:8080/sse", "transport": "sse"}`)
	theirs := s.server(other, "theirs")
	agent := s.agent(project, `{"harness": "opencode", "mcp_servers": ["`+tracker+`"]}`)
	session := s.create("/v1/agents/"+agent+"/sessions", "")
	runner := aviary.given(s.send(session, "hello").ID)
	want := []runnertest.McpServer{{ID: tracker, Name: "tracker", Transport: "http", URL: "https://tracker.example.com/mcp",
		Headers: []runnertest.McpHeader{{Name: "authorization", Value: credentials.Placeholder}, {Name: "x-team", Value: "a team"}, {Name: credentials.ServerHeader, Value: tracker}}}}
	if !reflect.DeepEqual(runner.McpServers, want) {
		t.Errorf("MCP servers of the turn = %+v, want %+v", runner.McpServers, want)
	}
	egress := aviary.made(runner.Sandbox).Egress
	if !slices.Equal(egress.Read, []sandbox.Host{{TLS: true, Name: "tracker.example.com", Port: 443}}) || len(egress.Secrets) != 1 || len(egress.Hosts) != 0 {
		t.Errorf("egress = %+v, want the key of the provider, and the requests to the server read", egress)
	}
	const mitm, cleartext = "egress_tls_mitm", "egress_cleartext"
	headers := asked{set: map[string]string{"authorization": "Bearer t0ken", "x-team": "a team"}, removed: []string{credentials.ServerHeader}}
	if got := s.mcp(runner.Sandbox, mitm, "tracker.example.com", 443, tracker); !reflect.DeepEqual(got, headers) {
		t.Errorf("the headers of the server = %+v, want %+v", got, headers)
	}
	// On the CONNECT leg the gateway reads no request.
	if got := s.mcp(runner.Sandbox, "egress", "tracker.example.com", 443, tracker); !reflect.DeepEqual(got, asked{set: map[string]string{}}) {
		t.Errorf("on the CONNECT leg = %+v, want nothing changed", got)
	}

	// Requests that name a server that the session does not have on, or no
	// server, are refused.
	const off = "the MCP server is not on in the session"
	for name, server := range map[string]string{"a server that is off": docs, "a server of another project": theirs} {
		if got := s.mcp(runner.Sandbox, cleartext, "docs.example.com", 8080, server); got.status != http.StatusForbidden || got.body != off {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if got := s.mcp(runner.Sandbox, mitm, "tracker.example.com", 443, "tracker"); got.status != http.StatusForbidden || got.body != credentials.ServerHeader+" does not name an MCP server" {
		t.Errorf("a request that names no server: %+v", got)
	}
	if status, _ := s.request("PUT", "/v1/sessions/"+session+"/mcp-servers/"+docs, `{"enabled": true}`, nil); status != http.StatusOK {
		t.Fatalf("turn the server on: status %d", status)
	}
	if got := s.mcp(runner.Sandbox, cleartext, "docs.example.com", 8080, docs); !reflect.DeepEqual(got, asked{set: map[string]string{}, removed: []string{credentials.ServerHeader}}) {
		t.Errorf("a server without headers: %+v", got)
	}
	// A request gets a server's headers only at the server's scheme, host and
	// port.
	const elsewhere = "the request is for another endpoint than the MCP server's"
	for name, to := range map[string]struct {
		chain, host string
		port        int
	}{
		"another host": {mitm, "tracker.example.com", 443}, "another port": {cleartext, "docs.example.com", 80}, "another scheme": {mitm, "docs.example.com", 8080},
	} {
		if got := s.mcp(runner.Sandbox, to.chain, to.host, to.port, docs); got.status != http.StatusForbidden || got.body != elsewhere {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// A server that is replaced gets its new headers while its URL keeps its
	// scheme, host and port, and none from this turn's requests after it
	// moves to another endpoint.
	replace := func(url, token string) {
		t.Helper()
		body := `{"url": "` + url + `", "transport": "http", "headers": [{"name": "authorization", "secret": {"value": "Bearer ` + token + `"}}]}`
		if status, _ := s.request("PUT", "/v1/mcp-servers/"+tracker, body, nil); status != http.StatusOK {
			t.Fatalf("PUT server: status %d", status)
		}
	}
	replace("https://tracker.example.com/v2/mcp", "n3w")
	if got := s.mcp(runner.Sandbox, mitm, "tracker.example.com", 443, tracker); got.set["authorization"] != "Bearer n3w" || len(got.set) != 1 {
		t.Errorf("the headers of the replaced server = %+v", got)
	}
	replace("https://issues.example.com/mcp", "m0ved")
	if got := s.mcp(runner.Sandbox, mitm, "tracker.example.com", 443, tracker); got.status != http.StatusForbidden || got.body != elsewhere {
		t.Errorf("a server at another endpoint: %+v", got)
	}
	// A server that the session turns off gets no headers from then on, in
	// the same turn.
	replace("https://tracker.example.com/mcp", "t0ken")
	if status, _ := s.request("PUT", "/v1/sessions/"+session+"/mcp-servers/"+tracker, `{"enabled": false}`, nil); status != http.StatusOK {
		t.Fatalf("turn the server off: status %d", status)
	}
	if got := s.mcp(runner.Sandbox, mitm, "tracker.example.com", 443, tracker); got.status != http.StatusForbidden || got.body != off {
		t.Errorf("a server that was turned off: %+v", got)
	}

	// The next turn has the servers that the session has on by then. The
	// runner names those that its harness does not support, and the turn
	// keeps them.
	runner.report(started("harness-session"))
	runner.report(finished("end_turn", nil))
	again := s.send(session, "again")
	next := aviary.given(again.ID)
	if want := []runnertest.McpServer{{ID: docs, Name: "docs", Transport: "sse", URL: "http://docs.example.com:8080/sse"}}; !reflect.DeepEqual(next.McpServers, want) {
		t.Errorf("MCP servers of the next turn = %+v, want %+v", next.McpServers, want)
	}
	if hosts := aviary.made(next.Sandbox).Egress.Hosts; !slices.Equal(hosts, []sandbox.Host{{Name: "docs.example.com", Port: 8080}}) {
		t.Errorf("hosts of the next turn = %+v, want the server's", hosts)
	}
	unsupported := map[string]any{"servers": []map[string]string{{"id": docs, "name": "docs", "transport": "sse"}}}
	next.report(started("harness-session"))
	next.report(message{"mcp.unsupported", unsupported})
	next.report(finished("end_turn", nil))
	said, err := json.Marshal(items(t, s.turn(again.ID)))
	if want := `[{"servers":[{"id":"` + docs + `","name":"docs","transport":"sse"}],"type":"mcp_unsupported"}]`; err != nil || string(said) != want {
		t.Errorf("items of the next turn = %s, want %s", said, want)
	}
}

// MCP servers at one URL, behind a gateway of MCP servers, are told apart by
// the requests that name them: each request gets the headers of its server.
func TestMcpServersAtOneUrl(t *testing.T) {
	t.Parallel()
	aviary := install(t)
	s := aviary.supervisor()
	project := s.project()
	server := func(slug, token, base string) string {
		return s.create("/v1/projects/"+project+"/mcp-servers", `{"slug": "`+slug+`", "url": "http://mcp-gateway.example.com/grafana", "transport": "http",
			"headers": [{"name": "authorization", "secret": {"value": "Bearer `+token+`"}}, {"name": "x-base-url", "value": "`+base+`"}]}`)
	}
	prod, dev := server("grafana-prod", "pr0d", "https://grafana.example.com"), server("grafana-dev", "d3v", "https://grafana-dev.example.com")
	agent := s.agent(project, `{"harness": "codex", "mcp_servers": ["`+prod+`", "`+dev+`"]}`)
	runner := aviary.given(s.send(s.create("/v1/agents/"+agent+"/sessions", ""), "hello").ID)
	if len(runner.McpServers) != 2 {
		t.Fatalf("MCP servers of the turn = %+v, want both", runner.McpServers)
	}
	for id, want := range map[string]map[string]string{
		prod: {"authorization": "Bearer pr0d", "x-base-url": "https://grafana.example.com"},
		dev:  {"authorization": "Bearer d3v", "x-base-url": "https://grafana-dev.example.com"},
	} {
		if got := s.mcp(runner.Sandbox, "egress_cleartext", "mcp-gateway.example.com", 80, id); !reflect.DeepEqual(got.set, want) {
			t.Errorf("headers of the request that names %s = %+v, want %v", id, got, want)
		}
	}
}
