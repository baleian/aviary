package app

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aext/structuredinput"
	"github.com/google/uuid"

	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/events/eventstest"
	"aviary/supervisor/internal/sandbox"
)

// asks is the data of an approval.requested event.
var asks = map[string]any{
	"id":        "1",
	"tool_call": map[string]string{"id": "t1", "title": "rm -r build", "kind": "execute"},
	"options": []map[string]string{
		{"id": "once", "name": "Allow once", "kind": "allow_once"},
		{"id": "no", "name": "Reject", "kind": "reject_once"},
	},
}

// sending sends the message and returns what waits for the answer: the task
// once it has ended or waits for a person.
func sending(t *testing.T, remote interface {
	SendMessage(context.Context, *a2a.SendMessageRequest) (a2a.SendMessageResult, error)
}, message *a2a.Message) func() *a2a.Task {
	answered := make(chan a2a.SendMessageResult, 1)
	failed := make(chan error, 1)
	go func() {
		result, err := remote.SendMessage(context.Background(), &a2a.SendMessageRequest{Message: message})
		if err != nil {
			failed <- err
			return
		}
		answered <- result
	}()
	return func() *a2a.Task {
		t.Helper()
		select {
		case result := <-answered:
			task, isTask := result.(*a2a.Task)
			if !isTask {
				t.Fatalf("the agent answered with %T, want a task", result)
			}
			return task
		case err := <-failed:
			t.Fatalf("send a message: %v", err)
		case <-time.After(patience):
			t.Fatal("the message has no answer")
		}
		return nil
	}
}

// answering returns a message that answers the task's request with the
// option, as a structured input.
func answering(t *testing.T, task *a2a.Task, request, option string) *a2a.Message {
	t.Helper()
	part, err := structuredinput.NewResponsePart(request, map[string]string{"option": option})
	if err != nil {
		t.Fatal(err)
	}
	message := a2a.NewMessageForTask(a2a.MessageRoleUser, task, part)
	message.Extensions = []string{structuredinput.URI}
	return message
}

// When the harness asks a person, the task requires input, and its sandbox
// sleeps until the answer comes. The answer reaches the harness, and the
// turn goes on.
func TestApprovals(t *testing.T) {
	t.Parallel()
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			aviary := install(t, func(config *driver.Config) { config.Idle = 100 * time.Millisecond })
			// The snapshot keeps the turn.
			aviary.service.KeepProcesses()
			s := aviary.supervisor()
			remote := s.remote(s.agent(), binding)
			waiting := sending(t, remote, saying("", "clean up"))
			given := s.service.Turn(t)
			given.Tell("started", started)
			given.Tell("approval.requested", asks)

			asked := waiting()
			status := asked.Status
			if status.State != a2a.TaskStateInputRequired || status.Message == nil ||
				!strings.Contains(status.Message.Parts[0].Text(), "rm -r build") {
				t.Fatalf("status of the waiting task = %+v", status)
			}
			eventually(t, "the sandbox of the waiting turn sleeps", func() bool {
				return s.service.State(given.Sandbox) == sandbox.Asleep
			})
			if read := task(t, remote, asked.ID); read.Status.State != a2a.TaskStateInputRequired {
				t.Errorf("status read later = %+v", read.Status)
			}

			// An answer that is none of the options is asked again.
			wrong := a2a.NewMessageForTask(a2a.MessageRoleUser, asked, a2a.NewTextPart("maybe"))
			again := sending(t, remote, wrong)()
			if again.Status.State != a2a.TaskStateInputRequired || !strings.Contains(again.Status.Message.Parts[0].Text(), "not taken") {
				t.Errorf("status after a wrong answer = %+v", again.Status)
			}

			// The answer wakes the sandbox.
			answer := answering(t, asked, "1", "once")
			ended := sending(t, remote, answer)
			if request, option := given.Answered(t); request != "1" || option != "once" {
				t.Errorf("the harness was given option %q for request %q", option, request)
			}
			if state := s.service.State(given.Sandbox); state != sandbox.Running {
				t.Errorf("sandbox state after the answer = %s", state)
			}
			given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
			given.Tell("message.delta", map[string]string{"text": "Cleaned up."})
			given.Tell("finished", finished)
			if done := ended(); done.Status.State != a2a.TaskStateCompleted || said(done) != "Cleaned up." {
				t.Errorf("task after the answer = %+v, says %q", done.Status, said(done))
			}
			// The task's history has the question, as the status asked it,
			// and the answer that was taken, where the turn asked.
			history := task(t, remote, asked.ID).History
			if len(history) != 4 || history[0].Parts[0].Text() != "clean up" ||
				history[1].ID != status.Message.ID || history[1].Role != a2a.MessageRoleAgent || history[1].Parts[0].Text() != status.Message.Parts[0].Text() ||
				history[2].ID != answer.ID || history[2].Role != a2a.MessageRoleUser || history[2].TaskID != asked.ID ||
				history[3].Parts[0].Text() != "Cleaned up." {
				t.Errorf("the task's history = %+v, want its message, the question, the answer and what the agent said", history)
			}

			// A task that waits for nothing takes no answer.
			if _, err := remote.SendMessage(context.Background(), &a2a.SendMessageRequest{
				Message: answering(t, asked, "1", "no"),
			}); codeOf(err) != "turn_ended" {
				t.Errorf("answer an ended task: %v", err)
			}
		})
	}
}

// A person may answer with the name of an option. A stream ends where the
// task waits for a person, and the request is told only once nothing
// follows it.
func TestApprovalsInStreams(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	remote := s.remote(s.agent(), a2a.TransportProtocolHTTPJSON, activity)
	stream := receiving(t, remote.SendStreamingMessage(context.Background(), &a2a.SendMessageRequest{Message: saying("", "clean up")}))
	first := expect[*a2a.Task](stream)
	given := s.service.TurnWith(t, string(first.ID))
	given.Tell("started", started)
	if working := expect[*a2a.TaskStatusUpdateEvent](stream); working.Status.State != a2a.TaskStateWorking ||
		!working.Status.Timestamp.Equal(*task(t, remote, first.ID).Status.Timestamp) {
		t.Errorf("status = %+v", working.Status)
	}
	given.Tell("approval.requested", asks)
	asking := expect[*a2a.TaskStatusUpdateEvent](stream)
	if asking.Status.State != a2a.TaskStateInputRequired || toldIn(t, asking.Metadata) != "approval.requested" {
		t.Errorf("status = %+v, telling %q", asking.Status, toldIn(t, asking.Metadata))
	}
	stream.ended()

	answer := a2a.NewMessageForTask(a2a.MessageRoleUser, first, a2a.NewTextPart("allow ONCE"))
	resumed := receiving(t, remote.SendStreamingMessage(context.Background(), &a2a.SendMessageRequest{Message: answer}))
	accepted := expect[*a2a.Task](resumed)
	if accepted.Status.State != a2a.TaskStateWorking || accepted.Status.Timestamp.Before(*asking.Status.Timestamp) ||
		!accepted.Status.Timestamp.Equal(*task(t, remote, first.ID).Status.Timestamp) {
		t.Errorf("task after the answer = %+v", accepted.Status)
	}
	if request, option := given.Answered(t); request != "1" || option != "once" {
		t.Errorf("the harness was given option %q for request %q", option, request)
	}
	given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
	if resolved := expect[*a2a.TaskStatusUpdateEvent](resumed); toldIn(t, resolved.Metadata) != "approval.resolved" ||
		!resolved.Status.Timestamp.Equal(*accepted.Status.Timestamp) {
		t.Errorf("event after the answer = %+v", resolved)
	}
	given.Tell("finished", finished)
	if last := expect[*a2a.TaskStatusUpdateEvent](resumed); last.Status.State != a2a.TaskStateCompleted {
		t.Errorf("last status = %+v", last.Status)
	}
	resumed.ended()
}

func TestAnswersAfterStreamExpiry(t *testing.T) {
	t.Parallel()
	i := install(t)
	i.retention = 400 * time.Millisecond
	s := i.supervisor()
	remote := s.remote(s.agent(), a2a.TransportProtocolHTTPJSON, activity)
	queued := tell(t, remote, saying("", "questions"))
	id := uuid.MustParse(string(queued.ID))
	given := s.service.TurnWith(t, string(queued.ID))
	given.Tell("started", started)
	given.Tell("approval.requested", asks)
	given.Tell("approval.requested", map[string]any{"id": "2", "options": asks["options"]})
	eventually(t, "both questions published", func() bool {
		last, err := s.log.Tail(t.Context(), id)
		return err == nil && last == "3-0"
	})
	eventstest.WaitEmpty(t, s.log, id)
	waiting := task(t, remote, queued.ID)
	if waiting.Status.State != a2a.TaskStateInputRequired {
		t.Fatal(waiting.Status)
	}
	deliveries := 0
	for _, request := range []string{"2", "1"} {
		answer := answering(t, waiting, request, "once")
		want := a2a.TaskStateInputRequired
		if request == "1" {
			want = a2a.TaskStateWorking
		}
		if got := tell(t, remote, answer); got.Status.State != want {
			t.Fatalf("answer %s: %+v", request, got.Status)
		}
		checkDelivery := func() {
			t.Helper()
			if got, option := given.Answered(t); got != request || option != "once" {
				t.Fatalf("answer %s reached %s with %s", request, got, option)
			}
			deliveries++
		}
		checkDelivery()
		given.Tell("approval.resolved", map[string]string{"id": request, "outcome": "selected", "option_id": "once"})
		eventually(t, "confirmation", func() bool {
			open, err := s.store.OpenTurnRequests(t.Context(), id)
			return err == nil && (len(open) == 0 || len(open) == 1 && open[0].ID == "1" && request == "2")
		})
		// A sweep may have delivered the same answer again before the
		// confirmation committed. Check those attempts before retrying.
		for deliveries < given.AnswerCount() {
			checkDelivery()
		}
		if got := tell(t, remote, answer); got.Status.State != want {
			t.Fatalf("retry %s: %+v", request, got.Status)
		}
	}
	given.Tell("finished", finished)
	eventually(t, "turn ended", func() bool { return s.recorded(queued.ID) })
	if got := given.AnswerCount(); got != deliveries {
		t.Fatalf("deliveries after confirmation: %d", got-deliveries)
	}
	response, err := httpClient.Get(s.metrics + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	exposed, err := io.ReadAll(response.Body)
	if err != nil || !strings.Contains(string(exposed), `aviary_approval_wait_seconds_count{harness="opencode",outcome="allow_once"} 1`+"\n") {
		t.Fatalf("expected one shared wait after retries and confirmations: %v", err)
	}
}
