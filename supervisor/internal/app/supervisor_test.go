package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"iter"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	credprovider "go.ate.dev/substrate/api/credprovider/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/api"
	"aviary/supervisor/internal/auth"
	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/events"
	memorylog "aviary/supervisor/internal/events/memory"
	"aviary/supervisor/internal/objects/objectstest"
	"aviary/supervisor/internal/outbound"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/sandbox/sandboxtest"
	"aviary/supervisor/internal/secret"
	"aviary/supervisor/internal/secret/secrettest"
	"aviary/supervisor/internal/spaces"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
	"aviary/supervisor/internal/vault"
)

// The tests of this package run whole Supervisors through serveOn, with a
// database of their own, an event log in memory and fake sandboxes in which
// nothing runs. A test plays the runner of each turn.

// atespace holds the sandboxes of the tests.
const atespace = "aviary"

// patience bounds waits for the Supervisor.
const patience = 10 * time.Second

// httpClient sends the requests of the tests. It has a transport of its own:
// closing an httptest.Server, as the fake sandboxes do, closes the idle
// connections of the default transport, which can break a request on it
// whose response has no body.
var httpClient = &http.Client{Transport: http.DefaultTransport.(*http.Transport).Clone()}

func TestMain(m *testing.M) {
	handover = 100 * time.Millisecond
	os.Exit(m.Run())
}

// installation is what the Supervisors of a test share.
type installation struct {
	t         *testing.T
	database  string
	store     *store.Store
	log       events.Log
	retention time.Duration
	service   *sandboxtest.Service
	// objects is the object storage of the installation.
	objects *objectstest.Server
	config  driver.Config
	// address is where clients reach the API, if a test says.
	address string
	// tokens checks the tokens of sandboxes, if a test lets sandboxes call
	// the API.
	tokens *auth.Sandboxes
	// declared holds the Space resources, if a test declares spaces.
	declared *declared
	// people checks the tokens of people, if a test has callers sign in,
	// admins match the administrators, and defaultSpace has the roles of the
	// default space.
	people       *auth.People
	admins       []auth.Rule
	defaultSpace auth.Roles
	// keys seal the secrets that the API takes, unless a test takes them
	// away.
	keys *secret.Keys
	// userTokenHosts are the hosts that may get the users' tokens.
	userTokenHosts []sandbox.Host
	// cli is the client of command-line tools, if a test names one.
	cli *v1.AuthClient
	// defaultStore is the secret store of the default space, if a test
	// gives it one.
	defaultStore *vault.Store
}

// install returns an installation without Supervisors, with the harnesses
// opencode and codex. changes modify the default driver config.
func install(t *testing.T, changes ...func(*driver.Config)) *installation {
	t.Helper()
	database := storetest.New(t)
	kept := objectstest.New(t)
	config := driver.Config{
		Harnesses: map[string]sandbox.Harness{
			"opencode": {Image: "registry.example.com/harness-opencode@sha256:0123"},
			"codex":    {Image: "registry.example.com/harness-codex@sha256:4567"},
		},
		Hosts:           []sandbox.Host{{TLS: true, Name: "*", Port: 443}},
		MaxStartup:      time.Minute,
		MaxTurn:         time.Hour,
		MaxQueueWait:    time.Minute,
		MaxQueuedTurns:  100,
		MaxMessageBytes: 1 << 20,
		MaxFileBytes:    1 << 20,
		UnnamedFile:     time.Hour,
		Objects:         kept.Store(t, "s3://aviary/"),
		Sweep:           50 * time.Millisecond,

		MaxQueuedTurnsPerSender: 100, MaxActiveSessionsPerSender: 10,
	}
	for _, change := range changes {
		change(&config)
	}
	// Requests have a single place among so few connections. One that used the
	// pool with a transaction open would wait for itself.
	few := storetest.Open(t, database+"?pool_max_conns=3")
	return &installation{
		t: t, database: database, store: few, log: memorylog.New(), retention: time.Hour,
		service: sandboxtest.New(t), objects: kept, config: config, keys: secrettest.Keys(t),
	}
}

// supervisor is a running Supervisor and its clients.
type supervisor struct {
	*installation
	api, metrics string
	// gateway asks for secrets as the egress gateway does, and processor
	// asks whom a sandbox's connection is for.
	gateway   credprovider.CredentialProviderClient
	processor extprocv3.ExternalProcessorClient
	// stop cancels the Supervisor's context, as SIGTERM does, and waits for
	// it to return.
	stop func()
}

func (i *installation) listen() ports {
	i.t.Helper()
	listen := func() net.Listener {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			i.t.Fatal(err)
		}
		i.t.Cleanup(func() { listener.Close() })
		return listener
	}
	return ports{api: listen(), gateway: listen(), metrics: listen()}
}

func (i *installation) start(on ports, service sandboxes) (*supervisor, context.CancelFunc, <-chan error) {
	i.t.Helper()
	connection, err := grpc.NewClient(on.gateway.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		i.t.Fatal(err)
	}
	i.t.Cleanup(func() { connection.Close() })
	s := &supervisor{
		installation: i,
		api:          "http://" + on.api.Addr().String(),
		metrics:      "http://" + on.metrics.Addr().String(),
		gateway:      credprovider.NewCredentialProviderClient(connection),
		processor:    extprocv3.NewExternalProcessorClient(connection),
	}
	ctx, stop := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	ev := events.New(i.log, i.retention)
	go func() {
		callers := api.Callers{
			Sandboxes: i.tokens, Atespace: atespace, People: i.people, Admins: i.admins, DefaultSpace: i.defaultSpace,
			NameClaim: "preferred_username", UserTokenHosts: i.userTokenHosts, CLI: i.cli,
		}
		space := spaces.Spec{Roles: i.defaultSpace}
		if i.defaultStore != nil {
			space.SecretProvider = &spaces.SecretProvider{Vault: i.defaultStore}
		}
		// The tests' model providers are on the loopback address, which the
		// installation's client refuses.
		reach := outbound.Through("", http.DefaultTransport)
		stopped <- runServer(ctx, handover, func(ctx context.Context, stop context.CancelCauseFunc) error {
			return serveOn(ctx, stop, on, i.store, ev, service, i.config, i.address, nil, callers, i.declared, i.keys, space, reach)
		})
	}()
	return s, stop, stopped
}

// supervisor starts a Supervisor of the installation.
func (i *installation) supervisor() *supervisor {
	i.t.Helper()
	return i.supervisorOn(i.listen())
}

func (i *installation) supervisorOn(on ports) *supervisor {
	i.t.Helper()
	s, stop, stopped := i.start(on, i.service)
	s.stop = sync.OnceFunc(func() {
		stop()
		select {
		case err := <-stopped:
			if err != nil {
				i.t.Errorf("serveOn: %v", err)
			}
		case <-time.After(patience):
			i.t.Error("the Supervisor did not stop")
		}
	})
	i.t.Cleanup(s.stop)
	return s
}

// eventually polls holds until it returns true, and fails the test with what
// if that takes longer than patience.
func eventually(t *testing.T, what string, holds func() bool) {
	t.Helper()
	eventuallyWithin(t, patience, what, holds)
}

// eventuallyWithin is eventually for what takes longer than the rest.
func eventuallyWithin(t *testing.T, limit time.Duration, what string, holds func() bool) {
	t.Helper()
	for deadline := time.Now().Add(limit); !holds(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
	}
}

// The API under /v1.

// request sends an API request, with body as JSON unless it is empty, and
// returns the response's status. If into is not nil, it decodes the
// response's body into it.
func (s *supervisor) request(method, path, body string, into any) int {
	s.t.Helper()
	request, err := http.NewRequest(method, s.api+path, strings.NewReader(body))
	if err != nil {
		s.t.Fatal(err)
	}
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := httpClient.Do(request)
	if err != nil {
		s.t.Fatal(err)
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(response.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	if into != nil {
		if err := json.Unmarshal(answer, into); err != nil {
			s.t.Fatalf("%s %s: decode response %d %s: %v", method, path, response.StatusCode, answer, err)
		}
	}
	return response.StatusCode
}

// exposes reports whether the Supervisor's metrics have each of the lines.
func (s *supervisor) exposes(lines ...string) bool {
	s.t.Helper()
	told := s.exposed()
	for _, line := range lines {
		if !strings.Contains(told, "\n"+line+"\n") {
			return false
		}
	}
	return true
}

func (s *supervisor) exposed() string {
	s.t.Helper()
	response, err := httpClient.Get(s.metrics + "/metrics")
	if err != nil {
		s.t.Fatal(err)
	}
	defer response.Body.Close()
	told, err := io.ReadAll(response.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	return string(told)
}

// refusal is the body of a response that refuses a request.
type refusal struct {
	Code, Message string
}

// refused sends a request that the API must refuse with the status, and
// returns the code of the refusal.
func (s *supervisor) refused(status int, method, path, body string) string {
	s.t.Helper()
	var refused refusal
	if got := s.request(method, path, body, &refused); got != status {
		s.t.Fatalf("%s %s %s: status %d %+v, want %d", method, path, body, got, refused, status)
	}
	return refused.Code
}

// create creates a resource and returns its ID.
func (s *supervisor) create(path, body string) string {
	s.t.Helper()
	var created struct{ ID string }
	if status := s.request("POST", path, body, &created); status != http.StatusCreated {
		s.t.Fatalf("POST %s %s: status %d, want 201", path, body, status)
	}
	return created.ID
}

// provider creates a provider with a key and returns its ID.
func (s *supervisor) provider() string {
	s.t.Helper()
	return s.create("/v1/providers", `{"name": "models", "url": "https://models.example.com/v1", "api_key": {"secret": {"value": "sk-a-key"}}}`)
}

// agent creates an OpenCode agent with a-model of a new provider, and returns
// its ID. fields are more fields of the agent, as JSON members, which may
// replace those.
func (s *supervisor) agent(fields ...string) string {
	s.t.Helper()
	body := `{"name": "an agent", "harness": "opencode", "model": "a-model", "provider": "` + s.provider() + `"`
	for _, field := range fields {
		body += ", " + field
	}
	return s.create("/v1/agents", body+"}")
}

// A2A.

// bindings are the protocol bindings at which the agents are served.
var bindings = []a2a.TransportProtocol{a2a.TransportProtocolJSONRPC, a2a.TransportProtocolHTTPJSON}

// asking sends requests that ask for A2A extensions, by their URIs.
type asking struct {
	extensions string
	next       http.RoundTripper
}

func (a asking) RoundTrip(request *http.Request) (*http.Response, error) {
	request = request.Clone(request.Context())
	request.Header.Set("A2A-Extensions", a.extensions)
	return a.next.RoundTrip(request)
}

// remote returns an A2A client of the agent over the binding, which asks for
// the extensions, if any.
func (s *supervisor) remote(agent string, binding a2a.TransportProtocol, extensions ...string) *a2aclient.Client {
	s.t.Helper()
	return s.remoteVia(agent, binding, httpClient.Transport, extensions...)
}

func (s *supervisor) remoteVia(agent string, binding a2a.TransportProtocol, transport http.RoundTripper, extensions ...string) *a2aclient.Client {
	s.t.Helper()
	client := &http.Client{Transport: transport}
	if len(extensions) > 0 {
		client.Transport = asking{strings.Join(extensions, ", "), client.Transport}
	}
	served := []*a2a.AgentInterface{a2a.NewAgentInterface(s.api+"/a2a/agents/"+agent, binding)}
	remote, err := a2aclient.NewFromEndpoints(context.Background(), served,
		a2aclient.WithJSONRPCTransport(client), a2aclient.WithRESTTransport(client))
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { remote.Destroy() })
	return remote
}

// saying returns a message with the text in the context, or in a new one if
// contextID is empty.
func saying(contextID, text string) *a2a.Message {
	message := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(text))
	message.ContextID = contextID
	return message
}

// tell sends the agent the message without waiting for its task to end, and
// returns the task.
func tell(t *testing.T, remote *a2aclient.Client, message *a2a.Message) *a2a.Task {
	t.Helper()
	result, err := remote.SendMessage(context.Background(), &a2a.SendMessageRequest{
		Message: message, Config: &a2a.SendMessageConfig{ReturnImmediately: true},
	})
	if err != nil {
		t.Fatalf("send a message: %v", err)
	}
	task, isTask := result.(*a2a.Task)
	if !isTask {
		t.Fatalf("send a message returned %T, want a task", result)
	}
	return task
}

// task reads a task.
func task(t *testing.T, remote *a2aclient.Client, id a2a.TaskID) *a2a.Task {
	t.Helper()
	read, err := remote.GetTask(context.Background(), &a2a.GetTaskRequest{ID: id})
	if err != nil {
		t.Fatalf("get task %s: %v", id, err)
	}
	return read
}

// codeOf returns the code that names the refusal of an A2A error.
func codeOf(err error) string {
	var refusal *a2a.Error
	if !errors.As(err, &refusal) {
		return ""
	}
	named, _ := refusal.ErrorInfo().Value["metadata"].(map[string]string)
	return named["code"]
}

// said returns the text of the task's response artifact.
func said(task *a2a.Task) string {
	var text strings.Builder
	for _, artifact := range task.Artifacts {
		for _, part := range artifact.Parts {
			text.WriteString(part.Text())
		}
	}
	return text.String()
}

// updates are the events of an A2A stream, read as they come.
type updates struct {
	t      *testing.T
	events chan a2a.Event
	// failed has the error that ended the stream, if one did.
	failed chan error
}

// receiving reads the events of the stream as they come.
func receiving(t *testing.T, stream iter.Seq2[a2a.Event, error]) *updates {
	u := &updates{t: t, events: make(chan a2a.Event, 64), failed: make(chan error, 1)}
	go func() {
		defer close(u.events)
		for event, err := range stream {
			if err != nil {
				u.failed <- err
				return
			}
			u.events <- event
		}
	}()
	return u
}

// next returns the stream's next event.
func (u *updates) next() a2a.Event {
	u.t.Helper()
	select {
	case event, more := <-u.events:
		if !more {
			select {
			case err := <-u.failed:
				u.t.Fatalf("the stream failed: %v", err)
			default:
				u.t.Fatal("the stream ended")
			}
		}
		return event
	case <-time.After(patience):
		u.t.Fatal("the stream neither sent an event nor ended")
	}
	return nil
}

// expect returns the stream's next event, which must be of the type.
func expect[E a2a.Event](u *updates) E {
	u.t.Helper()
	event := u.next()
	expected, is := event.(E)
	if !is {
		u.t.Fatalf("the stream sent %T %+v, want %T", event, event, expected)
	}
	return expected
}

// ended fails the test unless the stream ends without an error.
func (u *updates) ended() {
	u.t.Helper()
	select {
	case event, more := <-u.events:
		if more {
			u.t.Fatalf("the stream sent %T %+v, want its end", event, event)
		}
		select {
		case err := <-u.failed:
			u.t.Fatalf("the stream failed: %v", err)
		default:
		}
	case <-time.After(patience):
		u.t.Fatal("the stream did not end")
	}
}

// The runner.

// Events that runners send in most turns.
var (
	started  = map[string]string{"harness_session_id": "s-1"}
	finished = map[string]string{"stop_reason": "end_turn"}
)
