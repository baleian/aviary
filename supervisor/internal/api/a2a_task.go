package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"path"
	"strconv"
	"strings"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/store"
)

// responseArtifact is the ID and the name of the artifact that holds what
// the agent said in a turn.
const responseArtifact = "response"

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
	release, err := h.observe(ctx, turn.ID, false)
	if err != nil {
		return names, err
	}
	defer release()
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

// historyLength returns the historyLength of the request's configuration, if
// it has one.
func historyLength(request *a2a.SendMessageRequest) *int {
	if request.Config == nil {
		return nil
	}
	return request.Config.HistoryLength
}

// taskOf projects the same turn and items into A2A history, status and artifacts.
func taskOf(ctx context.Context, v *turnView, names named, message json.RawMessage, artifacts bool, history *int) (*a2a.Task, error) {
	turn := v.turn
	requests := v.waiting
	if v.record != nil {
		requests = waitingIn(v.record)
	}
	task := &a2a.Task{ID: a2a.TaskID(turn.ID.String()), ContextID: turn.SessionID.String()}
	var waiting *asked
	if canAnswer(turn) && len(requests) > 0 {
		var err error
		if waiting, err = askingFor(requests[0]); err != nil {
			return nil, err
		}
	}
	task.Status = statusOf(turn, task, waiting)
	withHistory := history == nil || *history > 0
	activity := tellsActivity(ctx)
	var contents taskContent
	if withHistory || artifacts {
		contents = v.projectItems(task, message, withHistory, artifacts, activity)
	}
	if withHistory && history != nil && *history < len(task.History) {
		contents.initial = ""
		start := len(task.History) - *history
		clear(task.History[:start])
		task.History = task.History[start:]
	}
	if activity {
		var err error
		if task.Metadata, err = recorded(turn, names, v.items, requests, artifacts, contents); err != nil {
			return nil, err
		}
	}
	return task, nil
}

type taskContent struct {
	initial string
	sources []v1.Source
}

// projectItems shares message parts between history and the response
// artifact. Only the artifact joins successive text messages with newlines.
func (v *turnView) projectItems(task *a2a.Task, message json.RawMessage, history, artifacts, activity bool) taskContent {
	var output a2a.ContentParts
	kept := func(message json.RawMessage) {
		var sent a2a.Message
		// The message is as the API took it.
		if json.Unmarshal(message, &sent) == nil {
			sent.TaskID, sent.ContextID = task.ID, task.ContextID
			task.History = append(task.History, &sent)
		}
	}
	var contents taskContent
	if history && message != nil {
		kept(message)
		if len(task.History) > 0 {
			contents.initial = task.History[0].ID
		}
	}
	turn := v.turn
	sources := v.sources
	for i, encoded := range v.items {
		var item struct {
			Type, Text, ID string
			Content        []json.RawMessage
			Answer         json.RawMessage
			Messages       []json.RawMessage
		}
		// The items are the Supervisor's own records.
		_ = json.Unmarshal(encoded, &item)
		var source v1.Source
		committed := len(sources) > 0 && sources[0].Item == i+1
		if committed {
			source, sources = sources[0], sources[1:]
		}
		if committed && activity && artifacts {
			contents.sources = append(contents.sources, source)
		}
		switch {
		case item.Type == "message" && (item.Text != "" || item.Content != nil):
			parts := []*a2a.Part{a2a.NewTextPart(item.Text)}
			if committed {
				parts[0].Metadata = map[string]any{"aviarySource": source}
			}
			if item.Content != nil {
				parts = parts[:0]
				for _, block := range item.Content {
					parts = append(parts, partOf(block))
				}
			}
			if history {
				said := a2a.NewMessageForTask(a2a.MessageRoleAgent, task, parts...)
				// The same message has the same ID, however often it is read.
				said.ID = uuid.NewSHA1(turn.ID, []byte("message "+strconv.Itoa(i))).String()
				task.History = append(task.History, said)
			}
			if artifacts {
				if len(output) > 0 && item.Content == nil {
					part := a2a.NewTextPart("\n\n" + item.Text)
					part.Metadata = parts[0].Metadata
					output = append(output, part)
				} else {
					output = append(output, parts...)
				}
			}
		case !history:
			continue
		case item.Type == "approval":
			if request, err := asking(encoded); err == nil {
				task.History = append(task.History, request.status(turn, task).Message)
			}
			if item.Answer != nil {
				kept(item.Answer)
			}
		case item.Type == "answer" && item.Answer != nil:
			kept(item.Answer)
		case item.Type == "surface" && len(item.Messages) > 0:
			task.History = append(task.History, drawn(turn, task, "surface "+item.ID, item.Messages))
		}
	}
	if len(output) > 0 {
		task.Artifacts = []*a2a.Artifact{{ID: responseArtifact, Name: responseArtifact, Parts: output}}
	}
	return contents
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

// A new question can change the status without changing its state.
func statusOf(turn store.Turn, task *a2a.Task, waiting *asked) a2a.TaskStatus {
	if waiting != nil && canAnswer(turn) {
		return waiting.status(turn, task)
	}
	at := turn.StatusChangedAt
	status := a2a.TaskStatus{State: taskStates[turn.State], Timestamp: &at}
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

// The filter and the response use the same mapping. A waiting task
// additionally carries its question in the status message.
var taskStates = map[string]a2a.TaskState{
	store.TurnQueued:      a2a.TaskStateSubmitted,
	store.TurnDispatching: a2a.TaskStateWorking,
	store.TurnRunning:     a2a.TaskStateWorking,
	store.Waiting:         a2a.TaskStateInputRequired,
	store.TurnCompleted:   a2a.TaskStateCompleted,
	store.TurnCancelled:   a2a.TaskStateCanceled,
	store.TurnExpired:     a2a.TaskStateRejected,
	store.TurnFailed:      a2a.TaskStateFailed,
}
