package chat

import (
	"context"
	"errors"
	"io"
	"iter"
	"net"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
)

// Send sends a message or answer once and follows its task.
func Send(ctx context.Context, remote Remote, message *a2a.Message) iter.Seq2[a2a.Event, error] {
	stream := remote.SendStreamingMessage(ctx, &a2a.SendMessageRequest{Message: message})
	return follow(ctx, remote, message.TaskID, stream)
}

// Subscribe follows an existing task. Even a refused subscription needs
// a final GetTask since the task may have ended before it opened.
func Subscribe(ctx context.Context, remote Remote, id a2a.TaskID) iter.Seq2[a2a.Event, error] {
	return follow(ctx, remote, id, nil)
}

func follow(ctx context.Context, remote Remote, target a2a.TaskID, sent iter.Seq2[a2a.Event, error]) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		id := target
		for retries := 0; ; retries++ {
			stream := sent
			pending := retries == 0 && stream != nil
			if !pending {
				stream = remote.SubscribeToTask(ctx, &a2a.SubscribeToTaskRequest{ID: id})
			}
			var state a2a.TaskState
			var lost error
			for event, err := range stream {
				if err != nil {
					// An answer already names a task. Reading it cannot
					// tell the caller why this answer was refused.
					if pending && (id == "" || !interrupted(err, id)) {
						yield(nil, err)
						return
					}
					lost = err
					break
				}
				pending = false
				switch event := event.(type) {
				case *a2a.Task:
					id, state = event.ID, event.Status.State
				case *a2a.TaskStatusUpdateEvent:
					state = event.Status.State
				}
				if !yield(event, nil) {
					return
				}
			}
			if id == "" || ctx.Err() != nil || lost == nil && settled(state) {
				if lost != nil {
					yield(nil, lost)
				}
				return
			}
			task, err := remote.GetTask(ctx, &a2a.GetTaskRequest{ID: id})
			if err != nil {
				yield(nil, err)
				return
			}
			if !yield(task, nil) || settled(task.Status.State) {
				return
			}
			if retries >= 5 {
				if lost == nil {
					lost = errors.New("task stream ended before the task")
				}
				yield(nil, lost)
				return
			}
			if retries > 0 {
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
				}
			}
		}
	}
}

// The server can take an answer and then lose the connection or run out
// of room for the initial snapshot.
func interrupted(err error, id a2a.TaskID) bool {
	if _, ok := errors.AsType[net.Error](err); ok || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		return true
	}
	reply, ok := errors.AsType[*a2a.Error](err)
	if !ok || !errors.Is(err, a2a.ErrServerError) {
		return false
	}
	switch meta := reply.ErrorInfo().Value["metadata"].(type) {
	case map[string]any:
		return meta["code"] == "task_response_busy" && meta["taskId"] == string(id)
	case map[string]string:
		return meta["code"] == "task_response_busy" && meta["taskId"] == string(id)
	}
	return false
}

func settled(state a2a.TaskState) bool {
	switch state {
	case a2a.TaskStateCompleted, a2a.TaskStateFailed, a2a.TaskStateCanceled, a2a.TaskStateRejected, a2a.TaskStateInputRequired:
		return true
	}
	return false
}
