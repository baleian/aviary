package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/objects/objectstest"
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
	alice, bob := token("alice"), token("bob")
	agent := a.agentAs(bob)
	rest := a.remoteAs(agent, bob)
	rpc := b.remoteVia(agent, a2a.TransportProtocolJSONRPC, bearing{bob, httpClient.Transport})
	head, runner := a.approval(rest, "wait")
	queued := tell(t, rpc, saying(head.ContextID, "next"))

	ctx := t.Context()
	lock, err := pgx.Connect(ctx, i.database)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close(ctx)
	if _, err = lock.Exec(ctx, "begin; lock providers in access exclusive mode"); err != nil {
		t.Fatal(err)
	}
	observer, err := pgx.Connect(ctx, i.database)
	if err != nil {
		t.Fatal(err)
	}
	defer observer.Close(ctx)
	readers, stop := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer stop()
	for _, s := range []*supervisor{a, b} {
		for range 8 {
			wg.Go(func() {
				req, _ := http.NewRequestWithContext(readers, "GET", s.api+"/v1/providers", nil)
				if resp, err := (bearing{alice, httpClient.Transport}).RoundTrip(req); err == nil {
					defer resp.Body.Close()
					if resp.StatusCode != http.StatusTooManyRequests {
						t.Errorf("blocked read: %s", resp.Status)
					}
				}
			})
		}
	}
	var blocked int
	eventually(t, "readers waiting on both pools", func() bool {
		if err := observer.QueryRow(ctx, `select count(distinct a.application_name)
 from pg_locks l join pg_stat_activity a using(pid)
 where l.relation='providers'::regclass and l.database=(select oid from pg_database where datname=current_database())
 and not l.granted and a.application_name in ('first','second')`).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		return blocked >= 2
	})
	action, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var actions sync.WaitGroup
	actions.Go(func() {
		got, err := rpc.CancelTask(action, &a2a.CancelTaskRequest{ID: queued.ID})
		if err != nil || got.Status.State != a2a.TaskStateCanceled {
			t.Errorf("cancel: %v, %v", got, err)
		}
	})
	msg := answering(t, head, "1", "once")
	if _, err := rest.SendMessage(action, &a2a.SendMessageRequest{Message: msg, Config: &a2a.SendMessageConfig{ReturnImmediately: true}}); err != nil {
		t.Errorf("answer: %v", err)
	}
	actions.Wait()
	if t.Failed() {
		return
	}
	if id, option := runner.Answered(t); id != "1" || option != "once" {
		t.Fatal(id, option)
	}
	// A different principal can still make an ordinary read.
	if got := task(t, rest, queued.ID); got.Status.State != a2a.TaskStateCanceled {
		t.Fatal(got.Status)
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

func (s *supervisor) fillSubscriptions(transport bearing) {
	t := s.t
	t.Helper()
	for j := range 33 {
		req, _ := http.NewRequestWithContext(t.Context(), "GET", s.api+"/v1/spaces/default/events", nil)
		resp, err := transport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		if j < 32 && resp.StatusCode != http.StatusOK || j == 32 && resp.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("subscription %d: %s", j, resp.Status)
		}
	}
}

// An open subscription needs a connection, but must leave a way to
// answer or stop a task even if the same caller owns every subscription.
func TestControlDuringSubscriptions(t *testing.T) {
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
			s.fillSubscriptions(transport)
			if _, err := rpc.GetTask(t.Context(), &a2a.GetTaskRequest{ID: head.ID}); codeOf(err) != "request_busy" {
				t.Errorf("read in control reserve: %v", err)
			}
			if _, err := remote.SendMessage(t.Context(), &a2a.SendMessageRequest{Message: saying(head.ContextID, "new"), Config: &a2a.SendMessageConfig{ReturnImmediately: true}}); codeOf(err) != "request_busy" {
				t.Errorf("new turn in control reserve: %v", err)
			}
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
			cancelled, err := remote.CancelTask(t.Context(), &a2a.CancelTaskRequest{ID: queued.ID})
			if err != nil || cancelled.Status.State != a2a.TaskStateCanceled {
				t.Errorf("cancel during both waits: %v, %v", cancelled, err)
			}
			// A third wait cannot fit, but the stop must still reach the runner.
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			_, err = remote.CancelTask(ctx, &a2a.CancelTaskRequest{ID: running.ID})
			checkBusyTask(t, err, running.ID)
			stopping.Stopped(t)
			stopping.Tell("finished", map[string]string{"stop_reason": "cancelled"})
			eventually(t, "cancelled task recorded", func() bool { return i.recorded(running.ID) })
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
		})
	}
}

// Stop an actual PUT after storage has received the bytes. Losing its
// response must still leave a record for the unused-file sweep.
func TestReadDuringUpload(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	i.store = i.smallPool("uploads")
	i.config.UnnamedFile = time.Second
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
	req, err := http.NewRequestWithContext(t.Context(), "POST", s.api+"/v1/agents/"+agent+"/files?name=note", strings.NewReader("hello"))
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
	if _, err := s.sendAs(alice, agent, saying("", "while uploading")); err != nil {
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

// Once the answer is durable, a failed refresh must identify the task.
// Resume that task without sending the answer again.
func TestBusyAnswerStream(t *testing.T) {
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
			free, err := i.store.Request(t.Context(), store.Person{Issuer: issuer.URL, Subject: "alice"}, false)
			if err != nil {
				t.Fatal(err)
			}
			runner.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
			select {
			case err = <-stream.failed:
			case <-time.After(patience):
				t.Fatal("no error from the stalled refresh")
			}
			free()
			checkBusyTask(t, err, head.ID)
			if read := task(t, remote, head.ID); read.Status.State != a2a.TaskStateWorking {
				t.Fatal(read.Status)
			}
			resumed := receiving(t, remote.SubscribeToTask(t.Context(), &a2a.SubscribeToTaskRequest{ID: head.ID}))
			if got := expect[*a2a.Task](resumed); got.ID != head.ID || len(got.History) != 3 || got.History[2].ID != answer.ID {
				t.Fatalf("history after resume: %+v", got.History)
			}
			runner.Tell("finished", finished)
			if last := expect[*a2a.TaskStatusUpdateEvent](resumed); last.Status.State != a2a.TaskStateCompleted {
				t.Fatal(last.Status)
			}
			resumed.ended()
		})
	}
}
