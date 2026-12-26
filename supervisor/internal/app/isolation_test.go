package app

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/objects/objectstest"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/sandbox/runnertest"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

func (i *installation) smallPool(name string) *store.Store {
	i.t.Helper()
	database, err := url.Parse(i.database)
	if err != nil {
		i.t.Fatal(err)
	}
	query := database.Query()
	query.Set("application_name", name)
	query.Set("pool_max_conns", "4")
	database.RawQuery = query.Encode()
	return storetest.Open(i.t, database.String())
}

func (s *supervisor) agentAs(token string) string {
	s.t.Helper()
	var p v1.Provider
	var agent v1.Agent
	s.requestAs(token, "POST", "/v1/providers", `{"name":"models","url":"https://models.example.com/v1"}`, &p)
	s.requestAs(token, "POST", "/v1/agents", `{"name":"chat","harness":"opencode","model":"chat","provider":"`+p.ID+`"}`, &agent)
	return agent.ID
}

// Stall only the provider list. Neither acting on existing tasks nor reading
// a different table needs that lock, even on a small connection pool.
func TestControlDuringBlockedReads(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	open := func(name string) *supervisor {
		replica := *i
		replica.store = i.smallPool(name)
		return replica.supervisor()
	}
	a, b := open("first"), open("second")
	token := func(user string) string {
		return issuer.TokenWith(t, map[string]any{"sub": user, "groups": []string{"aviary-admins"}})
	}
	bob := token("bob")
	agent := a.agentAs(bob)
	rest := a.remoteAs(agent, bob)
	rpc := b.remoteVia(agent, a2a.TransportProtocolJSONRPC, bearing{bob, httpClient.Transport})
	head, runner := a.approval(rest, "wait")
	queued := tell(t, rpc, saying(head.ContextID, "next"))
	other, asking := a.approval(rest, "wait")
	later := tell(t, rpc, saying(other.ContextID, "next"))

	waiting, unlock := storetest.Stall(t, i.database, "providers")
	var reads sync.WaitGroup
	defer reads.Wait()
	defer unlock()
	block := func(user string, count int) {
		who := token(user)
		for _, s := range []*supervisor{a, b} {
			for range count {
				reads.Go(func() {
					if status, _ := s.requestAs(who, "GET", "/v1/providers", "", nil); status != http.StatusOK {
						t.Errorf("a read that was late: %d", status)
					}
				})
			}
		}
	}
	cancel := func(ctx context.Context, id a2a.TaskID) error {
		got, err := rpc.CancelTask(ctx, &a2a.CancelTaskRequest{ID: id})
		if err == nil && got.Status.State != a2a.TaskStateCanceled {
			err = fmt.Errorf("the task is %s", got.Status.State)
		}
		return err
	}
	answer := func(ctx context.Context, asked *a2a.Task) error {
		_, err := rest.SendMessage(ctx, &a2a.SendMessageRequest{Message: answering(t, asked, "1", "once"), Config: &a2a.SendMessageConfig{ReturnImmediately: true}})
		return err
	}
	// Both at once, on a Supervisor each.
	act := func(ctx context.Context, cancelled a2a.TaskID, asked *a2a.Task) <-chan error {
		done := make(chan error, 2)
		go func() { done <- cancel(ctx, cancelled) }()
		go func() { done <- answer(ctx, asked) }()
		return done
	}

	// One caller cannot take every place.
	block("alice", 8)
	eventually(t, "a reader waits on both pools", func() bool { return waiting() == 2 })
	action, stop := context.WithTimeout(t.Context(), 2*time.Second)
	defer stop()
	acted := act(action, queued.ID, head)
	for range 2 {
		if err := <-acted; err != nil {
			t.Error(err)
		}
	}
	if id, option := runner.Answered(t); id != "1" || option != "once" {
		t.Fatal(id, option)
	}
	if got := task(t, rest, queued.ID); got.Status.State != a2a.TaskStateCanceled {
		t.Fatal(got.Status)
	}

	// Two can, but not the reserve. Only what the two answer is late then.
	block("carol", 1)
	eventually(t, "every ordinary place is taken", func() bool { return waiting() == 4 })
	acted = act(t.Context(), later.ID, other)
	if id, option := asking.Answered(t); id != "1" || option != "once" {
		t.Fatal(id, option)
	}
	eventually(t, "the cancellation takes effect", func() bool {
		turn, err := i.store.Turn(t.Context(), uuid.MustParse(string(later.ID)))
		return err == nil && turn.State == store.TurnCancelled
	})
	select {
	case err := <-acted:
		t.Error("answered without a place in the database:", err)
	default:
	}
	unlock()
	for range 2 {
		if err := <-acted; err != nil {
			t.Error("late:", err)
		}
	}
}

func (s *supervisor) approval(remote *a2aclient.Client, text string) (*a2a.Task, *runnertest.Turn) {
	t := s.t
	t.Helper()
	head := tell(t, remote, saying("", text))
	runner := s.service.TurnWith(t, string(head.ID))
	runner.Tell("started", started)
	runner.Tell("approval.requested", asks)
	eventually(t, "approval requested", func() bool { return task(t, remote, head.ID).Status.State == a2a.TaskStateInputRequired })
	return head, runner
}

func checkBusyTask(t *testing.T, err error, id a2a.TaskID) {
	t.Helper()
	var refusal *a2a.Error
	if codeOf(err) != "task_response_busy" || !errors.As(err, &refusal) {
		t.Fatalf("expected a busy response for %s, got %v", id, err)
	}
	meta, _ := refusal.ErrorInfo().Value["metadata"].(map[string]string)
	if meta["taskId"] != string(id) {
		t.Fatal(meta)
	}
}

// subscribe opens so many streams of the events at the path.
func (s *supervisor) subscribe(token, path string, count int) {
	t := s.t
	t.Helper()
	for j := range count {
		req, _ := http.NewRequestWithContext(t.Context(), "GET", s.api+path, nil)
		req.Header.Set("A2A-Version", "1.0")
		resp, err := bearing{token, httpClient.Transport}.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("subscription %d to %s: %s", j, path, resp.Status)
		}
	}
}

// fillWork takes every place at work of the caller, with messages of which
// nothing comes after the server has begun to read them, until free is called.
func (s *supervisor) fillWork(token, agent string) (free func()) {
	t := s.t
	t.Helper()
	var held []net.Conn
	for range 32 {
		conn, err := net.Dial("tcp", strings.TrimPrefix(s.api, "http://"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		held = append(held, conn)
		fmt.Fprintf(conn, "POST /a2a/agents/%s HTTP/1.1\r\nHost: aviary\r\nAuthorization: Bearer %s\r\nContent-Type: application/json\r\nContent-Length: 100\r\nExpect: 100-continue\r\n\r\n", agent, token)
		if line, err := bufio.NewReader(conn).ReadString('\n'); err != nil || !strings.Contains(line, "100 Continue") {
			t.Fatalf("the server did not begin to read: %q, %v", line, err)
		}
	}
	if status, _ := s.requestAs(token, "GET", "/v1/me", "", nil); status != http.StatusTooManyRequests {
		t.Fatalf("a request with every place at work taken: %d", status)
	}
	return func() {
		for _, conn := range held {
			conn.Close()
		}
	}
}

// The windows that people keep open take no place of the requests at work.
func TestReadDuringSubscriptions(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	i.config.MaxActiveSessionsPerSender = 0
	s := i.supervisor()
	alice := issuer.TokenWith(t, map[string]any{"sub": "alice", "groups": []string{"aviary-admins"}})
	agent := s.agentAs(alice)
	remote := s.remoteAs(agent, alice)
	watched := tell(t, remote, saying("", "work"))
	i.service.Turn(t).Tell("started", started)
	// More of each kind than there are places.
	s.subscribe(alice, "/v1/spaces/default/events", 35)
	s.subscribe(alice, "/v1/sessions/"+watched.ContextID+"/events", 35)
	s.subscribe(alice, "/a2a/agents/"+agent+"/tasks/"+string(watched.ID)+":subscribe", 35)
	var waiting []func() *a2a.Task
	var runners []*runnertest.Turn
	for range 40 {
		done := sending(t, remote, saying("", "work"))
		waiting = append(waiting, done)
	}
	for range waiting {
		runner := i.service.Turn(t)
		runner.Tell("started", started)
		runners = append(runners, runner)
	}
	if status, _ := s.requestAs(alice, "GET", "/v1/agents", "", nil); status != http.StatusOK {
		t.Errorf("a page of the same person: %d", status)
	}
	if !s.exposes("aviary_open_connections 145", "aviary_requests_refused_total 0") {
		t.Error("the metrics tell of other connections")
	}
	for _, runner := range runners {
		runner.Tell("finished", finished)
	}
	for _, done := range waiting {
		if got := done(); got.Status.State != a2a.TaskStateCompleted {
			t.Fatal(got.Status)
		}
	}
	eventually(t, "the calls are over", func() bool { return s.exposes("aviary_open_connections 105") })
}

// Whatever keeps every place at work of a caller must leave a way to answer
// or stop a task.
func TestControlDuringWork(t *testing.T) {
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			i, issuer := signingIn(t)
			s := i.supervisor()
			token := issuer.TokenWith(t, map[string]any{"sub": "alice", "groups": []string{"aviary-admins"}})
			agent := s.agentAs(token)
			transport := bearing{token, httpClient.Transport}
			remote := s.remoteVia(agent, binding, transport)
			rpc := s.remoteVia(agent, a2a.TransportProtocolJSONRPC, transport)
			head, runner := s.approval(remote, "wait")
			other, waiting := s.approval(remote, "wait")
			running := tell(t, remote, saying("", "stop me"))
			stopping := i.service.TurnWith(t, string(running.ID))
			stopping.Tell("started", started)
			queued := tell(t, remote, saying(head.ContextID, "cancel"))
			free := s.fillWork(token, agent)
			if _, err := rpc.GetTask(t.Context(), &a2a.GetTaskRequest{ID: head.ID}); codeOf(err) != "request_busy" {
				t.Errorf("read in control reserve: %v", err)
			}
			if _, err := remote.SendMessage(t.Context(), &a2a.SendMessageRequest{Message: saying(head.ContextID, "new"), Config: &a2a.SendMessageConfig{ReturnImmediately: true}}); codeOf(err) != "request_busy" {
				t.Errorf("new turn in control reserve: %v", err)
			}
			// These two, and one before them.
			eventually(t, "the refusals count", func() bool { return s.exposes("aviary_requests_refused_total 3") })
			answer := answering(t, head, "1", "once")
			stream := receiving(t, remote.SendStreamingMessage(t.Context(), &a2a.SendMessageRequest{Message: answer}))
			if got := expect[*a2a.Task](stream); got.ID != head.ID || got.Status.State != a2a.TaskStateWorking {
				t.Fatal(got)
			}
			if id, option := runner.Answered(t); id != "1" || option != "once" {
				t.Fatal(id, option)
			}
			done := sending(t, remote, answering(t, other, "1", "once"))
			waiting.Answered(t)
			// Neither the stream nor the blocking send can finish yet.
			start := time.Now()
			cancelled, err := remote.CancelTask(t.Context(), &a2a.CancelTaskRequest{ID: queued.ID})
			if err != nil || cancelled.Status.State != a2a.TaskStateCanceled || time.Since(start) > time.Second {
				t.Errorf("cancel during both waits: %v, %v after %v", cancelled, err, time.Since(start))
			}
			// A third one waits too, until the harness has stopped.
			stopped := make(chan error, 1)
			go func() {
				got, err := remote.CancelTask(t.Context(), &a2a.CancelTaskRequest{ID: running.ID})
				if err == nil && got.Status.State != a2a.TaskStateCanceled {
					err = fmt.Errorf("the task is %s", got.Status.State)
				}
				stopped <- err
			}()
			stopping.Stopped(t)
			stopping.Tell("finished", map[string]string{"stop_reason": "cancelled"})
			if err := <-stopped; err != nil {
				t.Errorf("stop during both waits: %v", err)
			}
			open, err := i.store.OpenTurnRequests(t.Context(), uuid.MustParse(string(head.ID)))
			if err != nil || len(open) != 1 || open[0].AnswerMessageID != string(answer.ID) {
				t.Fatalf("stored answer: %+v, %v", open, err)
			}
			for _, turn := range []*runnertest.Turn{runner, waiting} {
				turn.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
				turn.Tell("message.delta", map[string]string{"text": "done"})
				turn.Tell("finished", finished)
			}
			if got := expect[*a2a.TaskArtifactUpdateEvent](stream); got.Artifact.Parts[0].Text() != "done" {
				t.Fatal(got)
			}
			if last := expect[*a2a.TaskStatusUpdateEvent](stream); last.Status.State != a2a.TaskStateCompleted {
				t.Fatal(last.Status)
			}
			stream.ended()
			if got := done(); got.Status.State != a2a.TaskStateCompleted || said(got) != "done" {
				t.Fatal(got)
			}
			// A new message that stands in line is taken once there is a place.
			time.AfterFunc(200*time.Millisecond, free)
			start = time.Now()
			late := &a2a.SendMessageRequest{Message: saying("", "late"), Config: &a2a.SendMessageConfig{ReturnImmediately: true}}
			if _, err := remote.SendMessage(t.Context(), late); err != nil || time.Since(start) < 100*time.Millisecond {
				t.Errorf("a new message in line: %v after %v", err, time.Since(start))
			}
		})
	}
}

// A caller who has every connection open is refused more, but no request that
// needs none. What a call was for takes effect, and the error names the task.
func TestFullConnections(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	s := i.supervisor()
	alice := issuer.TokenWith(t, map[string]any{"sub": "alice", "groups": []string{"aviary-admins"}})
	bob := issuer.TokenWith(t, map[string]any{"sub": "bob", "groups": []string{"aviary-admins"}})
	agent := s.agentAs(alice)
	remote := s.remoteAs(agent, alice)
	running := tell(t, remote, saying("", "stop me"))
	stopping := i.service.TurnWith(t, string(running.ID))
	stopping.Tell("started", started)
	const events = "/v1/spaces/default/events"
	s.subscribe(alice, events, 512)
	if status, _ := s.requestAs(alice, "GET", events, "", nil); status != http.StatusTooManyRequests {
		t.Errorf("one more stream: %d", status)
	}
	for _, err := range remote.SubscribeToTask(t.Context(), &a2a.SubscribeToTaskRequest{ID: running.ID}) {
		if codeOf(err) != "request_busy" {
			t.Errorf("one more task: %v", err)
		}
	}
	if status, _ := s.requestAs(alice, "GET", "/v1/agents", "", nil); status != http.StatusOK {
		t.Errorf("a page: %d", status)
	}
	_, err := remote.CancelTask(t.Context(), &a2a.CancelTaskRequest{ID: running.ID})
	checkBusyTask(t, err, running.ID)
	stopping.Stopped(t)
	stopping.Tell("finished", map[string]string{"stop_reason": "cancelled"})
	s.subscribe(bob, events, 1)
}

// Whoever waits for a sandbox keeps nobody from the database or from work,
// though there are more of them than there is of either.
func TestReadDuringWake(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	i.store = i.smallPool("waking")
	i.config.Sweep = patience
	s := i.supervisor()
	token := func(user string) string {
		return issuer.TokenWith(t, map[string]any{"sub": user, "groups": []string{"aviary-admins"}})
	}
	bob := token("bob")
	agent := s.agentAs(bob)
	remote := s.remoteAs(agent, bob)
	head, asking := s.approval(remote, "wait")
	running := tell(t, remote, saying("", "stop me"))
	stopping := i.service.TurnWith(t, string(running.ID))
	stopping.Tell("started", started)

	var slept []func()
	var waiting sync.WaitGroup
	for _, user := range []string{"alice", "carol"} {
		who := token(user)
		over := tell(t, s.remoteAs(agent, who), saying("", "work"))
		turn := i.service.TurnWith(t, string(over.ID))
		turn.Tell("started", started)
		turn.Tell("finished", finished)
		eventually(t, "the turn is over", func() bool {
			return task(t, s.remoteAs(agent, who), over.ID).Status.State == a2a.TaskStateCompleted
		})
		// Another Supervisor puts the sandbox to sleep.
		id, uid := uuid.MustParse(over.ContextID), i.service.UID(turn.Sandbox)
		until, err := s.store.BeginSandboxSleep(t.Context(), id, uid, patience)
		if err != nil || until.IsZero() {
			t.Fatalf("reserve sleep: %v, %v", until, err)
		}
		slept = append(slept, func() {
			if _, err := s.store.EndSandboxSleep(t.Context(), id, uid, until); err != nil {
				t.Error(err)
			}
		})
		for range 40 {
			waiting.Go(func() {
				if status, _ := s.requestAs(who, "GET", "/v1/sessions/"+over.ContextID+"/workspace", "", nil); status != http.StatusOK {
					t.Errorf("a listing that waited: %d", status)
				}
			})
		}
	}
	eventually(t, "all of them wait", func() bool { return s.exposes("aviary_open_connections 80") })

	action, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	for _, who := range []string{bob, token("alice")} {
		if status, _ := s.requestAs(who, "GET", "/v1/agents", "", nil); status != http.StatusOK {
			t.Errorf("a page: %d", status)
		}
	}
	answer := &a2a.SendMessageRequest{Message: answering(t, head, "1", "once"), Config: &a2a.SendMessageConfig{ReturnImmediately: true}}
	if got, err := remote.SendMessage(action, answer); err != nil || got.(*a2a.Task).Status.State != a2a.TaskStateWorking {
		t.Errorf("answer: %+v, %v", got, err)
	}
	asking.Answered(t)
	go func() {
		stopping.Stopped(t)
		stopping.Tell("finished", map[string]string{"stop_reason": "cancelled"})
	}()
	if got, err := remote.CancelTask(action, &a2a.CancelTaskRequest{ID: running.ID}); err != nil || got.Status.State != a2a.TaskStateCanceled {
		t.Errorf("cancel: %+v, %v", got, err)
	}
	if action.Err() != nil {
		t.Error("that took too long")
	}
	for _, wake := range slept {
		wake()
	}
	waiting.Wait()
	if !s.exposes("aviary_open_connections 0", "aviary_requests_refused_total 0") {
		t.Error("the metrics tell of other requests")
	}
}

// Whoever waits for a provider to answer keeps nobody from the database.
func TestReadDuringChecks(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	i.store = i.smallPool("checks")
	var asked atomic.Int64
	answer := make(chan struct{})
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		<-answer
		fmt.Fprint(w, `{"data": []}`)
	}))
	defer provider.Close()
	port, err := strconv.Atoi(provider.URL[strings.LastIndex(provider.URL, ":")+1:])
	if err != nil {
		t.Fatal(err)
	}
	i.config.Localhost = "host.example.com"
	i.config.Hosts = append(i.config.Hosts, sandbox.Host{Name: i.config.Localhost, Port: port})
	s := i.supervisor()
	token := func(user string) string {
		return issuer.TokenWith(t, map[string]any{"sub": user, "groups": []string{"aviary-admins"}})
	}
	var checks sync.WaitGroup
	defer checks.Wait()
	reply := sync.OnceFunc(func() { close(answer) })
	defer reply()
	// More people check than there are connections.
	for n := range 5 {
		who := token(fmt.Sprint("editor-", n))
		checks.Go(func() {
			var checked v1.Check
			if status, _ := s.requestAs(who, "POST", "/v1/providers/check", `{"name": "slow", "url": "`+atLocalhost(provider)+`/v1"}`, &checked); status != http.StatusOK || !checked.Reached {
				t.Errorf("a check: %d, %+v", status, checked)
			}
		})
	}
	eventually(t, "all the checks wait for the provider", func() bool { return asked.Load() == 5 })
	read := make(chan int, 1)
	go func() {
		status, _ := s.requestAs(token("bob"), "GET", "/v1/agents", "", nil)
		read <- status
	}()
	select {
	case status := <-read:
		if status != http.StatusOK {
			t.Errorf("a page: %d", status)
		}
	case <-time.After(patience):
		t.Error("a page waits for the checks of others")
	}
	reply()
}

// A page that takes many reads is not behind whoever came after it at each of
// them.
func TestPagesInOrder(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	i.store = i.smallPool("order")
	s := i.supervisor()
	token := func(user string) string {
		return issuer.TokenWith(t, map[string]any{"sub": user, "groups": []string{"aviary-admins"}})
	}
	bob := token("bob")
	tell(t, s.remoteAs(s.agentAs(bob), bob), saying("", "work"))
	i.service.Turn(t).Tell("started", started)

	// Two people's reads take the database. Once all the others are in line,
	// one of the two goes on, and leaves a single place to them.
	_, release := storetest.Stall(t, i.database, "providers")
	_, begin := storetest.Stall(t, i.database, "mcp_servers")
	var reads sync.WaitGroup
	defer reads.Wait()
	defer release()
	defer begin()
	get := func(who, path string, over func()) {
		reads.Go(func() {
			if status, _ := s.requestAs(who, "GET", path, "", nil); status != http.StatusOK {
				t.Errorf("%s: %d", path, status)
			}
			over()
		})
	}
	get(token("alice"), "/v1/providers", func() {})
	get(token("carol"), "/v1/mcp-servers", func() {})
	time.Sleep(100 * time.Millisecond)
	var later atomic.Int64
	before := make(chan int64, 1)
	get(bob, "/v1/spaces/default/sessions?limit=50", func() { before <- later.Load() })
	time.Sleep(100 * time.Millisecond)
	for n := range 40 {
		get(token(fmt.Sprint("later-", n)), "/v1/spaces", func() { later.Add(1) })
	}
	time.Sleep(200 * time.Millisecond)
	begin()
	if n := <-before; n > 20 {
		t.Errorf("%d of 40 requests that came later were served before the page", n)
	} else {
		t.Logf("%d requests that came later were served before the page", n)
	}
}

// Stop an actual PUT after storage has received the bytes. Losing its
// response must still leave a record for the unused-file sweep.
func TestReadDuringUpload(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	i.store = i.smallPool("uploads")
	i.config.UnnamedFile = time.Second
	i.config.MaxFileBytes = 8 << 20
	put, resume := make(chan struct{}), make(chan struct{})
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			i.objects.ServeHTTP(w, r)
			return
		}
		i.objects.ServeHTTP(httptest.NewRecorder(), r)
		close(put)
		<-resume
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(proxy.Close)
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	i.config.Objects = (&objectstest.Server{Server: proxy}).Store(t, "s3://aviary/")
	s := i.supervisor()
	token := func(user string) string {
		return issuer.TokenWith(t, map[string]any{"sub": user, "groups": []string{"aviary-admins"}})
	}
	alice, bob := token("alice"), token("bob")
	agent := s.agentAs(alice)
	req, err := http.NewRequestWithContext(t.Context(), "POST", s.api+"/v1/agents/"+agent+"/files?name=note", strings.NewReader(strings.Repeat("a", 8<<20)))
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan int, 1)
	go func() {
		resp, err := (bearing{alice, httpClient.Transport}).RoundTrip(req)
		if err != nil {
			t.Errorf("upload: %v", err)
			result <- 0
			return
		}
		defer resp.Body.Close()
		result <- resp.StatusCode
	}()
	select {
	case <-put:
	case status := <-result:
		t.Fatalf("upload returned %d before PUT", status)
	case <-time.After(patience):
		t.Fatal("no PUT")
	}
	files, err := s.store.UnnamedFiles(t.Context(), time.Now().Add(time.Hour), 2)
	if err != nil || len(files) != 1 || len(i.objects.Keys("aviary", "spaces/")) != 1 {
		t.Fatalf("before PUT returns: %+v, %v", files, err)
	}
	// A second Supervisor can select the upload if it takes longer than
	// the unnamed-file retention period. It must not delete a live PUT.
	other := storetest.Open(t, i.database)
	if gone, err := other.DeleteUnnamedFile(t.Context(), files[0].ID, func() error {
		return errors.New("sweep reached an upload still in flight")
	}); gone || err != nil {
		t.Errorf("prune during PUT = %v, %v", gone, err)
	}
	for user, token := range map[string]string{"alice": alice, "bob": bob} {
		if status, _ := s.requestAs(token, "GET", "/v1/providers", "", nil); status != http.StatusOK {
			t.Errorf("providers for %s during PUT: %d", user, status)
		}
	}
	if !s.exposes("aviary_open_connections 1") {
		t.Error("the upload does not count as a connection")
	}
	if _, err := s.sendAs(alice, agent, saying("", strings.Repeat("while uploading ", 5000))); err != nil {
		t.Errorf("send during PUT: %v", err)
	}
	release()
	if status := <-result; status != http.StatusInternalServerError {
		t.Errorf("failed PUT returned %d", status)
	}
	eventually(t, "unused upload pruned", func() bool {
		_, err := i.store.File(t.Context(), files[0].ID)
		return errors.Is(err, store.ErrNotFound) && len(i.objects.Keys("aviary", "spaces/")) == 0
	})
}

// A stream goes on while its caller's place in the database is taken. What it
// tells is late then, and the answer that began it is not sent again.
func TestAnswerStreamDuringBlockedRead(t *testing.T) {
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			i, issuer := signingIn(t)
			i.store = i.smallPool("streams")
			s := i.supervisor()
			token := issuer.TokenWith(t, map[string]any{"sub": "alice", "groups": []string{"aviary-admins"}})
			remote := s.remoteVia(s.agentAs(token), binding, bearing{token, httpClient.Transport})
			head, runner := s.approval(remote, "wait")
			answer := answering(t, head, "1", "once")
			stream := receiving(t, remote.SendStreamingMessage(t.Context(), &a2a.SendMessageRequest{Message: answer}))
			if first := expect[*a2a.Task](stream); first.Status.State != a2a.TaskStateWorking {
				t.Fatal(first.Status)
			}
			runner.Answered(t)
			waiting, unlock := storetest.Stall(t, i.database, "providers")
			read := make(chan int, 1)
			go func() {
				status, _ := s.requestAs(token, "GET", "/v1/providers", "", nil)
				read <- status
			}()
			eventually(t, "a read waits for the lock", func() bool { return waiting() == 1 })
			runner.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
			select {
			case err := <-stream.failed:
				t.Fatal("the stream was cut:", err)
			case <-stream.events:
				t.Fatal("told what it cannot have read")
			case <-time.After(3 * time.Second):
			}
			var waited float64
			_, told, _ := strings.Cut(s.exposed(), "\naviary_database_wait_seconds_total ")
			if _, err := fmt.Sscan(told, &waited); err != nil || waited < 2 {
				t.Errorf("the metrics tell of a wait of %v seconds, %v", waited, err)
			}
			unlock()
			if status := <-read; status != http.StatusOK {
				t.Error("the read that waited:", status)
			}
			runner.Tell("finished", finished)
			if last := expect[*a2a.TaskStatusUpdateEvent](stream); last.Status.State != a2a.TaskStateCompleted {
				t.Fatal(last.Status)
			}
			stream.ended()
			if got := task(t, remote, head.ID); len(got.History) != 3 || got.History[2].ID != answer.ID {
				t.Fatalf("history: %+v", got.History)
			}
		})
	}
}
