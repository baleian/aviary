// Package e2e tests that Aviary's parts work together as the chart installs
// them in a cluster. `make e2e` makes a kind cluster, installs Aviary with the
// values in this directory and the mock model server, and runs the tests:
// those of an installation without sign-in, and after `make keycloak` those
// of one where callers sign in. It deletes the cluster if they pass.
//
// The model endpoint is mock-llm, which follows a script: each message to a
// session is an instruction. See test/mock-llm/main.go.
package e2e

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"

	v1 "aviary/api/v1"
)

const (
	// system is the namespace of the installation.
	system = "aviary-system"
	// patience is how long a test waits for a turn to end, which includes
	// starting the sandbox for the first turn of a session, and the slowest
	// drawl of the tests.
	patience = 3 * time.Minute
	// soon is how long a test waits for what should follow at once.
	soon = 30 * time.Second
)

var (
	ctx     = context.Background()
	cluster *kubernetes.Clientset
	// resources reaches the cluster's resources of any kind, such as Spaces.
	resources dynamic.Interface
	// apiURL is the Aviary API at a node port of the cluster.
	apiURL = os.Getenv("AVIARY_E2E_API")
	// harnesses are the names of the harnesses to test. Tests that do not
	// depend on the harness use the first.
	harnesses = strings.Fields(os.Getenv("AVIARY_E2E_HARNESSES"))
	// keycloakURL is the Keycloak of make keycloak at a node port of the
	// cluster.
	keycloakURL = os.Getenv("AVIARY_E2E_KEYCLOAK")
	// signingIn is set where callers sign in.
	signingIn bool
)

func TestMain(m *testing.M) {
	kubeconfig := os.Getenv("AVIARY_E2E_KUBECONFIG")
	if kubeconfig == "" || apiURL == "" || len(harnesses) == 0 {
		fmt.Fprintln(os.Stderr, "AVIARY_E2E_KUBECONFIG, AVIARY_E2E_API and AVIARY_E2E_HARNESSES must be set: run the tests with `make e2e`")
		os.Exit(1)
	}
	config, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	if err == nil {
		// The parallel tests ask the API server often.
		config.QPS, config.Burst = 100, 200
		cluster, err = kubernetes.NewForConfig(config)
	}
	if err == nil {
		resources, err = dynamic.NewForConfig(config)
	}
	if err == nil {
		signingIn, err = asksForTokens()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

// asksForTokens reports whether the API refuses a request without a token,
// as it does where callers sign in.
func asksForTokens() (bool, error) {
	response, err := http.Get(apiURL + "/v1/me")
	if err != nil {
		return false, err
	}
	response.Body.Close()
	return response.StatusCode == http.StatusUnauthorized, nil
}

// eventually waits for holds to report true, and fails the test with what if
// it does not in time.
func eventually(t *testing.T, within time.Duration, what string, holds func() bool) {
	t.Helper()
	for deadline := time.Now().Add(within); !holds(); time.Sleep(500 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("after %s, %s", within, what)
		}
	}
}

// event is a server-sent event of a stream that a test follows.
type event struct{ name, data string }

// follow follows the stream of server-sent events at the path of the API,
// until the test ends.
func follow(t *testing.T, path string) <-chan event {
	t.Helper()
	following, stop := context.WithCancel(ctx)
	t.Cleanup(stop)
	sent, err := http.NewRequestWithContext(following, http.MethodGet, apiURL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(sent)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		t.Fatalf("GET %s: status %d", path, response.StatusCode)
	}
	// The streams of a space tell what the other tests change too, which the
	// buffer holds until the test reads it.
	told := make(chan event, 10000)
	go func() {
		defer close(told)
		defer response.Body.Close()
		lines := bufio.NewScanner(response.Body)
		lines.Buffer(nil, 1<<20)
		var next event
		for lines.Scan() {
			switch line := lines.Text(); {
			case strings.HasPrefix(line, "event: "):
				next.name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				next.data = strings.TrimPrefix(line, "data: ")
			case line == "" && next.name != "":
				told <- next
				next = event{}
			}
		}
	}()
	return told
}

// toldOf waits for an event of the name, of the stream, whose data has the
// text.
func toldOf(t *testing.T, told <-chan event, name, text string) {
	t.Helper()
	deadline := time.After(time.Minute)
	for {
		select {
		case got, open := <-told:
			if !open {
				t.Fatalf("the stream ended before a %s event with %s", name, text)
			}
			if got.name == name && strings.Contains(got.data, text) {
				return
			}
		case <-deadline:
			t.Fatalf("no %s event with %s in a minute", name, text)
		}
	}
}

// The API under /v1.

// request sends a request to the API and returns the status code. If into is
// not nil, the response body is decoded into it.
func request(t *testing.T, method, path, body string, into any) int {
	t.Helper()
	return requestAs(t, "", method, path, body, into)
}

// requestAs sends a request to the API with the token, as request does.
func requestAs(t *testing.T, token, method, path, body string, into any) int {
	t.Helper()
	status, answer := exchange(t, token, method, path, body)
	if into != nil && status < 300 {
		if err := json.Unmarshal(answer, into); err != nil {
			t.Fatalf("%s %s: decode %s: %v", method, path, answer, err)
		}
	}
	return status
}

func exchange(t *testing.T, token, method, path, body string) (int, []byte) {
	t.Helper()
	sent, err := http.NewRequestWithContext(ctx, method, apiURL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		sent.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		sent.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := http.DefaultClient.Do(sent)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, answer
}

// followSession follows the events of the session with the token, and
// returns its task events as they come. The stream ends with the test.
func followSession(t *testing.T, token, session string) <-chan v1.SessionEvent {
	t.Helper()
	following, stop := context.WithCancel(ctx)
	t.Cleanup(stop)
	sent, err := http.NewRequestWithContext(following, http.MethodGet, apiURL+"/v1/sessions/"+session+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	sent.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(sent)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		t.Fatalf("follow the events of session %s: status %d", session, response.StatusCode)
	}
	told := make(chan v1.SessionEvent)
	go func() {
		defer close(told)
		defer response.Body.Close()
		lines := bufio.NewScanner(response.Body)
		lines.Buffer(nil, 1<<20)
		var name string
		for lines.Scan() {
			if named, isName := strings.CutPrefix(lines.Text(), "event: "); isName {
				name = named
				continue
			}
			data, isData := strings.CutPrefix(lines.Text(), "data: ")
			var event v1.SessionEvent
			// The session and its context are told too.
			if !isData || name != "task" || json.Unmarshal([]byte(data), &event) != nil {
				continue
			}
			select {
			case told <- event:
			case <-following.Done():
				return
			}
		}
	}()
	return told
}

// create creates a resource and returns its ID.
func create(t *testing.T, path string, resource any) string {
	t.Helper()
	return createAs(t, "", path, resource)
}

// createAs creates a resource with the token, as create does.
func createAs(t *testing.T, token, path string, resource any) string {
	t.Helper()
	body, err := json.Marshal(resource)
	if err != nil {
		t.Fatal(err)
	}
	var created struct{ ID string }
	if status := requestAs(t, token, "POST", path, string(body), &created); status != http.StatusCreated {
		t.Fatalf("POST %s %s: status %d, want 201", path, body, status)
	}
	return created.ID
}

// The mock model server. It accepts model requests only with mockKey, which
// the sandboxes do not hold: the egress gateway puts it into their model
// requests. It is also an MCP server at mcpHost, and serves a Python package
// at probeURL. Sandboxes reach it by its full name, which their egress
// policy allows.
const (
	mockHost = "mock-llm.aviary-e2e.svc.cluster.local"
	mcpHost  = "mock-mcp.aviary-e2e.svc.cluster.local"
	mockURL  = "http://" + mockHost + "/v1"
	mockKey  = "mock-llm-key"
	probeURL = "http://" + mockHost + "/packages/aviary_probe-1.0-py3-none-any.whl"
)

// provider registers the mock model server as a provider with the key, as a
// secret, and returns its ID.
func provider(t *testing.T, key string) string {
	t.Helper()
	return create(t, "/v1/providers", v1.Provider{Name: "mock", URL: mockURL, APIKey: secret(key)})
}

// secret returns the value as a secret, which the installation stores
// encrypted.
func secret(value string) *v1.Credential {
	return &v1.Credential{Secret: &v1.Secret{Value: value}}
}

// agentOf registers an agent of the harness, with a model of a new provider
// of the mock model server, as changed by more, and returns its ID.
func agentOf(t *testing.T, harness string, more ...func(*v1.Agent)) string {
	t.Helper()
	agent := v1.Agent{Name: "e2e " + harness, Harness: harness, Provider: provider(t, mockKey), Model: "mock"}
	for _, change := range more {
		change(&agent)
	}
	return create(t, "/v1/agents", agent)
}

// instruct changes the agent's instructions. The next turn of each of its
// sessions needs a new harness.
func instruct(t *testing.T, agent, instructions string) {
	t.Helper()
	var changed v1.Agent
	request(t, "GET", "/v1/agents/"+agent, "", &changed)
	changed.Instructions = instructions
	body, err := json.Marshal(changed)
	if err != nil {
		t.Fatal(err)
	}
	if status := request(t, "PUT", "/v1/agents/"+agent, string(body), nil); status != http.StatusOK {
		t.Fatalf("change the agent's instructions: status %d", status)
	}
}

// A2A.

// activity is the URI of the extension with which an agent tells a turn as
// Aviary records it.
const activity = "https://github.com/baleian/aviary/blob/main/docs/src/content/docs/reference/extensions/activity/v1.md"

// extending sends requests that ask for the activity extension, with the
// token if there is one.
type extending struct {
	token string
}

func (e extending) RoundTrip(request *http.Request) (*http.Response, error) {
	request = request.Clone(request.Context())
	request.Header.Set("A2A-Extensions", activity)
	if e.token != "" {
		request.Header.Set("Authorization", "Bearer "+e.token)
	}
	return http.DefaultTransport.RoundTrip(request)
}

// remoteAs returns a client of the agent that asks for the activity
// extension, and sends the token if there is one.
func remoteAs(t *testing.T, token, agent string) *a2aclient.Client {
	t.Helper()
	client := &http.Client{Transport: extending{token}}
	served := []*a2a.AgentInterface{a2a.NewAgentInterface(apiURL+"/a2a/agents/"+agent, a2a.TransportProtocolHTTPJSON)}
	made, err := a2aclient.NewFromEndpoints(ctx, served, a2aclient.WithRESTTransport(client))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { made.Destroy() })
	return made
}

// turn is a turn as its agent tells it to a client of the activity
// extension.
type turn struct {
	ID         string                           `json:"id"`
	SessionID  string                           `json:"session_id"`
	Seq        int                              `json:"seq"`
	Sender     struct{ Issuer, Subject string } `json:"sender"`
	State      string                           `json:"state"`
	Incomplete bool                             `json:"incomplete"`
	StartedAt  *time.Time                       `json:"started_at"`
	EndedAt    *time.Time                       `json:"ended_at"`
	StopReason string                           `json:"stop_reason"`
	Failure    map[string]any                   `json:"failure"`
	Usage      map[string]int64                 `json:"usage"`
	Items      []json.RawMessage                `json:"items"`
}

// said returns what the agent said in the turn.
func (r turn) said() string {
	var said strings.Builder
	for _, encoded := range r.Items {
		var item struct{ Type, Text string }
		json.Unmarshal(encoded, &item)
		if item.Type == "message" {
			said.WriteString(item.Text)
		}
	}
	return said.String()
}

// tools returns the turn's tool calls as JSON.
func (r turn) tools() string {
	var calls []string
	for _, encoded := range r.Items {
		var item struct{ Type string }
		json.Unmarshal(encoded, &item)
		if item.Type == "tool_call" {
			calls = append(calls, string(encoded))
		}
	}
	return strings.Join(calls, "\n")
}

// checkTimes checks when the turn's tool calls began and ended, which its
// sandbox tells by a clock of its own, against the turn's time.
func checkTimes(t *testing.T, of turn) {
	t.Helper()
	calls := itemsOf(t, of, "tool_call")
	if len(calls) == 0 {
		t.Errorf("the turn %s called no tool", of.ID)
	}
	for _, call := range calls {
		began, err := time.Parse(time.RFC3339, fmt.Sprint(call["started_at"]))
		ended, unended := time.Parse(time.RFC3339, fmt.Sprint(call["ended_at"]))
		if err != nil || unended != nil || ended.Before(began) ||
			began.Before(of.StartedAt.Add(-time.Second)) || ended.After(of.EndedAt.Add(time.Second)) {
			t.Errorf("a tool call from %v until %v, in a turn from %s until %s", call["started_at"], call["ended_at"], of.StartedAt, of.EndedAt)
		}
	}
}

// turnOf returns the turn that the task has for a client of the activity
// extension.
func turnOf(t *testing.T, task *a2a.Task) turn {
	t.Helper()
	encoded, err := json.Marshal(task.Metadata[activity])
	if err != nil {
		t.Fatal(err)
	}
	var told turn
	if err := json.Unmarshal(encoded, &told); err != nil || told.ID == "" {
		t.Fatalf("the task %s tells the turn %s: %v", task.ID, encoded, err)
	}
	return told
}

// conversation is a session of an agent, which begins with its first
// message.
type conversation struct {
	t       *testing.T
	agent   string
	remote  *a2aclient.Client
	session string
}

// talk returns a conversation with the agent. The session ends when the test
// does, which deletes its sandbox.
func talk(t *testing.T, agent string) *conversation {
	return talkAs(t, "", agent)
}

// talkAs returns a conversation with the agent as talk does, of the caller
// with the token.
func talkAs(t *testing.T, token, agent string) *conversation {
	c := &conversation{t: t, agent: agent, remote: remoteAs(t, token, agent)}
	t.Cleanup(func() {
		if c.session != "" {
			requestAs(t, token, "DELETE", "/v1/sessions/"+c.session, "", nil)
		}
	})
	return c
}

// send sends a message of the text and the parts without waiting for its
// turn, and returns the turn's task.
func (c *conversation) send(text string, parts ...*a2a.Part) *a2a.Task {
	c.t.Helper()
	return c.tell(a2a.NewMessage(a2a.MessageRoleUser, append([]*a2a.Part{a2a.NewTextPart(text)}, parts...)...))
}

// tell sends the message to the session without waiting for its turn, and
// returns the turn's task.
func (c *conversation) tell(message *a2a.Message) *a2a.Task {
	c.t.Helper()
	message.ContextID = c.session
	result, err := c.remote.SendMessage(ctx, &a2a.SendMessageRequest{Message: message, Config: &a2a.SendMessageConfig{ReturnImmediately: true}})
	if err != nil {
		c.t.Fatalf("send %v: %v", message.Parts, err)
	}
	task, isTask := result.(*a2a.Task)
	if !isTask {
		c.t.Fatalf("send %v returned %T, want a task", message.Parts, result)
	}
	c.session = task.ContextID
	return task
}

// end waits for the turn of the task to end, and returns it.
func (c *conversation) end(task a2a.TaskID) turn {
	c.t.Helper()
	var ended turn
	eventually(c.t, patience, "the turn "+string(task)+" did not end", func() bool {
		read, err := c.remote.GetTask(ctx, &a2a.GetTaskRequest{ID: task})
		if err != nil {
			c.t.Fatalf("get task %s: %v", task, err)
		}
		ended = turnOf(c.t, read)
		switch ended.State {
		case "completed", "failed", "cancelled", "expired":
			return true
		}
		return false
	})
	return ended
}

// run sends the message, waits for its turn to end, and returns the turn,
// which must have completed.
func (c *conversation) run(text string) turn {
	c.t.Helper()
	ended := c.end(c.send(text).ID)
	if ended.State != "completed" {
		c.t.Fatalf("the turn of %q ended as %s %v, want completed", text, ended.State, ended.Failure)
	}
	return ended
}

// sessionOf returns the session.
func sessionOf(t *testing.T, id string) v1.Session {
	t.Helper()
	var session v1.Session
	if status := request(t, "GET", "/v1/sessions/"+id, "", &session); status != http.StatusOK {
		t.Fatalf("GET session %s: status %d", id, status)
	}
	return session
}

// workOf returns the session's background work, or the work that has ended.
func workOf(t *testing.T, session string, ended bool) v1.SessionWork {
	t.Helper()
	var work v1.SessionWork
	path := fmt.Sprintf("/v1/sessions/%s/work?ended=%t", session, ended)
	if status := request(t, "GET", path, "", &work); status != http.StatusOK {
		t.Fatalf("GET %s: status %d", path, status)
	}
	return work
}

// toldBy returns what the command printed, or what the subagent said, after
// the position in its events, and the position of the last one.
func toldBy(t *testing.T, session string, work v1.Work, after int64) (string, int64) {
	t.Helper()
	var page v1.WorkEvents
	path := fmt.Sprintf("/v1/sessions/%s/work/%s/events?after=%d", session, work.ID, after)
	if status := request(t, "GET", path, "", &page); status != http.StatusOK || page.More {
		t.Fatalf("GET %s: status %d, more events %t", path, status, page.More)
	}
	var told strings.Builder
	for _, event := range page.Events {
		var data struct {
			Text   string
			Data   []byte
			Output *struct{ Data []byte }
		}
		if err := json.Unmarshal(event.Data, &data); err != nil {
			t.Fatalf("%s event %s: %v", event.Type, event.Data, err)
		}
		told.WriteString(data.Text)
		told.Write(data.Data)
		if data.Output != nil {
			told.Write(data.Output.Data)
		}
	}
	return told.String(), max(after, page.Last)
}

// The cluster.

// pods returns the running pods in the namespace that match the selector.
func pods(t *testing.T, namespace, selector string) []corev1.Pod {
	t.Helper()
	listed, err := cluster.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: selector, FieldSelector: "status.phase=Running"})
	if err != nil {
		t.Fatal(err)
	}
	return listed.Items
}

// metrics returns the metrics of the running pods of the component of the
// installation together.
func metrics(t *testing.T, component string) string {
	t.Helper()
	var all strings.Builder
	for _, pod := range pods(t, system, "app.kubernetes.io/name=aviary,app.kubernetes.io/component="+component) {
		all.WriteString(podMetrics(t, pod.Name))
	}
	return all.String()
}

func podMetrics(t *testing.T, name string) string {
	t.Helper()
	read, err := cluster.CoreV1().RESTClient().Get().Namespace(system).Resource("pods").
		Name(name + ":9092").SubResource("proxy").Suffix("metrics").Do(ctx).Raw()
	if err != nil {
		t.Fatalf("get the metrics of %s: %v", name, err)
	}
	return string(read)
}

// total sums the samples in the metrics whose name and labels begin with
// series.
func total(metrics, series string) float64 {
	sum := 0.0
	for _, line := range strings.Split(metrics, "\n") {
		if !strings.HasPrefix(line, series) {
			continue
		}
		var value float64
		if _, err := fmt.Sscan(line[strings.LastIndexByte(line, ' ')+1:], &value); err == nil {
			sum += value
		}
	}
	return sum
}

// egressLog returns the lines of the egress gateway's access log, as JSON
// objects.
func egressLog(t *testing.T) []map[string]any {
	t.Helper()
	return logOf(t, "ate-system", "app=atenet-egress", "envoy")
}

// supervisorLog returns the lines of the Supervisors' logs, as JSON objects.
func supervisorLog(t *testing.T) []map[string]any {
	t.Helper()
	return logOf(t, system, "app.kubernetes.io/name=aviary,app.kubernetes.io/component=supervisor", "supervisor")
}

// logOf returns the JSON lines of the container's log, in the pods of the
// namespace that match the selector.
func logOf(t *testing.T, namespace, selector, container string) []map[string]any {
	t.Helper()
	var lines []map[string]any
	for _, pod := range pods(t, namespace, selector) {
		raw, err := cluster.CoreV1().Pods(namespace).GetLogs(pod.Name, &corev1.PodLogOptions{Container: container}).Do(ctx).Raw()
		if err != nil {
			t.Fatalf("get the log of %s: %v", pod.Name, err)
		}
		scanner := bufio.NewScanner(bytes.NewReader(raw))
		scanner.Buffer(make([]byte, 64<<10), 1<<20)
		for scanner.Scan() {
			var line map[string]any
			if json.Unmarshal(scanner.Bytes(), &line) == nil {
				lines = append(lines, line)
			}
		}
	}
	return lines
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
