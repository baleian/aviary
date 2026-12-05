package api

import (
	"context"
	"encoding/json"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/store"
)

// responseArtifact is the ID and the name of the artifact that holds what
// the agent said in a turn.
const responseArtifact = "response"

// task returns the turn's task, with its artifact if artifacts.
func (h a2aHandler) task(ctx context.Context, turn store.Turn, artifacts bool) (*a2a.Task, error) {
	record, _, err := h.events.Record(ctx, turn.ID)
	if err != nil {
		return nil, err
	}
	items, err := itemsOf(ctx, h.store, turn, record)
	if err != nil {
		return nil, err
	}
	return taskOf(ctx, turn, items, record, artifacts)
}

// itemsOf returns the items of the turn: from the store once the turn's
// record is written there, and else as the turn's events in the log have
// them so far.
func itemsOf(ctx context.Context, st *store.Store, turn store.Turn, record *events.Record) ([]json.RawMessage, error) {
	if turn.RecordedAt != nil {
		return st.TurnItems(ctx, turn.ID)
	}
	return record.Items()
}

// taskOf returns the turn as an A2A task in the context of its session, with
// the turn's items, and its approval requests that wait as the record of its
// events has them. What the agent said is the task's response artifact, if
// artifacts: a part for each of the agent's messages, which read as one
// text. For a caller of the activity extension, the task has the turn's
// record in its metadata.
func taskOf(ctx context.Context, turn store.Turn, items []json.RawMessage, record *events.Record, artifacts bool) (*a2a.Task, error) {
	task := &a2a.Task{ID: a2a.TaskID(turn.ID.String()), ContextID: turn.SessionID.String()}
	var waiting *asked
	if requests := waitingIn(record); turn.EndedAt == nil && len(requests) > 0 {
		var err error
		if waiting, err = asking(requests[0].Request, waitedSince(turn)); err != nil {
			return nil, err
		}
	}
	task.Status = statusOf(turn, task, waiting)
	if artifacts {
		var said a2a.ContentParts
		for _, encoded := range items {
			var item struct{ Type, Text string }
			// The items are the Supervisor's own records.
			_ = json.Unmarshal(encoded, &item)
			if item.Type != "message" || item.Text == "" {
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
	}
	if tellsActivity(ctx) {
		var err error
		if task.Metadata, err = recorded(turn, items, record, artifacts); err != nil {
			return nil, err
		}
	}
	return task, nil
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
