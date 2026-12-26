package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

const (
	responseArtifact = "response"
	surfaceArtifact  = "surfaces"
)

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
	base := turnAddress(ctx, task.ContextID, string(task.ID))
	activity := tellsActivity(ctx)
	var contents taskContent
	if history == nil || *history > 0 || artifacts {
		contents = v.projectItems(task, base, message, history, artifacts, activity)
	}
	if waiting != nil {
		r := requests[0]
		if r.Surface != "" && !hasDrawing(task, turn, r.Surface) {
			surface := v.itemOf(r)
			parts := drawnIn(base, surface)
			if len(parts) == 1 {
				task.Status.Message.Extensions = []string{a2uiExtension}
			}
			task.Status.Message.Parts = append(task.Status.Message.Parts, parts...)
		}
		task.Status.Message.Parts = append(task.Status.Message.Parts, links(base, v.itemOf(r), "tool_call")...)
	} else if task.Status.Message != nil && v.card != nil {
		task.Status.Message.Parts = append(task.Status.Message.Parts, linksOf(base, v.card.Excerpts, "failure")...)
	}
	if activity {
		contents.card = v.card
		var err error
		if task.Metadata, err = recorded(turn, names, v.items, requests, artifacts, contents); err != nil {
			return nil, err
		}
	}
	return task, nil
}

type taskContent struct {
	initial string
	sources []v1.Excerpt
	card    *store.Card
}

// itemOf returns the item that asks, as far as the view has it.
func (v *turnView) itemOf(r turnrecord.Request) turnrecord.Item {
	if r.ItemSeq > 0 && r.ItemSeq <= len(v.items) {
		return v.items[r.ItemSeq-1]
	}
	return askedIn(r)
}

// askedIn returns what an approval request says as its item.
func askedIn(r turnrecord.Request) turnrecord.Item {
	asked, bodies, _ := turnrecord.EventBodies(r.Question)
	return turnrecord.Item{Seq: r.ItemSeq, Item: asked, Bodies: bodies}
}

// projectItems shares message parts between history and the response
// artifact. Only the artifact joins successive text messages with newlines.
func (v *turnView) projectItems(task *a2a.Task, base string, message json.RawMessage, limit *int, artifacts, activity bool) taskContent {
	history := limit == nil || *limit > 0
	var output a2a.ContentParts
	var surfacePositions []int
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
			input := task.History[0]
			contents.initial = input.ID
			if v.card != nil {
				input.Parts = append(input.Parts, linksOf(base, v.card.Excerpts, "message")...)
			}
		}
	}
	turn := v.turn
	items := v.items
	if v.card != nil && v.card.Final != nil {
		items = append(items[:len(items):len(items)], *v.card.Final)
	}
	for index, saved := range items {
		i := index
		if index == len(v.items) {
			i = v.card.LastMessageItem - 1
			if v.card.Earlier {
				link := base + "/messages?after=" + strconv.Itoa(v.card.NextItem) + "&before=" + strconv.Itoa(i+1)
				gap := []*a2a.Part{a2a.NewTextPart("\n\nMore messages in order (JSON list of files):"), {Content: a2a.URL(link), MediaType: "application/json", Filename: "messages.json"}}
				if artifacts {
					output = append(output, gap...)
				}
				if history {
					m := a2a.NewMessageForTask(a2a.MessageRoleAgent, task, gap...)
					m.ID = uuid.NewSHA1(turn.ID, []byte("messages "+strconv.Itoa(i))).String()
					task.History = append(task.History, m)
				}
			}
		}
		var item struct {
			Type, Text string
			Asked      bool
			Answer     json.RawMessage
		}
		// The items are the Supervisor's own records.
		_ = json.Unmarshal(saved.Item, &item)
		_, source := saved.Excerpts(turn.ID.String())
		if source != nil && activity && artifacts && index < len(v.items) {
			contents.sources = append(contents.sources, *source)
		}
		switch {
		case item.Type == "message":
			parts := saidIn(base, saved)
			if source != nil {
				parts[0].Metadata = map[string]any{"aviarySource": *source}
			}
			said := a2a.NewMessageForTask(a2a.MessageRoleAgent, task, parts...)
			if history {
				// The same message has the same ID, however often it is read.
				said.ID = uuid.NewSHA1(turn.ID, []byte("message "+strconv.Itoa(i))).String()
				task.History = append(task.History, said)
			}
			if artifacts {
				if len(output) > 0 && item.Text != "" {
					part := a2a.NewTextPart("\n\n" + item.Text)
					part.Metadata = parts[0].Metadata
					output = append(output, part)
					output = append(output, parts[1:]...)
				} else {
					output = append(output, parts...)
				}
			}
		case item.Type == "surface" && (history || !item.Asked):
			if artifacts && !item.Asked && limit != nil {
				surfacePositions = append(surfacePositions, len(task.History))
			}
			task.History = append(task.History, v.surfaceMessage(task, base, saved))
		case !history:
			continue
		case item.Type == "approval":
			if request, err := asking(saved.Item); err == nil {
				m := request.status(turn, task).Message
				m.Parts = append(m.Parts, links(base, saved, "tool_call")...)
				task.History = append(task.History, m)
			}
			fallthrough
		case item.Type == "answer":
			if parts := links(base, saved, "answer"); parts != nil {
				m := a2a.NewMessageForTask(a2a.MessageRoleUser, task, parts...)
				m.ID = uuid.NewSHA1(turn.ID, []byte("answer "+strconv.Itoa(i))).String()
				task.History = append(task.History, m)
			} else if item.Answer != nil {
				kept(item.Answer)
			}
		}
	}
	if len(output) > 0 {
		task.Artifacts = []*a2a.Artifact{{ID: responseArtifact, Name: responseArtifact, Parts: output}}
	}
	// Without artifacts the omitted drawings belong in history at their
	// original position relative to the final message, before trimming.
	var extra a2a.ContentParts
	if c := v.card; c != nil && c.NextItem != 0 && c.LastSurfaceItem > c.NextItem {
		m := v.resultSurfaces(task, base)
		if artifacts {
			extra = m.Parts
		} else {
			at := len(task.History)
			if c.Final != nil && c.LastSurfaceItem < c.LastMessageItem {
				at--
			}
			task.History = slices.Insert(task.History, at, m)
		}
	}
	// A result outside the requested history is still a task artifact.
	var surfaces a2a.ContentParts
	if limit != nil && *limit < len(task.History) {
		contents.initial = ""
		start := len(task.History) - max(0, *limit)
		for _, pos := range surfacePositions {
			if pos >= start {
				break
			}
			surfaces = append(surfaces, task.History[pos].Parts...)
		}
		clear(task.History[:start])
		task.History = task.History[start:]
	}
	surfaces = append(surfaces, extra...)
	if len(surfaces) > 0 {
		task.Artifacts = append(task.Artifacts, &a2a.Artifact{ID: surfaceArtifact, Name: surfaceArtifact, Parts: surfaces})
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
		Resource struct {
			URI      string  `json:"uri"`
			MimeType string  `json:"mimeType"`
			Text     *string `json:"text"`
			Blob     *string `json:"blob"`
		} `json:"resource"`
	}
	// The block comes from the sandbox: one that does not read as an ACP
	// block is data.
	_ = json.Unmarshal(block, &sent)
	file := sent.Resource
	switch {
	case (sent.Type == "image" || sent.Type == "audio") && sent.Data != "":
		if data, err := base64.StdEncoding.DecodeString(sent.Data); err == nil {
			return &a2a.Part{Content: a2a.Raw(data), MediaType: sent.MimeType}
		}
	case sent.Type == "resource" && file.Text != nil:
		return &a2a.Part{Content: a2a.Raw(*file.Text), Filename: path.Base(file.URI), MediaType: file.MimeType}
	case sent.Type == "resource" && file.Blob != nil:
		if data, err := base64.StdEncoding.DecodeString(*file.Blob); err == nil {
			return &a2a.Part{Content: a2a.Raw(data), Filename: path.Base(file.URI), MediaType: file.MimeType}
		}
	}
	if sent.URI != "" && (sent.Type == "image" || sent.Type == "resource_link") {
		return &a2a.Part{Content: a2a.URL(sent.URI), Filename: sent.Name, MediaType: sent.MimeType}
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
