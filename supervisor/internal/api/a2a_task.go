package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

// responseArtifact is the ID and the name of the artifact that holds what
// the agent said in a turn.
const responseArtifact = "response"

// task returns the turn's task, with its artifact if artifacts, and with no
// more than history of the latest messages of its history, or with all of
// them if history is nil.
func (h a2aHandler) task(ctx context.Context, turn store.Turn, artifacts bool, history *int) (*a2a.Task, error) {
	record, _, err := h.events.Record(ctx, turn.ID)
	if err != nil {
		return nil, err
	}
	items, err := itemsOf(ctx, h.store, turn, record)
	if err != nil {
		return nil, err
	}
	return h.taskView(ctx, &turnView{turn: turn, items: items, record: record}, artifacts, history)
}

// named are the names of the people whom the record of a turn names: its
// sender, and who cancelled it.
type named struct {
	sender, canceller string
}

// namesOf returns the names of the people whom the turn's record names, for
// a caller of the activity extension, or none.
func (h a2aHandler) namesOf(ctx context.Context, turn store.Turn) (named, error) {
	var names named
	if !tellsActivity(ctx) {
		return names, nil
	}
	var err error
	if !turn.Sender.IsZero() {
		if names.sender, err = h.store.Name(ctx, turn.Sender); err != nil {
			return names, err
		}
	}
	if turn.State == store.TurnCancelled && !turn.CancelledBy.IsZero() {
		names.canceller, err = h.store.Name(ctx, turn.CancelledBy)
	}
	return names, err
}

// messageOf returns the message that began the turn, as the client sent it,
// unless no history is asked for.
func (h a2aHandler) messageOf(ctx context.Context, turn store.Turn, history *int) (json.RawMessage, error) {
	if history != nil && *history <= 0 {
		return nil, nil
	}
	message, err := h.store.TurnMessage(ctx, turn.ID)
	if err != nil {
		return nil, err
	}
	return addressedFiles(ctx, message)
}

// trimmed returns the task with no more than length of the latest messages
// of its history, as a request's historyLength asks, or with all of them if
// length is nil.
func trimmed(task *a2a.Task, length *int) *a2a.Task {
	if task != nil && length != nil && *length < len(task.History) {
		task.History = task.History[len(task.History)-max(*length, 0):]
	}
	return task
}

// historyLength returns the historyLength of the request's configuration, if
// it has one.
func historyLength(request *a2a.SendMessageRequest) *int {
	if request.Config == nil {
		return nil
	}
	return request.Config.HistoryLength
}

// itemsOf returns the items of the turn: from the store once the turn's
// record is written there, and else as the turn's events in the log have
// them so far.
func itemsOf(ctx context.Context, st *store.Store, turn store.Turn, record *turnrecord.Record) ([]json.RawMessage, error) {
	if turn.RecordedAt != nil {
		return st.TurnItems(ctx, turn.ID)
	}
	return record.Items()
}

// taskOf returns the turn as an A2A task in the context of its session, with
// the names of the people whom its record names, the turn's message, as the
// client sent it, the turn's items, and its approval requests that wait as
// the record of its events has them. The
// task's history is the message, and then a message for each of the agent's
// messages. What the agent said is also the task's response artifact, if
// artifacts: a part for each of the agent's messages, which read as one
// text, and one for each block of a message that is not text. For a caller
// of the activity extension, the task has the turn's record in its metadata.
func taskOf(ctx context.Context, turn store.Turn, names named, items []json.RawMessage, record *turnrecord.Record, message json.RawMessage, artifacts bool) (*a2a.Task, error) {
	task := &a2a.Task{ID: a2a.TaskID(turn.ID.String()), ContextID: turn.SessionID.String()}
	var waiting *asked
	if requests := waitingIn(record); canAnswer(turn) && len(requests) > 0 {
		var err error
		if waiting, err = askingFor(requests[0], waitedSince(turn)); err != nil {
			return nil, err
		}
	}
	task.Status = statusOf(turn, task, waiting)
	task.History = historyOf(task, message, items)
	if artifacts {
		var said a2a.ContentParts
		for _, encoded := range items {
			var item struct {
				Type, Text string
				Content    []json.RawMessage
			}
			// The items are the Supervisor's own records.
			_ = json.Unmarshal(encoded, &item)
			switch {
			case item.Type != "message":
			case item.Content != nil:
				for _, block := range item.Content {
					said = append(said, partOf(block))
				}
			case item.Text != "":
				if len(said) > 0 {
					item.Text = "\n\n" + item.Text
				}
				said = append(said, a2a.NewTextPart(item.Text))
			}
		}
		if len(said) > 0 {
			task.Artifacts = []*a2a.Artifact{{ID: responseArtifact, Name: responseArtifact, Parts: said}}
		}
	}
	if tellsActivity(ctx) {
		var err error
		if task.Metadata, err = recorded(turn, names, items, record, artifacts); err != nil {
			return nil, err
		}
	}
	return task, nil
}

// historyOf returns the messages of the task of a turn, in the order of the
// turn's items: the message that began the turn, as the client sent it, if
// there is one; a message for each of the agent's messages, and for each
// surface that it drew, with the surface's A2UI messages; for each approval
// request, the question that the task's status asked, and the answer that
// stood, as its sender sent it; and for each answer on a surface, the
// message that gave it.
func historyOf(task *a2a.Task, message json.RawMessage, items []json.RawMessage) []*a2a.Message {
	var history []*a2a.Message
	kept := func(message json.RawMessage) {
		var sent a2a.Message
		// The message is as the API took it.
		if json.Unmarshal(message, &sent) == nil {
			sent.TaskID, sent.ContextID = task.ID, task.ContextID
			history = append(history, &sent)
		}
	}
	if message != nil {
		kept(message)
	}
	turn := store.Turn{ID: uuid.MustParse(string(task.ID))}
	for i, encoded := range items {
		var item struct {
			Type, Text, ID string
			Content        []json.RawMessage
			Answer         json.RawMessage
			Messages       []json.RawMessage
		}
		// The items are the Supervisor's own records.
		_ = json.Unmarshal(encoded, &item)
		switch {
		case item.Type == "message" && (item.Text != "" || item.Content != nil):
			parts := []*a2a.Part{a2a.NewTextPart(item.Text)}
			if item.Content != nil {
				parts = parts[:0]
				for _, block := range item.Content {
					parts = append(parts, partOf(block))
				}
			}
			said := a2a.NewMessageForTask(a2a.MessageRoleAgent, task, parts...)
			// The same message has the same ID, however often it is read.
			said.ID = uuid.NewSHA1(turn.ID, []byte("message "+strconv.Itoa(i))).String()
			history = append(history, said)
		case item.Type == "approval":
			if request, err := asking(encoded, time.Time{}); err == nil {
				history = append(history, request.status(turn, task).Message)
			}
			if item.Answer != nil {
				kept(item.Answer)
			}
		case item.Type == "answer" && item.Answer != nil:
			kept(item.Answer)
		case item.Type == "surface" && len(item.Messages) > 0:
			history = append(history, drawn(turn, task, "surface "+item.ID, item.Messages))
		}
	}
	return history
}

// partOf returns the part of a message for a content block of the harness
// that is not text: its bytes as raw, a link as a URL, and another block as
// data, as the harness sent it.
func partOf(block json.RawMessage) *a2a.Part {
	var sent struct {
		Type     string `json:"type"`
		Data     string `json:"data"`
		MimeType string `json:"mimeType"`
		URI      string `json:"uri"`
		Name     string `json:"name"`
		Resource *struct {
			URI      string  `json:"uri"`
			MimeType string  `json:"mimeType"`
			Text     *string `json:"text"`
			Blob     string  `json:"blob"`
		} `json:"resource"`
	}
	// The block comes from the sandbox: one that does not read as an ACP
	// block is data.
	_ = json.Unmarshal(block, &sent)
	switch {
	case (sent.Type == "image" || sent.Type == "audio") && sent.Data != "":
		if raw, err := base64.StdEncoding.DecodeString(sent.Data); err == nil {
			return &a2a.Part{Content: a2a.Raw(raw), MediaType: sent.MimeType}
		}
	case sent.Type == "image" && sent.URI != "", sent.Type == "resource_link" && sent.URI != "":
		return &a2a.Part{Content: a2a.URL(sent.URI), Filename: sent.Name, MediaType: sent.MimeType}
	case sent.Type == "resource" && sent.Resource != nil && sent.Resource.Text != nil:
		return &a2a.Part{
			Content: a2a.Raw(*sent.Resource.Text), Filename: path.Base(sent.Resource.URI), MediaType: sent.Resource.MimeType,
		}
	case sent.Type == "resource" && sent.Resource != nil:
		if raw, err := base64.StdEncoding.DecodeString(sent.Resource.Blob); err == nil {
			return &a2a.Part{Content: a2a.Raw(raw), Filename: path.Base(sent.Resource.URI), MediaType: sent.Resource.MimeType}
		}
	}
	var value any
	_ = json.Unmarshal(block, &value)
	return a2a.NewDataPart(value)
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
	if waiting != nil && canAnswer(turn) {
		return waiting.status(turn, task)
	}
	at := since(turn)
	status := a2a.TaskStatus{State: stateOf(turn), Timestamp: &at}
	var why string
	if turn.Failure != nil {
		if why = turn.Failure.Message; why == "" {
			why = turn.Failure.Reason
		}
	} else if turn.State == store.TurnExpired {
		why = "the task waited in the queue for too long"
	}
	notice := v1.ExecutionNotice(executionOf(turn))
	why = strings.TrimSpace(notice + " " + why)
	if turn.RecordIncomplete {
		why = strings.TrimSpace(why + " The saved history is incomplete.")
	}
	if why != "" {
		status.Message = a2a.NewMessageForTask(a2a.MessageRoleAgent, task, a2a.NewTextPart(why))
		// The same status has the same message, however often it is read.
		status.Message.ID = uuid.NewSHA1(turn.ID, []byte(string(status.State)+executionOf(turn))).String()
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
