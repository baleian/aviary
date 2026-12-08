// Package app tests the server of the app's image: nginx with the image's
// configuration, which `make app-test-server` starts once in front of an API
// and once alone. The tests act as the browser and the API.
package app

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// The servers: one passes API requests on, and one has no API.
const (
	fronting = "http://fronting:8080"
	alone    = "http://alone:8080"
)

// patience is how long a test waits for a server.
const patience = 30 * time.Second

// behind is the API behind the server.
var behind = &api{}

// api answers the requests that the server passes on with answer, and
// records what it got of each.
type api struct {
	mu     sync.Mutex
	asked  []asked
	answer http.HandlerFunc
}

// asked is a request that the API got.
type asked struct {
	method, host, path, authorization string
}

func (a *api) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	a.asked = append(a.asked, asked{r.Method, r.Host, r.URL.RequestURI(), r.Header.Get("Authorization")})
	answer := a.answer
	a.mu.Unlock()
	if answer == nil {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"kind": "anyone", "admin": true}`)
		return
	}
	answer(w, r)
}

// answers has the API answer with answer until the test ends, and forget
// what it got before.
func (a *api) answers(t *testing.T, answer http.HandlerFunc) {
	t.Helper()
	a.mu.Lock()
	a.asked, a.answer = nil, answer
	a.mu.Unlock()
	t.Cleanup(func() {
		a.mu.Lock()
		a.answer = nil
		a.mu.Unlock()
	})
}

func (a *api) got() []asked {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]asked(nil), a.asked...)
}

func TestMain(m *testing.M) {
	if os.Getenv("AVIARY_TEST_APP") == "" {
		fmt.Fprintln(os.Stderr, "AVIARY_TEST_APP is not set: run the tests with `make app-test-server`")
		os.Exit(1)
	}
	listener, err := net.Listen("tcp", ":8080")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	go http.Serve(listener, behind)
	// The server in front of the API starts once it can resolve the API.
	deadline := time.Now().Add(patience)
	for _, server := range []string{fronting, alone} {
		for {
			response, err := http.Get(server + "/healthz")
			if err == nil {
				response.Body.Close()
				if response.StatusCode == http.StatusNoContent {
					break
				}
			}
			if time.Now().After(deadline) {
				fmt.Fprintf(os.Stderr, "%s is not ready: %v\n", server, err)
				os.Exit(1)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	os.Exit(m.Run())
}

// get sends a GET request with headers, given as names and values in turn,
// and returns the response and its body.
func get(t *testing.T, url string, headers ...string) (*http.Response, string) {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		request.Header.Set(headers[i], headers[i+1])
	}
	response, err := http.DefaultTransport.RoundTrip(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response, string(body)
}

// The app's page is served at every path that is not a file, with headers
// that restrict what it loads, and is revalidated on every load.
func TestServesTheApp(t *testing.T) {
	for _, path := range []string{"/", "/s/default/chat/0193a8b0", "/settings/appearance"} {
		response, body := get(t, fronting+path)
		if response.StatusCode != http.StatusOK || !strings.Contains(body, "<title>the app</title>") {
			t.Errorf("GET %s = %d %q, want the app's page", path, response.StatusCode, body)
		}
		if policy := response.Header.Get("Content-Security-Policy"); !strings.Contains(policy, "default-src 'self'") ||
			!strings.Contains(policy, "frame-ancestors 'none'") {
			t.Errorf("GET %s: Content-Security-Policy = %q", path, policy)
		}
		if response.Header.Get("X-Content-Type-Options") != "nosniff" || response.Header.Get("Referrer-Policy") != "no-referrer" {
			t.Errorf("GET %s: headers = %v", path, response.Header)
		}
		if cached := response.Header.Get("Cache-Control"); cached != "no-cache" {
			t.Errorf("GET %s: Cache-Control = %q, want no-cache", path, cached)
		}
	}
}

// The files of a build, whose names change with their contents, are kept by
// the browser, and compressed for it.
func TestServesTheFilesOfABuild(t *testing.T) {
	response, _ := get(t, fronting+"/assets/app.js", "Accept-Encoding", "gzip")
	if response.StatusCode != http.StatusOK || response.Header.Get("Content-Encoding") != "gzip" ||
		!strings.Contains(response.Header.Get("Cache-Control"), "max-age=31536000") {
		t.Errorf("GET /assets/app.js = %d, headers %v", response.StatusCode, response.Header)
	}
	if response, _ := get(t, fronting+"/assets/gone.js"); response.StatusCode != http.StatusNotFound {
		t.Errorf("GET of a file that the build does not have = %d, want 404", response.StatusCode)
	}
}

// The app is told the client that the environment names, or none.
func TestTellsTheAppItsClient(t *testing.T) {
	if response, body := get(t, fronting+"/config.json"); response.StatusCode != http.StatusOK ||
		strings.TrimSpace(body) != `{"client_id": "aviary-app"}` || response.Header.Get("Cache-Control") != "no-cache" {
		t.Errorf("GET /config.json = %d %q, Cache-Control %q", response.StatusCode, body, response.Header.Get("Cache-Control"))
	}
	if _, body := get(t, alone+"/config.json"); strings.TrimSpace(body) != `{"client_id": ""}` {
		t.Errorf("GET /config.json without a client = %q", body)
	}
}

// The requests under /v1 and /a2a reach the API as they came, with the host
// that the browser named, and no others do.
func TestPassesTheAPIOn(t *testing.T) {
	behind.answers(t, nil)
	if response, body := get(t, fronting+"/v1/sessions?limit=2&mine=true", "Authorization", "Bearer a-token"); response.StatusCode != http.StatusOK ||
		!strings.Contains(body, `"admin": true`) {
		t.Errorf("GET /v1/sessions = %d %q", response.StatusCode, body)
	}
	get(t, fronting+"/a2a/agents/a1/.well-known/agent-card.json")
	get(t, fronting+"/v2/sessions")
	get(t, fronting+"/v1")
	want := []asked{
		{"GET", "fronting:8080", "/v1/sessions?limit=2&mine=true", "Bearer a-token"},
		{"GET", "fronting:8080", "/a2a/agents/a1/.well-known/agent-card.json", ""},
	}
	got := behind.got()
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("the API got %+v, want %+v", got, want)
	}
}

// Without an API the server answers that it has none.
func TestHasNoAPIAlone(t *testing.T) {
	behind.answers(t, nil)
	if response, _ := get(t, alone+"/v1/me"); response.StatusCode != http.StatusNotFound {
		t.Errorf("GET /v1/me without an API = %d, want 404", response.StatusCode)
	}
	if got := behind.got(); len(got) != 0 {
		t.Errorf("the API got %+v from the server that has none", got)
	}
}

// An event stream reaches the browser as the API sends it, and not when
// the stream ends.
func TestPassesAnEventStreamOnAsItComes(t *testing.T) {
	more := make(chan struct{})
	behind.answers(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		for _, event := range []string{"first", "second"} {
			select {
			case <-more:
			case <-r.Context().Done():
				return
			}
			io.WriteString(w, "data: "+event+"\n\n")
			w.(http.Flusher).Flush()
		}
		<-r.Context().Done()
	})
	stream, err := http.Get(fronting + "/v1/spaces/default/events")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	if stream.StatusCode != http.StatusOK || stream.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream = %d (%s)", stream.StatusCode, stream.Header.Get("Content-Type"))
	}
	lines := bufio.NewReader(stream.Body)
	for _, event := range []string{"first", "second"} {
		more <- struct{}{}
		read := make(chan error, 1)
		go func() {
			for {
				line, err := lines.ReadString('\n')
				if err != nil || line == "data: "+event+"\n" {
					read <- err
					return
				}
			}
		}()
		select {
		case err := <-read:
			if err != nil {
				t.Fatalf("the stream ended before %s: %v", event, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("the event %s did not come while the stream was open", event)
		}
	}
}

// A WebSocket, as a terminal opens one, reaches the API, which takes it
// from a page of the server's own address, and passes messages both ways.
func TestPassesAWebSocketOn(t *testing.T) {
	behind.answers(t, func(w http.ResponseWriter, r *http.Request) {
		// Accept refuses an origin that is not the request's host.
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"v5.channel.k8s.io"}})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		for {
			kind, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			if conn.Write(r.Context(), kind, append([]byte("echo "), data...)) != nil {
				return
			}
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dial := func(origin string) (*websocket.Conn, error) {
		conn, answer, err := websocket.Dial(ctx, fronting+"/v1/sessions/s1/exec?tty=true", &websocket.DialOptions{
			Subprotocols: []string{"v5.channel.k8s.io"},
			HTTPHeader:   http.Header{"Origin": {origin}},
		})
		if answer != nil && answer.Body != nil {
			answer.Body.Close()
		}
		return conn, err
	}
	conn, err := dial(fronting)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if conn.Subprotocol() != "v5.channel.k8s.io" {
		t.Errorf("the WebSocket speaks %q", conn.Subprotocol())
	}
	if err := conn.Write(ctx, websocket.MessageBinary, []byte("ls")); err != nil {
		t.Fatal(err)
	}
	if _, data, err := conn.Read(ctx); err != nil || string(data) != "echo ls" {
		t.Errorf("read %q, %v; want the API's echo", data, err)
	}
	// A page of another site opens none.
	if other, err := dial("https://elsewhere.example.com"); err == nil {
		other.CloseNow()
		t.Error("a WebSocket from another origin was opened")
	}
}
