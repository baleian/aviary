package chat

import (
	"context"
	"errors"
	"iter"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
)

// Recover follows an accepted task across stream loss. Subscribe refuses
// ended tasks, so even a failed subscription needs a final GetTask. Only
// reads are retried, never the message or answer that began the stream.
func Recover(ctx context.Context, remote Remote, id a2a.TaskID, stream iter.Seq2[a2a.Event, error]) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		for retries := 0; ; retries++ {
			var state a2a.TaskState
			var lost error
			for event, err := range stream {
				if err != nil {
					lost = err
					break
				}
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
			stream = remote.SubscribeToTask(ctx, &a2a.SubscribeToTaskRequest{ID: id})
		}
	}
}

func settled(state a2a.TaskState) bool {
	switch state {
	case a2a.TaskStateCompleted, a2a.TaskStateFailed, a2a.TaskStateCanceled, a2a.TaskStateRejected, a2a.TaskStateInputRequired:
		return true
	}
	return false
}
