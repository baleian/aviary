package app

import (
	"bytes"
	"context"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"

	"aviary/supervisor/internal/store"
)

// Match the task body so neither headers nor subscription keepalives
// can satisfy the test. Use enough text to flush net/http's buffers
// before the handler returns, well below the history budget.
const writeMarker = "hold this task response"

type pausingListener struct {
	net.Listener
	pause chan func()
}

func (l pausingListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return pausingConn{conn, l.pause}, nil
}

type pausingConn struct {
	net.Conn
	pause <-chan func()
}

func (c pausingConn) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte(writeMarker)) {
		select {
		case pause := <-c.pause:
			pause()
		default:
		}
	}
	return c.Conn.Write(p)
}

func TestControlDuringSlowReplies(t *testing.T) {
	for _, binding := range bindings {
		for _, operation := range []string{"answer", "cancel", "retry"} {
			t.Run(string(binding)+"/"+operation, func(t *testing.T) {
				t.Parallel()
				checkSlowReplies(t, binding, operation)
			})
		}
	}
}

func checkSlowReplies(t *testing.T, binding a2a.TransportProtocol, operation string) {
	i, issuer := signingIn(t)
	on := i.listen()
	pause := make(chan func(), 1)
	on.api = pausingListener{on.api, pause}
	s := i.supervisorOn(on)
	token := issuer.TokenWith(t, map[string]any{"sub": "alice", "groups": []string{"aviary-admins"}})
	transport := bearing{token, httpClient.Transport}
	remote := s.remoteVia(s.agentAs(token), binding, transport)
	// The events of the space tell the title of the session, which is how the
	// message begins. They must not satisfy the test either.
	text := strings.Repeat("-", 200) + strings.Repeat(writeMarker, 256)
	first, _ := s.approval(remote, text)
	second, _ := s.approval(remote, text)
	if operation == "cancel" {
		first = tell(t, remote, saying(first.ContextID, text))
		second = tell(t, remote, saying(second.ContextID, text))
	}
	third := tell(t, remote, saying(first.ContextID, text))
	next := tell(t, remote, saying(first.ContextID, "cancel while writing"))
	s.fillSubscriptions(transport)

	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	resume := make(chan struct{})
	var replies sync.WaitGroup
	defer replies.Wait()
	defer close(resume)
	block := func(want a2a.TaskState, send func() (any, error)) {
		t.Helper()
		writing, returned := make(chan struct{}), make(chan struct{})
		pause <- func() { close(writing); <-resume }
		replies.Go(func() {
			defer close(returned)
			got, err := send()
			if result, ok := got.(*a2a.Task); err != nil || !ok || result == nil || result.Status.State != want {
				t.Errorf("expected %s, got %T, %v", want, got, err)
			}
		})
		select {
		case <-writing:
		case <-returned:
			t.Fatal("request returned before writing the task")
		case <-ctx.Done():
			t.Fatal("task write did not start")
		}
	}
	cancelSlowly := func(task *a2a.Task) {
		t.Helper()
		block(a2a.TaskStateCanceled, func() (any, error) {
			return remote.CancelTask(ctx, &a2a.CancelTaskRequest{ID: task.ID})
		})
		if !i.recorded(task.ID) {
			t.Fatal("cancel not committed before write")
		}
	}
	for j, task := range []*a2a.Task{first, second} {
		switch operation {
		case "cancel":
			cancelSlowly(task)
			continue
		case "retry":
			msg := a2a.NewMessageForTask(a2a.MessageRoleUser, task, a2a.NewTextPart("maybe"))
			req := &a2a.SendMessageRequest{Message: msg}
			block(a2a.TaskStateInputRequired, func() (any, error) {
				if j == 0 {
					return remote.SendMessage(ctx, req)
				}
				for got, err := range remote.SendStreamingMessage(ctx, req) {
					return got, err
				}
				return nil, nil
			})
		case "answer":
			msg := answering(t, task, "1", "once")
			block(a2a.TaskStateWorking, func() (any, error) {
				return remote.SendMessage(ctx, &a2a.SendMessageRequest{Message: msg, Config: &a2a.SendMessageConfig{ReturnImmediately: true}})
			})
		}
		open, err := i.store.OpenTurnRequests(ctx, uuid.MustParse(string(task.ID)))
		if err != nil || len(open) != 1 || open[0].Answered() != (operation == "answer") {
			t.Fatalf("approval before write: %v, %v", open, err)
		}
	}
	// Both reply places are occupied. An immediate result
	// can still be sent, but it must leave one control place.
	cancelSlowly(third)
	_, err := remote.CancelTask(ctx, &a2a.CancelTaskRequest{ID: next.ID})
	checkBusyTask(t, err, next.ID)
	recorded, err := i.store.Turn(ctx, uuid.MustParse(string(next.ID)))
	if err != nil || recorded.State != store.TurnCancelled {
		t.Fatalf("cancel during three blocked writes: %s, %v", recorded.State, err)
	}
}
