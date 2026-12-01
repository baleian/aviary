package app

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	"github.com/google/uuid"
	credprovider "go.ate.dev/substrate/api/credprovider/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"aviary/supervisor/events"
	memorylog "aviary/supervisor/events/memory"
	"aviary/supervisor/internal/api"
	"aviary/supervisor/internal/attribution"
	"aviary/supervisor/internal/credentials"
	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/outbound"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/sandbox/runnertest"
	"aviary/supervisor/internal/sandbox/sandboxtest"
	"aviary/supervisor/internal/testenv"
	"aviary/supervisor/secret"
	"aviary/supervisor/store"
	memorystore "aviary/supervisor/store/memory"
)

// The tests of this package run whole Supervisors through serveOn, with an
// in-memory store and event log and fake sandboxes in which nothing runs. A
// test plays the runner of each turn and the egress gateway, and serves the
// model providers and MCP servers that the Supervisors ask.

// atespace holds the sandboxes of the tests.
const atespace = "aviary"

// patience bounds waits for the Supervisor. soon bounds waits for what it
// must do immediately: it is shorter than the sweep interval, so that work
// left to the next sweep fails the test.
const (
	patience = 10 * time.Second
	soon     = 2 * time.Second
)

// httpClient sends the requests of the tests. It has a transport of its own:
// closing an httptest.Server, as the fake sandboxes do, closes the idle
// connections of the default transport, which can break a request on it
// whose response has no body.
var httpClient = &http.Client{Transport: http.DefaultTransport.(*http.Transport).Clone()}

func TestMain(m *testing.M) {
	handover = 100 * time.Millisecond
	os.Exit(m.Run())
}

// installation is the state that the Supervisors of a test share.
type installation struct {
	t       *testing.T
	records *memorystore.Store
	// service fakes the sandboxes of the cluster.
	service *sandboxtest.Service
	config  driver.Config
	keys    *secret.Keys
	// storeHosts are the hosts at which secret stores are allowed, and
	// secrets holds the contents of those stores.
	storeHosts []string
	secrets    *shelves
	log        events.Log
	// callers has no identity provider unless a test sets one.
	callers api.Callers
	// origins are the origins whose pages may call the API from a browser:
	// none unless a test sets them.
	origins []string
	// address is where clients reach the API, if a test says.
	address string
	// endpoints serve the model providers and MCP servers that the
	// Supervisors ask for their models and tools.
	endpoints *endpoints
}

// install returns an installation without Supervisors. changes modify the
// default driver config; a test that waits for a sweep should shorten the
// sweep interval.
func install(t *testing.T, changes ...func(*driver.Config)) *installation {
	t.Helper()
	config := driver.Config{
		Harnesses: map[string]sandbox.Harness{
			"opencode": {Image: "registry.example.com/harness-opencode:1.0"},
			"codex":    {Image: "registry.example.com/harness-codex:1.0"},
		},
		MaxStartup:     90 * time.Second,
		MaxTurn:        30 * time.Minute,
		MaxQueueWait:   2 * time.Minute,
		MaxQueuedTurns: 500,
		MaxFileBytes:   1 << 20,
		// The size of a message over A2A, with its files.
		MaxMessageBytes: 1 << 20,
	}
	for _, change := range changes {
		change(&config)
	}
	return &installation{
		t: t, records: memorystore.New(), service: sandboxtest.New(t), config: config,
		keys: testenv.Keys(t), storeHosts: []string{storeHost}, secrets: &shelves{}, log: memorylog.New(),
		endpoints: &endpoints{t: t, at: map[string]string{}, transport: http.DefaultTransport.(*http.Transport).Clone()},
	}
}

// made returns what the sandbox was created with, and its latest egress.
func (i *installation) made(sandbox string) sandbox.Request {
	i.t.Helper()
	made, found := i.service.Made()[sandbox]
	if !found {
		i.t.Fatalf("no sandbox %s", sandbox)
	}
	return made
}

// stores returns the secret store client of one Supervisor, with a cache of
// its own.
func (i *installation) stores() *secret.Stores {
	i.t.Helper()
	stores, err := secret.NewStores(i.storeHosts, time.Minute, scripted{i.secrets})
	if err != nil {
		i.t.Fatal(err)
	}
	i.t.Cleanup(stores.Close)
	return stores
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
	// token, if not empty, is sent as the bearer token of API requests.
	token string
	// agents are the clients of the agents over A2A, by the caller's token
	// and the agent's ID. The copies of a Supervisor share them.
	agents *sync.Map
}

// supervisor starts a Supervisor of the installation.
func (i *installation) supervisor() *supervisor {
	i.t.Helper()
	ev, stores := events.New(i.log), i.stores()
	listen := func() net.Listener {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			i.t.Fatal(err)
		}
		return listener
	}
	on := ports{api: listen(), credentials: listen(), metrics: listen()}
	connection, err := grpc.NewClient(on.credentials.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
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
		agents:       &sync.Map{},
	}
	ctx, stop := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	reach := outbound.Through(i.config.Localhost, i.endpoints)
	go func() {
		stopped <- serveOn(ctx, on, i.records, ev, i.service, i.config, i.keys, stores, i.callers, i.origins, i.address, atespace, nil, reach)
	}()
	s.stop = sync.OnceFunc(func() {
		stop()
		select {
		case err := <-stopped:
			if err != nil {
				i.t.Errorf("serveOn: %v", err)
			}
		case <-time.After(patience):
			i.t.Error("Supervisor did not stop")
		}
	})
	i.t.Cleanup(s.stop)
	return s
}

// eventually polls holds until it returns true, and fails the test with what
// if that takes longer than within.
func eventually(t *testing.T, within time.Duration, what string, holds func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for !holds() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s: %s", within, what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// API client.

// turn is a turn as the API returns it.
type turn struct {
	ID                string            `json:"id"`
	SessionID         string            `json:"session_id"`
	Seq               int               `json:"seq"`
	State             string            `json:"state"`
	Text              string            `json:"text"`
	CreatedBy         string            `json:"created_by"`
	StartedAt         *time.Time        `json:"started_at"`
	StopReason        string            `json:"stop_reason"`
	EndedAt           *time.Time        `json:"ended_at"`
	CancelRequestedAt *time.Time        `json:"cancel_requested_at"`
	Usage             map[string]int64  `json:"usage"`
	Failure           map[string]string `json:"failure"`
	Attachments       []attachment      `json:"attachments"`
	Items             []json.RawMessage `json:"items"`
	Approvals         []json.RawMessage `json:"approvals"`
	Surfaces          []string          `json:"surfaces"`
	Action            json.RawMessage   `json:"action"`
}

// request sends an API request and returns the response status and header.
// If into is not nil, it decodes the response body into it.
func (s *supervisor) request(method, path, body string, into any) (int, http.Header) {
	s.t.Helper()
	request, err := http.NewRequest(method, s.api+path, strings.NewReader(body))
	if err != nil {
		s.t.Fatal(err)
	}
	if s.token != "" {
		request.Header.Set("Authorization", "Bearer "+s.token)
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
	return response.StatusCode, response.Header
}

// create creates a resource and returns its ID.
func (s *supervisor) create(path, body string) string {
	s.t.Helper()
	var created struct{ ID string }
	if status, _ := s.request("POST", path, body, &created); status != http.StatusCreated {
		s.t.Fatalf("POST %s %s: status %d, want 201", path, body, status)
	}
	return created.ID
}

var lastSlug atomic.Int64

// unique returns a slug that it has not returned before.
func unique(prefix string) string {
	return prefix + "-" + strconv.FormatInt(lastSlug.Add(1), 10)
}

// project creates a project with a slug of its own and returns its ID.
func (s *supervisor) project() string {
	s.t.Helper()
	return s.create("/v1/projects", `{"slug": "`+unique("project")+`"}`)
}

// session creates a session of a new agent in a new project. agent is the
// JSON body of the agent, which defaults to an OpenCode agent.
func (s *supervisor) session(agent ...string) string {
	s.t.Helper()
	body := `{"harness": "opencode"}`
	if len(agent) > 0 {
		body = agent[0]
	}
	return s.create("/v1/agents/"+s.agent(s.project(), body)+"/sessions", "")
}

// agent creates an agent from body and returns its ID. Unless body has them,
// the agent gets a slug of its own and a model of a new provider of the
// project.
func (s *supervisor) agent(project, body string) string {
	s.t.Helper()
	var settings map[string]any
	if err := json.Unmarshal([]byte(body), &settings); err != nil {
		s.t.Fatal(err)
	}
	if _, given := settings["slug"]; !given {
		settings["slug"] = unique("agent")
	}
	if _, given := settings["model"]; !given {
		provider := s.create("/v1/projects/"+project+"/providers",
			`{"name": "a provider", "url": "https://api.example.com/v1", "api_key": {"value": "sk-a-key"}}`)
		settings["model"] = map[string]string{"provider": provider, "name": "a-model"}
	}
	with, err := json.Marshal(settings)
	if err != nil {
		s.t.Fatal(err)
	}
	return s.create("/v1/projects/"+project+"/agents", string(with))
}

// over returns the client of the agent over A2A as the Supervisor's caller
// at the time. It reaches the agent as the web UI does: it asks for the
// turns as Aviary records them.
func (s *supervisor) over(agent string) *a2aclient.Client {
	s.t.Helper()
	key := s.token + " " + agent
	if made, found := s.agents.Load(key); found {
		return made.(*a2aclient.Client)
	}
	client := &http.Client{Transport: asking{activity, bearer(s.token)}}
	served := []*a2a.AgentInterface{a2a.NewAgentInterface(s.api+"/a2a/agents/"+agent, a2a.TransportProtocolHTTPJSON)}
	remote, err := a2aclient.NewFromEndpoints(context.Background(), served, a2aclient.WithRESTTransport(client))
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { remote.Destroy() })
	made, _ := s.agents.LoadOrStore(key, remote)
	return made.(*a2aclient.Client)
}

// agentOf returns the ID of the agent of the session.
func (s *supervisor) agentOf(session string) string {
	s.t.Helper()
	id, err := uuid.Parse(session)
	if err != nil {
		s.t.Fatalf("session %q: %v", session, err)
	}
	stored, err := s.records.Session(context.Background(), id)
	if err != nil {
		s.t.Fatalf("session %s: %v", session, err)
	}
	return stored.AgentID.String()
}

// agentWith returns the ID of the agent of the turn's session.
func (s *supervisor) agentWith(turn string) string {
	s.t.Helper()
	id, err := uuid.Parse(turn)
	if err != nil {
		s.t.Fatalf("turn %q: %v", turn, err)
	}
	stored, err := s.records.Turn(context.Background(), id)
	if err != nil {
		s.t.Fatalf("turn %s: %v", turn, err)
	}
	return s.agentOf(stored.SessionID.String())
}

// agentCatalog is the A2UI catalog that agents draw with.
const agentCatalog = "urn:aviary:a2ui:v1"

// saidTo returns the message with the text for the session, as the web UI
// sends one: its sender shows the surfaces that agents draw.
func saidTo(session, text string) *a2a.Message {
	return showing(saying(session, text), "1.0", agentCatalog)
}

// turnOf returns the turn that the task has for a caller of the activity
// extension.
func turnOf(t *testing.T, task *a2a.Task) turn {
	t.Helper()
	encoded, err := json.Marshal(recordOf(task))
	if err != nil {
		t.Fatal(err)
	}
	var told turn
	if err := json.Unmarshal(encoded, &told); err != nil || told.ID == "" {
		t.Fatalf("the task %s tells the turn %s: %v", task.ID, encoded, err)
	}
	return told
}

// tells sends the agent a message without waiting for its task to end. It
// returns the turn of the task, or the code of the API's error for the
// refusal, with the error.
func (s *supervisor) tells(agent string, message *a2a.Message) (turn, string, error) {
	s.t.Helper()
	answered, err := s.over(agent).SendMessage(context.Background(), &a2a.SendMessageRequest{
		Message: message, Config: &a2a.SendMessageConfig{ReturnImmediately: true},
	})
	if err != nil {
		return turn{}, codeOf(err), err
	}
	task, isTask := answered.(*a2a.Task)
	if !isTask {
		s.t.Fatalf("the agent answered the message with %T, want a task", answered)
	}
	return turnOf(s.t, task), "", nil
}

// send sends a message to the session, as the web UI does, and returns its
// turn.
func (s *supervisor) send(session, text string) turn {
	s.t.Helper()
	accepted, _, err := s.tells(s.agentOf(session), saidTo(session, text))
	if err != nil {
		s.t.Fatalf("send %q: %v", text, err)
	}
	return accepted
}

// turn returns a turn by ID.
func (s *supervisor) turn(id string) turn {
	s.t.Helper()
	return turnOf(s.t, task(s.t, s.over(s.agentWith(id)), a2a.TaskID(id)))
}

// refused sends the session a message that its agent must refuse, and
// returns the code of the API's error for the refusal, with the error.
func (s *supervisor) refused(session, text string) (string, error) {
	s.t.Helper()
	_, code, err := s.tells(s.agentOf(session), saidTo(session, text))
	if err == nil {
		s.t.Fatalf("send %q: accepted, want the message refused", text)
	}
	return code, err
}

// turns returns the turns of the session, newest first, with their items.
func (s *supervisor) turns(session string) []turn {
	s.t.Helper()
	listed, err := s.over(s.agentOf(session)).ListTasks(context.Background(), &a2a.ListTasksRequest{ContextID: session, IncludeArtifacts: true})
	if err != nil {
		s.t.Fatalf("list the turns of session %s: %v", session, err)
	}
	turns := make([]turn, len(listed.Tasks))
	for i, task := range listed.Tasks {
		turns[i] = turnOf(s.t, task)
	}
	return turns
}

// cancelling asks the agent to stop the turn. The agent answers once the
// turn has ended, so cancelling returns at once, with what waits for the
// answer: the turn as it is then, or the code of the API's error for the
// refusal, with the error.
func (s *supervisor) cancelling(id string) func() (turn, string, error) {
	s.t.Helper()
	remote := s.over(s.agentWith(id))
	type answer struct {
		task *a2a.Task
		err  error
	}
	answered := make(chan answer, 1)
	ctx, cancel := context.WithCancel(context.Background())
	s.t.Cleanup(cancel)
	go func() {
		task, err := remote.CancelTask(ctx, &a2a.CancelTaskRequest{ID: a2a.TaskID(id)})
		answered <- answer{task, err}
	}()
	return func() (turn, string, error) {
		s.t.Helper()
		select {
		case got := <-answered:
			if got.err != nil {
				return turn{}, codeOf(got.err), got.err
			}
			return turnOf(s.t, got.task), "", nil
		case <-time.After(patience):
			s.t.Fatalf("the request to stop turn %s has no answer", id)
		}
		return turn{}, "", nil
	}
}

// cancel asks the agent to stop the turn, and waits for the answer, as
// cancelling returns it.
func (s *supervisor) cancel(id string) (turn, string, error) {
	s.t.Helper()
	return s.cancelling(id)()
}

// event is a server-sent event.
type event struct {
	ID, Type, Data string
}

// reader streams the events that the API serves at a path.
type reader struct {
	t           *testing.T
	path, token string
	events      chan event
	// opened is closed when the stream is open.
	opened chan struct{}
	// ended receives nil when the Supervisor ends the stream, or the error
	// that broke it.
	ended chan error
}

// open starts streaming the events at path that follow the event ID after,
// or all of them if after is empty.
func (s *supervisor) open(path, after string) *reader {
	ctx, cancel := context.WithCancel(context.Background())
	s.t.Cleanup(cancel)
	r := &reader{
		t: s.t, path: path, token: s.token,
		events: make(chan event, 10000), opened: make(chan struct{}), ended: make(chan error, 1),
	}
	go func() { r.ended <- r.stream(ctx, s.api, after) }()
	return r
}

// read starts streaming the events of the turn that follow the event ID
// after, or all of them if after is empty.
func (s *supervisor) read(turn, after string) *reader {
	return s.open("/v1/turns/"+turn+"/events", after)
}

func (r *reader) stream(ctx context.Context, api, after string) error {
	request, err := http.NewRequestWithContext(ctx, "GET", api+r.path, nil)
	if err != nil {
		return err
	}
	if after != "" {
		request.Header.Set("Last-Event-ID", after)
	}
	if r.token != "" {
		request.Header.Set("Authorization", "Bearer "+r.token)
	}
	response, err := httpClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: status %d", r.path, response.StatusCode)
	}
	close(r.opened)
	var next event
	lines := bufio.NewScanner(response.Body)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		field, value, _ := strings.Cut(lines.Text(), ": ")
		switch field {
		case "id":
			next.ID = value
		case "event":
			next.Type = value
		case "data":
			next.Data = value
		case "":
			if next.Type != "" {
				r.events <- next
			}
			next = event{}
		}
	}
	return lines.Err()
}

// next waits for the next event, skipping turn.queued events.
func (r *reader) next() event {
	r.t.Helper()
	for {
		select {
		case event := <-r.events:
			if event.Type != "turn.queued" {
				return event
			}
		case <-time.After(soon):
			r.t.Fatalf("no event at %s", r.path)
		}
	}
}

// rest waits up to within for the Supervisor to end the stream, and returns
// the events that have not been taken yet.
func (r *reader) rest(within time.Duration) []event {
	r.t.Helper()
	select {
	case err := <-r.ended:
		if err != nil {
			r.t.Fatalf("event stream at %s: %v", r.path, err)
		}
	case <-time.After(within):
		r.t.Fatalf("timed out after %s: event stream at %s has not ended", within, r.path)
	}
	var rest []event
	for {
		select {
		case event := <-r.events:
			rest = append(rest, event)
		default:
			return rest
		}
	}
}

// follow returns the events of the turn that the event log has, once the
// turn has ended and its last event is recorded.
func (s *supervisor) follow(turn string) []event {
	s.t.Helper()
	var recorded []event
	eventually(s.t, patience, "turn "+turn+" has not ended", func() bool {
		recorded = s.recorded(turn)
		return len(recorded) > 0 && events.IsLast(recorded[len(recorded)-1].Type)
	})
	return recorded
}

// recorded returns the events of the turn that the event log has.
func (s *supervisor) recorded(turn string) []event {
	s.t.Helper()
	var recorded []event
	log, after := events.New(s.log), events.Start
	for {
		batch, err := log.Read(context.Background(), uuid.MustParse(turn), after, 0)
		if err != nil {
			s.t.Fatalf("read the events of turn %s: %v", turn, err)
		}
		if len(batch) == 0 {
			return recorded
		}
		for _, next := range batch {
			recorded = append(recorded, event{ID: next.ID, Type: next.Type, Data: next.Data})
		}
		after = batch[len(batch)-1].ID
	}
}

// types returns the event types without turn.queued, which a turn that does
// not have to wait may or may not get, depending on how fast it is dispatched.
func types(events []event) []string {
	types := []string{}
	for _, event := range events {
		if event.Type != "turn.queued" {
			types = append(types, event.Type)
		}
	}
	return types
}

// Fake runner.

// runner is the runner of a session and the turn that it was given.
type runner struct {
	*runnertest.Turn
	installation *installation
	// seq is the sequence number of the last reported event.
	seq uint64
}

// given waits for the turn to be dispatched to a runner, and returns the
// runner.
func (i *installation) given(turn string) *runner {
	i.t.Helper()
	return &runner{Turn: i.service.TurnWith(i.t, turn), installation: i}
}

// message is an event that a runner reports.
type message struct {
	name string
	data any
}

// report sends the next event of the turn and waits until a Supervisor has
// recorded it. After a finished or failed event, it also waits for the turn
// to end.
func (r *runner) report(told message) {
	i := r.installation
	i.t.Helper()
	r.Tell(told.name, told.data)
	r.seq++
	id := uuid.MustParse(r.ID)
	eventually(i.t, soon, fmt.Sprintf("event %d of turn %s is not recorded", r.seq, r.ID), func() bool {
		recorded, err := events.New(i.log).Received(context.Background(), id)
		return err == nil && recorded >= r.seq
	})
	if told.name == "finished" || told.name == "failed" {
		eventually(i.t, soon, "turn "+r.ID+" has not ended", func() bool {
			turn, err := i.records.Turn(context.Background(), id)
			return err == nil && turn.EndedAt != nil
		})
	}
}

// lose deletes the runner's sandbox, as if something else had deleted it.
func (r *runner) lose() {
	r.installation.service.Lose(r.Sandbox)
}

// Runner events.

func started(harnessSession string) message {
	return message{"started", map[string]string{"harness_session_id": harnessSession}}
}

func said(text string) message {
	return message{"message.delta", map[string]string{"text": text}}
}

// finished is the event that ends a turn, with usage if it is not nil.
func finished(stopReason string, usage *store.Usage) message {
	data := map[string]any{"stop_reason": stopReason}
	if usage != nil {
		data["usage"] = usage
	}
	return message{"finished", data}
}

// failed is the event of a turn that the runner could not finish.
func failed(reason, text string) message {
	return message{"failed", map[string]string{"reason": reason, "message": text}}
}

// run plays the runner through a turn that completes after the agent says
// text.
func (s *supervisor) run(turn, text string) {
	s.t.Helper()
	r := s.given(turn)
	r.report(started("harness-session"))
	r.report(said(text))
	r.report(finished("end_turn", nil))
}

// cancelled waits for the Supervisor to cancel the runner's turn.
func (r *runner) cancelled() {
	r.installation.t.Helper()
	r.Stopped(r.installation.t)
}

// asks is the event of an approval request to run command, with an option to
// allow and one to reject.
func asks(id, command string) message {
	return message{"approval.requested", map[string]any{
		"id":        id,
		"tool_call": map[string]string{"id": "call-" + id, "title": command},
		"options": []map[string]string{
			{"id": "once", "kind": "allow_once", "name": "Once"},
			{"id": "never", "kind": "reject_once", "name": "Never"},
		},
	}}
}

// answered is the event that resolves the approval request id.
func answered(id, outcome, option string) message {
	data := map[string]string{"id": id, "outcome": outcome}
	if option != "" {
		data["option_id"] = option
	}
	return message{"approval.resolved", data}
}

// answer waits for the Supervisor to deliver a user's answer to an approval
// request, and returns the request ID and the option.
func (r *runner) answer() (id, option string) {
	r.installation.t.Helper()
	return r.Answered(r.installation.t)
}

// Fake egress gateway.

// fetch asks for the secret that uri names, for a request of the sandbox, as
// the egress gateway does. It returns the secret, or the code and the message
// of the refusal.
func (s *supervisor) fetch(sandbox, uri string) (string, codes.Code, string) {
	s.t.Helper()
	answer, err := s.gateway.FetchSecret(context.Background(), &credprovider.FetchSecretRequest{
		Uri: uri, ActorSpiffeId: "spiffe://substrate-actor.local/actor/" + atespace + "/" + sandbox,
	})
	if err != nil {
		refused := status.Convert(err)
		return "", refused.Code(), refused.Message()
	}
	return string(answer.GetOpaqueBytes()), codes.OK, ""
}

// attribute asks, as the egress gateway does when the sandbox opens a
// connection, whom the connection is for, and returns the answer or the code
// with which it is refused.
func (s *supervisor) attribute(sandbox string) (map[string]string, codes.Code) {
	s.t.Helper()
	stream, err := s.processor.Process(context.Background())
	if err != nil {
		s.t.Fatal(err)
	}
	defer stream.CloseSend()
	actor := "spiffe://substrate-actor.local/worker-for-actor/" + atespace + "/" + sandbox
	attributes, err := structpb.NewStruct(map[string]any{"filter_state['dev.ate.actor.identity']": actor})
	if err != nil {
		s.t.Fatal(err)
	}
	err = stream.Send(&extprocv3.ProcessingRequest{
		Request:    &extprocv3.ProcessingRequest_RequestHeaders{RequestHeaders: &extprocv3.HttpHeaders{}},
		Attributes: map[string]*structpb.Struct{"envoy.filters.http.ext_proc": attributes},
	})
	if err != nil {
		s.t.Fatal(err)
	}
	answer, err := stream.Recv()
	if err != nil {
		return nil, status.Code(err)
	}
	if answer.GetRequestHeaders() == nil {
		s.t.Fatalf("answer to the headers of a request = %v", answer)
	}
	got := map[string]string{}
	for name, value := range answer.GetDynamicMetadata().GetFields()[attribution.Namespace].GetStructValue().GetFields() {
		got[name] = value.GetStringValue()
	}
	return got, codes.OK
}

// asked is the gateway's answer to a request that names an MCP server: the
// headers that it sets and removes, or the status and the body with which it
// refuses the request.
type asked struct {
	set     map[string]string
	removed []string
	status  int
	body    string
}

// mcp asks, as the egress gateway does for a request of the sandbox that it
// reads on the leg's filter chain, for the headers of the MCP server that the
// request names. host is the host on which the gateway decided the request,
// and port the port that the sandbox dialed.
func (s *supervisor) mcp(sandbox, chain, host string, port int, named string) asked {
	s.t.Helper()
	stream, err := s.processor.Process(context.Background())
	if err != nil {
		s.t.Fatal(err)
	}
	defer stream.CloseSend()
	attributes, err := structpb.NewStruct(map[string]any{
		"filter_state['dev.ate.actor.identity']":    "spiffe://substrate-actor.local/worker-for-actor/" + atespace + "/" + sandbox,
		"xds.filter_chain_name":                     chain,
		"filter_state['dev.ate.connect.authority']": "10.0.0.7:" + strconv.Itoa(port),
	})
	if err != nil {
		s.t.Fatal(err)
	}
	decided, err := structpb.NewStruct(map[string]any{"host": host})
	if err != nil {
		s.t.Fatal(err)
	}
	err = stream.Send(&extprocv3.ProcessingRequest{
		Request: &extprocv3.ProcessingRequest_RequestHeaders{RequestHeaders: &extprocv3.HttpHeaders{Headers: &corev3.HeaderMap{
			Headers: []*corev3.HeaderValue{{Key: credentials.ServerHeader, RawValue: []byte(named)}},
		}}},
		Attributes:      map[string]*structpb.Struct{"envoy.filters.http.ext_proc": attributes},
		MetadataContext: &corev3.Metadata{FilterMetadata: map[string]*structpb.Struct{"dev.ate.egress": decided}},
	})
	if err != nil {
		s.t.Fatal(err)
	}
	answer, err := stream.Recv()
	if err != nil {
		s.t.Fatalf("ask for the headers of an MCP server: %v", err)
	}
	if refused := answer.GetImmediateResponse(); refused != nil {
		return asked{status: int(refused.GetStatus().GetCode()), body: strings.TrimSpace(string(refused.GetBody()))}
	}
	mutation := answer.GetRequestHeaders().GetResponse().GetHeaderMutation()
	got := asked{set: map[string]string{}, removed: mutation.GetRemoveHeaders()}
	for _, header := range mutation.GetSetHeaders() {
		got.set[header.GetHeader().GetKey()] = string(header.GetHeader().GetRawValue())
	}
	return got
}

// Model providers and MCP servers.

// endpoints serve the model providers and MCP servers that Supervisors ask,
// in place of the hosts of their URLs. A request to another host fails like
// one to an unreachable host.
type endpoints struct {
	t         *testing.T
	transport http.RoundTripper

	mu sync.Mutex
	// at maps each host to the address of its endpoint's server, and got
	// holds the requests that the endpoints got.
	at  map[string]string
	got []passed
}

// passed is a request as an endpoint got it.
type passed struct {
	method, host, path, authorization string
	secure                            bool
}

// serve serves the endpoint at host, which includes the port unless the port
// is the scheme's default.
func (e *endpoints) serve(host string, endpoint http.HandlerFunc) {
	server := httptest.NewServer(endpoint)
	e.t.Cleanup(server.Close)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.at[host] = server.Listener.Addr().String()
}

func (e *endpoints) RoundTrip(request *http.Request) (*http.Response, error) {
	host := request.URL.Host
	if port := request.URL.Port(); (port == "80" && request.URL.Scheme == "http") || (port == "443" && request.URL.Scheme == "https") {
		host = request.URL.Hostname()
	}
	e.mu.Lock()
	address, served := e.at[host]
	if served {
		e.got = append(e.got, passed{request.Method, host, request.URL.RequestURI(), request.Header.Get("Authorization"), request.URL.Scheme == "https"})
	}
	e.mu.Unlock()
	if !served {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: request.URL.Hostname(), IsNotFound: true}}
	}
	// An MCP server at a loopback address refuses requests for other hosts,
	// against DNS rebinding.
	onward := request.Clone(request.Context())
	onward.URL.Scheme, onward.URL.Host, onward.Host = "http", address, ""
	return e.transport.RoundTrip(onward)
}

// last returns the last request that an endpoint got.
func (e *endpoints) last() passed {
	e.t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.got) == 0 {
		e.t.Fatal("no endpoint got a request")
	}
	return e.got[len(e.got)-1]
}

// asked returns how many requests the endpoints got.
func (e *endpoints) asked() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.got)
}

// Metrics.

// metric returns the sum of the Supervisor's series whose name and labels
// start with series.
func (s *supervisor) metric(series string) float64 {
	s.t.Helper()
	response, err := httpClient.Get(s.metrics + "/metrics")
	if err != nil {
		s.t.Fatal(err)
	}
	defer response.Body.Close()
	var sum float64
	lines := bufio.NewScanner(response.Body)
	for lines.Scan() {
		name, value, found := strings.Cut(lines.Text(), " ")
		if !found || !strings.HasPrefix(name, series) {
			continue
		}
		number, err := strconv.ParseFloat(value, 64)
		if err != nil {
			s.t.Fatalf("invalid metrics line %q", lines.Text())
		}
		sum += number
	}
	if err := lines.Err(); err != nil {
		s.t.Fatal(err)
	}
	return sum
}

// exposes reports whether the Supervisor's metrics have the line.
func (s *supervisor) exposes(line string) bool {
	s.t.Helper()
	response, err := httpClient.Get(s.metrics + "/metrics")
	if err != nil {
		s.t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	return slices.Contains(strings.Split(string(body), "\n"), line)
}
