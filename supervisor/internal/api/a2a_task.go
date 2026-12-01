package api

import (
	"encoding/json"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"

	"aviary/supervisor/store"
)

// responseArtifact is the ID and the name of the artifact that holds what
// the agent said in a turn.
const responseArtifact = "response"

// taskOf returns the turn as an A2A task in the context of its session. Its
// history is the turn's message, with the parts sent, followed by a message
// of the agent for each surface that the agent drew and a message of the
// user for each answer on a surface. What the agent said, from the turn's
// items, is its response artifact: a part for each of the agent's messages,
// which read as one text. waiting is the request for whose answer the turn
// waits, if it waits for one.
func taskOf(turn store.Turn, sent a2a.ContentParts, items []json.RawMessage, waiting *asked) *a2a.Task {
	task := &a2a.Task{ID: a2a.TaskID(turn.ID.String()), ContextID: turn.SessionID.String()}
	task.Status = statusOf(turn, task, waiting)
	if len(sent) > 0 {
		message := a2a.NewMessageForTask(a2a.MessageRoleUser, task, sent...)
		if message.ID = turn.MessageID; message.ID == "" {
			message.ID = turn.ID.String()
		}
		var reported acted
		// A message with an action refers to the task of the action's
		// surface.
		if turn.Action != nil && json.Unmarshal(turn.Action, &reported) == nil {
			message.ReferenceTasks = []a2a.TaskID{a2a.TaskID(reported.Turn.String())}
		}
		task.History = []*a2a.Message{message}
	}
	var said a2a.ContentParts
	for _, encoded := range items {
		var item struct {
			Type, Text, ID, Surface string
			Messages                []json.RawMessage
			Action                  *pressed
		}
		// The items are the Supervisor's own records.
		_ = json.Unmarshal(encoded, &item)
		switch {
		case item.Type == "surface" && len(item.Messages) > 0:
			task.History = append(task.History, surfaceOf(turn, task, "surface "+item.ID, item.Messages))
		case item.Type == "answer":
			task.History = append(task.History, answerOf(turn, task, len(task.History), item.Surface, item.Text, item.Action))
		case item.Type == "message" && item.Text != "":
			if len(said) > 0 {
				item.Text = "\n\n" + item.Text
			}
			said = append(said, a2a.NewTextPart(item.Text))
		}
	}
	if len(said) > 0 {
		task.Artifacts = []*a2a.Artifact{{ID: responseArtifact, Name: responseArtifact, Parts: said}}
	}
	return task
}

// statusEvent returns the event that tells a stream the task's status as its
// turn has it.
func statusEvent(turn store.Turn, task *a2a.Task, waiting *asked) *a2a.TaskStatusUpdateEvent {
	return &a2a.TaskStatusUpdateEvent{TaskID: task.ID, ContextID: task.ContextID, Status: statusOf(turn, task, waiting)}
}

// statusOf returns the task's status for the state of its turn, since when
// the turn has been in that state. A turn that did not complete says why,
// and one that waits for the answer to an approval request asks for it.
func statusOf(turn store.Turn, task *a2a.Task, waiting *asked) a2a.TaskStatus {
	if waiting != nil && turn.EndedAt == nil {
		return waiting.status(turn, task)
	}
	at := since(turn)
	status := a2a.TaskStatus{State: stateOf(turn), Timestamp: &at}
	var why string
	switch turn.State {
	case store.TurnExpired:
		why = "the task waited in the queue for too long"
	case store.TurnFailed:
		if turn.Failure != nil {
			if why = turn.Failure.Message; why == "" {
				why = turn.Failure.Reason
			}
		}
	}
	if why != "" {
		status.Message = a2a.NewMessageForTask(a2a.MessageRoleAgent, task, a2a.NewTextPart(why))
		// The same status has the same message, however often it is read.
		status.Message.ID = uuid.NewSHA1(turn.ID, []byte(status.State)).String()
	}
	return status
}

// stateOf returns the state of the task of a turn in the turn's state.
func stateOf(turn store.Turn) a2a.TaskState {
	switch turn.State {
	case store.TurnQueued:
		return a2a.TaskStateSubmitted
	case store.TurnCompleted:
		return a2a.TaskStateCompleted
	case store.TurnCancelled:
		return a2a.TaskStateCanceled
	case store.TurnExpired:
		return a2a.TaskStateRejected
	case store.TurnFailed:
		return a2a.TaskStateFailed
	}
	return a2a.TaskStateWorking
}

// since returns the time since which the turn has been in its state, by the
// millisecond, as a status tells it.
func since(turn store.Turn) time.Time {
	at := turn.CreatedAt
	switch {
	case turn.EndedAt != nil:
		at = *turn.EndedAt
	case turn.StartedAt != nil:
		at = *turn.StartedAt
	}
	return at.Truncate(time.Millisecond)
}
