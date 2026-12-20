package chat

import (
	"context"
	"errors"
	"fmt"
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
					if pending {
						code, accepted := receipt(err)
						if id == "" {
							if accepted == "" {
								yield(nil, sendFailure(err, code))
								return
							}
							id = accepted
						} else if accepted != id && !disconnected(err) {
							// A task ID on an answer cannot prove it was accepted.
							yield(nil, err)
							return
						}
					}
					lost = err
					break
				}
				switch event := event.(type) {
				case *a2a.Task:
					pending = false
					id, state = event.ID, event.Status.State
				case *a2a.TaskStatusUpdateEvent:
					state = event.Status.State
				}
				if !yield(event, nil) {
					return
				}
			}
			if id == "" && ctx.Err() == nil {
				yield(nil, sendFailure(io.ErrUnexpectedEOF, ""))
				return
			}
			if ctx.Err() != nil || lost == nil && settled(state) {
				if lost != nil {
					yield(nil, lost)
				}
				return
			}
			task, err := remote.GetTask(ctx, &a2a.GetTaskRequest{ID: id})
			if err != nil {
				if pending && target == "" {
					err = fmt.Errorf("check task %s before sending again: %w", id, err)
				}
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

func disconnected(err error) bool {
	_, network := errors.AsType[net.Error](err)
	return network || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF)
}

// Only a busy response after submission identifies the task to read.
func receipt(err error) (string, a2a.TaskID) {
	reply, ok := errors.AsType[*a2a.Error](err)
	if !ok || !errors.Is(err, a2a.ErrServerError) {
		return "", ""
	}
	var code, id string
	switch meta := reply.ErrorInfo().Value["metadata"].(type) {
	case map[string]any:
		code, _ = meta["code"].(string)
		id, _ = meta["taskId"].(string)
	case map[string]string:
		code, id = meta["code"], meta["taskId"]
	}
	if code != "task_response_busy" {
		id = ""
	}
	return code, a2a.TaskID(id)
}

func sendFailure(err error, code string) error {
	if _, ok := errors.AsType[*a2a.Error](err); ok && !errors.Is(err, a2a.ErrInternalError) {
		if !errors.Is(err, a2a.ErrServerError) || code != "" && code != "task_response_busy" {
			return err
		}
	}
	if _, ok := errors.AsType[httpRefusal](err); ok || errors.Is(err, context.Canceled) {
		return err
	}
	return fmt.Errorf("message may have been accepted, check your sessions before sending again: %w", err)
}

func settled(state a2a.TaskState) bool {
	switch state {
	case a2a.TaskStateCompleted, a2a.TaskStateFailed, a2a.TaskStateCanceled, a2a.TaskStateRejected, a2a.TaskStateInputRequired:
		return true
	}
	return false
}
