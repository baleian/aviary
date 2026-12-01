// Package e2e tests that Aviary's components work together as the chart
// installs them in a cluster. `make e2e` creates a kind cluster, installs
// Aviary with the values in this directory, runs TestAviary, moves the
// installation to MySQL, Redis and Keycloak to run TestMoved, and deletes
// the cluster if they pass.
//
// The model endpoint is mock-llm, which follows a script: each message to a
// session is an instruction. See test/mock-llm/main.go.
package e2e

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

const (
	// The namespaces of Aviary, and of the identity provider and the secret
	// store.
	system = "aviary-system"
	data   = "aviary-data"
	// patience is how long a test waits for a turn to end, which includes
	// starting the sandbox for the first turn of a session, and the slowest
	// drawl of the tests.
	patience = 3 * time.Minute
	// soon is how long a test waits for something that should follow at once.
	soon = 30 * time.Second
	// look is how often the Supervisors look at the sandboxes.
	look = time.Minute
)

var (
	ctx        = context.Background()
	cluster    *kubernetes.Clientset
	restConfig *rest.Config
	// apiURL is the Aviary API at a node port of the cluster.
	apiURL = os.Getenv("AVIARY_E2E_API")
	// identity reports whether the installation authenticates requests with
	// the cluster's identity provider, as it does once `make e2e-move` has
	// moved it to Keycloak.
	identity = os.Getenv("AVIARY_E2E_IDENTITY") != ""
	// harnesses are the names of the harnesses to test. Tests that do not
	// depend on the harness use the first.
	harnesses = strings.Fields(os.Getenv("AVIARY_E2E_HARNESSES"))
)

func TestMain(m *testing.M) {
	kubeconfig := os.Getenv("AVIARY_E2E_KUBECONFIG")
	if kubeconfig == "" || apiURL == "" || len(harnesses) == 0 {
		fmt.Fprintln(os.Stderr, "AVIARY_E2E_KUBECONFIG, AVIARY_E2E_API and AVIARY_E2E_HARNESSES must be set: run the tests with `make e2e`")
		os.Exit(1)
	}
	config, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	if err == nil {
		// The parallel tests query the API server often.
		config.QPS, config.Burst = 200, 400
		restConfig = config
		cluster, err = kubernetes.NewForConfig(config)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

// eventually waits for holds to report true, and fails the test with what if
// it does not in time.
func eventually(t *testing.T, within time.Duration, what string, holds func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for !holds() {
		if time.Now().After(deadline) {
			t.Fatalf("after %s, %s", within, what)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// client sends every request on a new connection, so that none goes to a
// Supervisor that has stopped since the previous request. It gives up on a
// connection quickly, since the node port may have routed it to a Supervisor
// that has just gone.
var client = &http.Client{Transport: redialing{&http.Transport{
	DisableKeepAlives: true,
	DialContext:       (&net.Dialer{Timeout: 2 * time.Second}).DialContext,
}}}

// redialing sends a request again while its connection fails, since nothing
// was sent: while the Supervisors are replaced, a node may refuse connections
// for a moment.
type redialing struct{ to http.RoundTripper }

func (r redialing) RoundTrip(request *http.Request) (*http.Response, error) {
	for refused := time.Now().Add(soon); ; time.Sleep(200 * time.Millisecond) {
		response, err := r.to.RoundTrip(request)
		var failed *net.OpError
		if !errors.As(err, &failed) || failed.Op != "dial" || time.Now().After(refused) || request.Context().Err() != nil {
			return response, err
		}
		if request.Body == nil {
			continue
		}
		// The failed attempt closed the body.
		if request.GetBody == nil {
			return response, err
		}
		request = request.Clone(request.Context())
		if request.Body, err = request.GetBody(); err != nil {
			return nil, err
		}
	}
}

// The users of the cluster's identity provider, from hack/kind/keycloak.yaml.
// The administrator is in the admin group, the member and the teammate are in
// the user group, the teammate is also in team, and the stranger is in no
// group.
const (
	administrator = "alice"
	member        = "bob"
	teammate      = "carol"
	stranger      = "dave"
	team          = "team-a"
)

// tokens caches a token for each user. A token outlasts a run of the tests.
var tokens = struct {
	sync.Mutex
	of map[string]string
}{of: map[string]string{}}

// token returns an access token of the user from the identity provider,
// through the API server proxy. Each user's password is its name.
func token(user string) (string, error) {
	tokens.Lock()
	defer tokens.Unlock()
	if given, ok := tokens.of[user]; ok {
		return given, nil
	}
	form := url.Values{"grant_type": {"password"}, "client_id": {"aviary"}, "username": {user}, "password": {user}}
	raw, err := cluster.CoreV1().RESTClient().Post().Namespace(data).
		Resource("services").Name("keycloak:http").SubResource("proxy").Suffix("realms/aviary/protocol/openid-connect/token").
		SetHeader("Content-Type", "application/x-www-form-urlencoded").Body([]byte(form.Encode())).Do(ctx).Raw()
	var answer struct {
		AccessToken string `json:"access_token"`
	}
	if err == nil {
		err = json.Unmarshal(raw, &answer)
	}
	if err != nil || answer.AccessToken == "" {
		return "", fmt.Errorf("get token for %s from the identity provider: %v: %s (`make e2e-move` installs the provider)", user, err, raw)
	}
	tokens.of[user] = answer.AccessToken
	return answer.AccessToken, nil
}

// as sends requests as the user does: with the user's token, if the
// installation authenticates requests and the user is not empty. It asks for
// the A2A extensions, if any, by their URIs.
type as struct{ user, extensions string }

func (a as) RoundTrip(request *http.Request) (*http.Response, error) {
	request = request.Clone(request.Context())
	if a.extensions != "" {
		request.Header.Set("A2A-Extensions", a.extensions)
	}
	if identity && a.user != "" {
		given, err := token(a.user)
		if err != nil {
			return nil, err
		}
		request.Header.Set("Authorization", "Bearer "+given)
	}
	return client.Transport.RoundTrip(request)
}

// call sends a request to the API as the user, with headers as alternating
// names and values.
func call(ctx context.Context, user, method, path, body string, headers ...string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, apiURL+path, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	for i := 0; i+1 < len(headers); i += 2 {
		request.Header.Set(headers[i], headers[i+1])
	}
	return (&http.Client{Transport: as{user: user}}).Do(request)
}

// request sends a request to the API as the administrator and returns the
// status code. If into is not nil, the response body is decoded into it.
func request(t *testing.T, method, path, body string, into any) int {
	t.Helper()
	return requestAs(t, administrator, method, path, body, into)
}

// requestAs is request as the user.
func requestAs(t *testing.T, user, method, path, body string, into any) int {
	t.Helper()
	response, err := call(ctx, user, method, path, body)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	if into != nil {
		if err := json.Unmarshal(answer, into); err != nil {
			t.Fatalf("%s %s: decode response %d %s: %v", method, path, response.StatusCode, answer, err)
		}
	}
	return response.StatusCode
}

// create creates a resource and returns its ID.
func create(t *testing.T, path, body string) string {
	t.Helper()
	var created struct{ ID string }
	if status := request(t, "POST", path, body, &created); status != http.StatusCreated {
		t.Fatalf("POST %s %s: got status %d, want 201", path, body, status)
	}
	return created.ID
}

// The mock model server. It accepts model requests only with mockKey, which
// the sandboxes do not hold: the egress gateway puts it into their model
// requests. It also serves a Python package at probeURL. Sandboxes reach the
// Service by its full name, which their egress policy allows.
const (
	mockHost = "mock-llm.aviary-e2e.svc.cluster.local"
	// mcpHost and sseHost are the mock model server as the tests' MCP
	// servers, over Streamable HTTP and over SSE.
	mcpHost  = "mock-mcp.aviary-e2e.svc.cluster.local"
	sseHost  = "mock-sse.aviary-e2e.svc.cluster.local"
	mockURL  = "http://" + mockHost + "/v1"
	mockKey  = "mock-llm-key"
	probeURL = "http://" + mockHost + "/packages/aviary_probe-1.0-py3-none-any.whl"
)

// provider creates a provider of the mock model server in the project, with
// key as its API key, and returns its ID.
func provider(t *testing.T, project, key string) string {
	t.Helper()
	return create(t, "/v1/projects/"+project+"/providers", fmt.Sprintf(`{"name": "mock", "url": %q, "api_key": {"value": %q}}`, mockURL, key))
}

// The cluster's secret store, and how long the Supervisors cache its values:
// supervisor.secretStores.cacheSeconds in values.yaml.
const (
	storeAddress = "http://openbao.aviary-data:8200"
	remembered   = 5 * time.Second
)

// rootToken is the root token of the secret store, which `make openbao`
// keeps in a Secret next to it.
var rootToken = sync.OnceValues(func() (string, error) {
	root, err := cluster.CoreV1().Secrets(data).Get(ctx, "openbao-root", metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	return string(root.Data["token"]), nil
})

// owner sends a request to the secret store with the root token, through the
// API server proxy, and returns the data of the response. statuses are
// accepted besides 200 and 204.
func owner(t *testing.T, method, path string, body any, statuses ...int) map[string]any {
	t.Helper()
	token, err := rootToken()
	if err != nil {
		t.Fatalf("get secret store root token: %v (`make e2e` installs the store)", err)
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	answered := cluster.CoreV1().RESTClient().Verb(method).Namespace(data).
		Resource("services").Name("openbao:http").SubResource("proxy").Suffix(path).
		SetHeader("X-Vault-Token", token).Body(encoded).Do(ctx)
	var status int
	answered.StatusCode(&status)
	raw, err := answered.Raw()
	if status == 0 {
		t.Fatalf("secret store %s %s: %v", method, path, err)
	}
	if !slices.Contains(append(statuses, http.StatusOK, http.StatusNoContent), status) {
		t.Fatalf("secret store %s %s: got %d %s", method, path, status, raw)
	}
	var answer struct{ Data map[string]any }
	json.Unmarshal(raw, &answer)
	return answer.Data
}

type agent struct{ id string }

// newProject creates a project and returns its ID. The slug is random, since
// the cluster may have the projects of earlier runs.
func newProject(t *testing.T) string {
	t.Helper()
	return create(t, "/v1/projects", fmt.Sprintf(`{"slug": %q}`, unique("e2e")))
}

// agentOf creates an agent in the project from body, with a unique slug and
// a model of the provider.
func agentOf(t *testing.T, project, provider, body string) agent {
	t.Helper()
	var settings map[string]any
	if err := json.Unmarshal([]byte(body), &settings); err != nil {
		t.Fatal(err)
	}
	settings["slug"] = unique("agent")
	settings["model"] = map[string]string{"provider": provider, "name": "mock"}
	with, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	return agent{create(t, "/v1/projects/"+project+"/agents", string(with))}
}

// newAgent creates an agent from body in a new project, with a model of the
// mock model server.
func newAgent(t *testing.T, body string) agent {
	t.Helper()
	project := newProject(t)
	return agentOf(t, project, provider(t, project, mockKey), body)
}

// session creates a session of the agent and ends it when the test is done.
func (a agent) session(t *testing.T) string {
	t.Helper()
	id := create(t, "/v1/agents/"+a.id+"/sessions", "")
	t.Cleanup(func() { end(t, id) })
	return id
}

// end ends the session, which deletes its sandbox. Sandboxes left behind would
// fill the cluster.
func end(t *testing.T, session string) {
	t.Helper()
	path := "/v1/sessions/" + session
	if request(t, "DELETE", path, "", nil) == http.StatusOK {
		return
	}
	// A failed test may have left a turn running, and a session with a
	// running turn cannot be ended.
	for _, left := range turns(t, session, 1) {
		stop(t, left)
	}
	eventually(t, patience, "session "+session+" could not be ended and its sandbox is left behind", func() bool {
		return request(t, "DELETE", path, "", nil) == http.StatusOK
	})
}

// turn is a turn as its agent tells it to a client that asks for the activity
// extension.
type turn struct {
	ID         string            `json:"id"`
	SessionID  string            `json:"session_id"`
	Seq        int               `json:"seq"`
	State      string            `json:"state"`
	CreatedBy  string            `json:"created_by"`
	StartedAt  *time.Time        `json:"started_at"`
	StopReason string            `json:"stop_reason"`
	Usage      map[string]int64  `json:"usage"`
	Failure    map[string]string `json:"failure"`
	Items      []json.RawMessage `json:"items"`
}

// said returns the text of the turn's messages.
func (r turn) said() string {
	var said strings.Builder
	for _, encoded := range r.Items {
		var item struct{ Type, Text string }
		if json.Unmarshal(encoded, &item) == nil && item.Type == "message" {
			said.WriteString(item.Text)
		}
	}
	return said.String()
}

// tools returns the turn's tool call items as JSON.
func (r turn) tools() string {
	var tools strings.Builder
	for _, encoded := range r.Items {
		var item struct{ Type string }
		if json.Unmarshal(encoded, &item) == nil && item.Type == "tool_call" {
			tools.Write(encoded)
		}
	}
	return tools.String()
}

// activity is the URI of the extension with which an agent tells a turn as
// Aviary records it.
const activity = "https://github.com/baleian/aviary/blob/main/docs/src/content/docs/reference/extensions/activity/v1.md"

// reaching returns a client of the agent over the binding, which sends as
// the user and asks for the extensions, if any.
func reaching(t *testing.T, served agent, user string, binding a2a.TransportProtocol, extensions ...string) *a2aclient.Client {
	t.Helper()
	authorized := &http.Client{Transport: as{user, strings.Join(extensions, ", ")}}
	at := []*a2a.AgentInterface{a2a.NewAgentInterface(apiURL+"/a2a/agents/"+served.id, binding)}
	reached, err := a2aclient.NewFromEndpoints(ctx, at, a2aclient.WithJSONRPCTransport(authorized), a2aclient.WithRESTTransport(authorized))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reached.Destroy() })
	return reached
}

// conversing returns a client of the session's agent that sends as the user,
// as the web UI does: over the HTTP+JSON binding, and asking for the turns as
// Aviary records them.
func conversing(t *testing.T, session, user string) *a2aclient.Client {
	t.Helper()
	var read struct {
		AgentID string `json:"agent_id"`
	}
	if status := request(t, "GET", "/v1/sessions/"+session, "", &read); status != http.StatusOK {
		t.Fatalf("GET session %s: status %d, want 200", session, status)
	}
	return reaching(t, agent{read.AgentID}, user, a2a.TransportProtocolHTTPJSON, activity)
}

// saying returns the message with the text and the parts for the session.
func saying(session, text string, more ...*a2a.Part) *a2a.Message {
	message := a2a.NewMessage(a2a.MessageRoleUser, append([]*a2a.Part{a2a.NewTextPart(text)}, more...)...)
	message.ContextID = session
	return message
}

// turnIn returns the turn that the task has for a client that asks for the
// activity extension.
func turnIn(t *testing.T, task *a2a.Task) turn {
	t.Helper()
	encoded, err := json.Marshal(task.Metadata[activity])
	if err != nil {
		t.Fatal(err)
	}
	var told turn
	if err := json.Unmarshal(encoded, &told); err != nil || told.ID != string(task.ID) {
		t.Fatalf("the task %s tells the turn %s: %v", task.ID, encoded, err)
	}
	return told
}

// codeOf returns the code of the API's error that the refusal of an A2A
// request names, if it names one.
func codeOf(err error) string {
	var refusal *a2a.Error
	if !errors.As(err, &refusal) {
		return ""
	}
	named, _ := refusal.ErrorInfo().Value["metadata"].(map[string]string)
	return named["code"]
}

// tell sends the message without waiting for its turn to end, as the web UI
// does, and returns the turn.
func tell(t *testing.T, to *a2aclient.Client, message *a2a.Message) (turn, error) {
	t.Helper()
	result, err := to.SendMessage(ctx, &a2a.SendMessageRequest{Message: message, Config: &a2a.SendMessageConfig{ReturnImmediately: true}})
	if err != nil {
		return turn{}, err
	}
	task, isTask := result.(*a2a.Task)
	if !isTask {
		t.Fatalf("the message was answered with %+v, want a task", result)
	}
	return turnIn(t, task), nil
}

// send sends a message to the session, as the web UI does: its sender shows
// the surfaces that agents draw. It returns the message's turn.
func send(t *testing.T, session, text string) turn {
	t.Helper()
	accepted, err := tell(t, conversing(t, session, administrator), shows(saying(session, text)))
	if err != nil {
		t.Fatalf("send %q: %v", text, err)
	}
	return accepted
}

// record returns the turn as it is now.
func record(t *testing.T, of turn) turn {
	t.Helper()
	task, err := conversing(t, of.SessionID, administrator).GetTask(ctx, &a2a.GetTaskRequest{ID: a2a.TaskID(of.ID)})
	if err != nil {
		t.Fatalf("read turn %s: %v", of.ID, err)
	}
	return turnIn(t, task)
}

// turns returns the newest turns of the session, at most so many, newest
// first and with their items.
func turns(t *testing.T, session string, most int) []turn {
	t.Helper()
	listed, err := conversing(t, session, administrator).ListTasks(ctx, &a2a.ListTasksRequest{ContextID: session, PageSize: most, IncludeArtifacts: true})
	if err != nil {
		t.Fatalf("list the turns of session %s: %v", session, err)
	}
	turns := make([]turn, len(listed.Tasks))
	for i, task := range listed.Tasks {
		turns[i] = turnIn(t, task)
	}
	return turns
}

// stop asks the agent to stop the turn, and returns the task of the turn as
// the agent answers with it: once the turn has ended.
func stop(t *testing.T, of turn) (*a2a.Task, error) {
	t.Helper()
	stopping, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	return conversing(t, of.SessionID, administrator).CancelTask(stopping, &a2a.CancelTaskRequest{ID: a2a.TaskID(of.ID)})
}

// heard is what a client knows of a turn by the streams of its task: the
// state of the task, and what the agent has said.
type heard struct {
	state a2a.TaskState
	said  string
}

// reader follows a turn as a client does: by the stream of its task, which
// begins with the task as it is and then tells what happens. A stream ends
// with the turn, and also where the turn waits for an answer and when its
// Supervisor goes: the reader then subscribes again.
type reader struct {
	turn  turn
	heard chan heard
}

func read(t *testing.T, sent turn) *reader {
	t.Helper()
	remote := conversing(t, sent.SessionID, administrator)
	following, stop := context.WithTimeout(ctx, patience)
	t.Cleanup(stop)
	r := &reader{turn: sent, heard: make(chan heard, 100000)}
	go func() {
		defer close(r.heard)
		id := a2a.TaskID(sent.ID)
		for following.Err() == nil {
			var now heard
			for update, err := range remote.SubscribeToTask(following, &a2a.SubscribeToTaskRequest{ID: id}) {
				if err != nil {
					break
				}
				switch update := update.(type) {
				case *a2a.Task:
					now = heard{update.Status.State, saidIn(update)}
				case *a2a.TaskStatusUpdateEvent:
					now.state = update.Status.State
				case *a2a.TaskArtifactUpdateEvent:
					if !update.Append {
						now.said = ""
					}
					for _, part := range update.Artifact.Parts {
						now.said += part.Text()
					}
				}
				r.heard <- now
			}
			if now.state.Terminal() {
				return
			}
			// A task that has ended has no stream.
			if task, err := remote.GetTask(following, &a2a.GetTaskRequest{ID: id}); err == nil && task.Status.State.Terminal() {
				r.heard <- heard{task.Status.State, saidIn(task)}
				return
			}
			time.Sleep(time.Second)
		}
	}()
	return r
}

// until waits for holds to report true of what the reader has heard of the
// turn.
func (r *reader) until(t *testing.T, what string, holds func(heard) bool) {
	t.Helper()
	var last heard
	deadline := time.After(patience)
	for {
		select {
		case next, open := <-r.heard:
			if !open {
				t.Fatalf("the reader of turn %s gave up before the turn %s; it is %q and said %q", r.turn.ID, what, last.state, last.said)
			}
			if last = next; holds(next) {
				return
			}
		case <-deadline:
			t.Fatalf("after %s, turn %s has not %s; it is %q and said %q", patience, r.turn.ID, what, last.state, last.said)
		}
	}
}

// said waits until the agent has said text.
func (r *reader) said(t *testing.T, text string) {
	t.Helper()
	r.until(t, "said "+text, func(now heard) bool { return strings.Contains(now.said, text) })
}

// waits waits until the turn waits for an answer.
func (r *reader) waits(t *testing.T) {
	t.Helper()
	r.until(t, "waited for an answer", func(now heard) bool { return now.state == a2a.TaskStateInputRequired })
}

// end waits for the turn to end, and returns it as it ended.
func (r *reader) end(t *testing.T) turn {
	t.Helper()
	r.until(t, "ended", func(now heard) bool { return now.state.Terminal() })
	return record(t, r.turn)
}

// change is a session as its project's change stream sends it.
type change struct {
	ID       string `json:"id"`
	Sandbox  string `json:"sandbox"`
	LastTurn struct {
		ID    string `json:"id"`
		State string `json:"state"`
	} `json:"last_turn"`
}

// watch follows the changes of the project's sessions from now on. The
// channel is closed when the stream ends.
func watch(t *testing.T, project string) <-chan change {
	t.Helper()
	following, stop := context.WithTimeout(ctx, patience)
	t.Cleanup(stop)
	response, err := call(following, administrator, "GET", "/v1/projects/"+project+"/events", "")
	if err != nil {
		t.Fatalf("watch project %s: %v", project, err)
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		t.Fatalf("watch project %s: got status %d, want 200", project, response.StatusCode)
	}
	changes := make(chan change, 1000)
	go func() {
		defer close(changes)
		defer response.Body.Close()
		lines := bufio.NewScanner(response.Body)
		lines.Buffer(nil, 1<<20)
		for lines.Scan() {
			data, found := strings.CutPrefix(lines.Text(), "data: ")
			var sent change
			if found && json.Unmarshal([]byte(data), &sent) == nil {
				changes <- sent
			}
		}
	}()
	return changes
}

// run sends a message to the session, waits for its turn to complete, and
// returns the turn.
func run(t *testing.T, session, text string) turn {
	t.Helper()
	accepted := send(t, session, text)
	ended := read(t, accepted).end(t)
	if ended.State != "completed" {
		t.Fatalf("turn %s for %q ended as %s %v, want completed", accepted.ID, text, ended.State, ended.Failure)
	}
	return ended
}

// The cluster.

func pods(t *testing.T, namespace, selector string) []corev1.Pod {
	t.Helper()
	pods, err := cluster.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		t.Fatal(err)
	}
	return pods.Items
}

// running returns the pods of the component that are not terminating.
func running(t *testing.T, component string) []corev1.Pod {
	t.Helper()
	var running []corev1.Pod
	for _, pod := range pods(t, system, "app.kubernetes.io/component="+component) {
		if pod.DeletionTimestamp == nil {
			running = append(running, pod)
		}
	}
	return running
}

// metrics returns the metrics of all running pods of the component together.
func metrics(t *testing.T, component string) string {
	t.Helper()
	var metrics strings.Builder
	for _, pod := range running(t, component) {
		read, err := cluster.CoreV1().RESTClient().Get().Namespace(system).Resource("pods").
			Name(pod.Name + ":9092").SubResource("proxy").Suffix("metrics").Do(ctx).Raw()
		if err != nil {
			t.Fatalf("get metrics of %s: %v", pod.Name, err)
		}
		metrics.Write(read)
	}
	return metrics.String()
}

// sandboxState returns what the session says of its sandbox: awake, asleep
// or lost, or nothing if it has none.
func sandboxState(t *testing.T, session string) string {
	t.Helper()
	var read struct{ Sandbox string }
	if status := request(t, "GET", "/v1/sessions/"+session, "", &read); status != http.StatusOK {
		t.Fatalf("GET session %s: status %d, want 200", session, status)
	}
	return read.Sandbox
}

// total sums the samples in metrics whose name and labels start with series.
func total(metrics, series string) float64 {
	var sum float64
	for _, line := range strings.Split(metrics, "\n") {
		name, value, _ := strings.Cut(line, " ")
		if strings.HasPrefix(name, series) {
			var number float64
			fmt.Sscan(value, &number)
			sum += number
		}
	}
	return sum
}

// words returns count words, w1 to wN, and the drawl message that has the
// model say them.
func words(count int) (said, message string) {
	var all []string
	for i := 1; i <= count; i++ {
		all = append(all, fmt.Sprintf("w%d", i))
	}
	said = strings.Join(all, " ")
	return said, "drawl " + said
}

// egressLog returns the JSON lines of the egress gateway's access log.
func egressLog(t *testing.T) []map[string]any {
	t.Helper()
	var lines []map[string]any
	for _, pod := range pods(t, "ate-system", "app=atenet-egress") {
		raw, err := cluster.CoreV1().Pods(pod.Namespace).GetLogs(pod.Name, &corev1.PodLogOptions{Container: "envoy"}).DoRaw(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range strings.Split(string(raw), "\n") {
			var line map[string]any
			if json.Unmarshal([]byte(text), &line) == nil {
				lines = append(lines, line)
			}
		}
	}
	return lines
}
