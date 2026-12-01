package api

import (
	"encoding/json"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"

	"aviary/supervisor/store"
)

// responseArtifact is the ID and the name of the artifact that holds what
// the agent said in a turn.
const responseArtifact = "response"

// taskOf returns the turn as an A2A task in the context of its session. Its
// history is the turn's message, and what the agent said, from the turn's
// items, is its response artifact: a part for each of the agent's messages,
// which read as one text.
func taskOf(turn store.Turn, items []json.RawMessage) *a2a.Task {
	task := &a2a.Task{ID: a2a.TaskID(turn.ID.String()), ContextID: turn.SessionID.String()}
	task.Status = statusOf(turn, task)
	if turn.Text != "" {
		id := turn.MessageID
		if id == "" {
			id = turn.ID.String()
		}
		sent := a2a.NewMessageForTask(a2a.MessageRoleUser, task, a2a.NewTextPart(turn.Text))
		sent.ID = id
		task.History = []*a2a.Message{sent}
	}
	var said a2a.ContentParts
	for _, encoded := range items {
		var item struct{ Type, Text string }
		// The items are the Supervisor's own records.
		if json.Unmarshal(encoded, &item) != nil || item.Type != "message" || item.Text == "" {
			continue
		}
		if len(said) > 0 {
			item.Text = "\n\n" + item.Text
		}
		said = append(said, a2a.NewTextPart(item.Text))
	}
	if len(said) > 0 {
		task.Artifacts = []*a2a.Artifact{{ID: responseArtifact, Name: responseArtifact, Parts: said}}
	}
	return task
}

// statusEvent returns the event that tells a stream the task's status as its
// turn has it.
func statusEvent(turn store.Turn, task *a2a.Task) *a2a.TaskStatusUpdateEvent {
	return &a2a.TaskStatusUpdateEvent{TaskID: task.ID, ContextID: task.ContextID, Status: statusOf(turn, task)}
}

// statusOf returns the task's status for the state of its turn, since when
// the turn has been in that state. A turn that did not complete says why.
func statusOf(turn store.Turn, task *a2a.Task) a2a.TaskStatus {
	status := a2a.TaskStatus{State: a2a.TaskStateWorking, Timestamp: &turn.CreatedAt}
	var why string
	switch turn.State {
	case store.TurnQueued:
		status.State = a2a.TaskStateSubmitted
	case store.TurnCompleted:
		status.State = a2a.TaskStateCompleted
	case store.TurnCancelled:
		status.State = a2a.TaskStateCanceled
	case store.TurnExpired:
		status.State, why = a2a.TaskStateRejected, "the task waited in the queue for too long"
	case store.TurnFailed:
		status.State = a2a.TaskStateFailed
		if turn.Failure != nil {
			if why = turn.Failure.Message; why == "" {
				why = turn.Failure.Reason
			}
		}
	}
	switch {
	case turn.EndedAt != nil:
		status.Timestamp = turn.EndedAt
	case turn.StartedAt != nil:
		status.Timestamp = turn.StartedAt
	}
	if why != "" {
		status.Message = a2a.NewMessageForTask(a2a.MessageRoleAgent, task, a2a.NewTextPart(why))
		// The same status has the same message, however often it is read.
		status.Message.ID = uuid.NewSHA1(turn.ID, []byte(status.State)).String()
	}
	return status
}
