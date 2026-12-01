package api

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"

	"aviary/supervisor/store"
)

func TestTaskOf(t *testing.T) {
	created := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	started, ended := created.Add(time.Second), created.Add(time.Minute)
	turn := store.Turn{ID: uuid.New(), SessionID: uuid.New(), Seq: 1, MessageID: "m1", Text: "hello", CreatedAt: created}
	with := func(change func(*store.Turn)) store.Turn {
		changed := turn
		change(&changed)
		return changed
	}
	for name, row := range map[string]struct {
		turn  store.Turn
		state a2a.TaskState
		since time.Time
		// why is the text of the status message, if the status has one.
		why string
	}{
		"queued":      {with(func(turn *store.Turn) { turn.State = store.TurnQueued }), a2a.TaskStateSubmitted, created, ""},
		"dispatching": {with(func(turn *store.Turn) { turn.State = store.TurnDispatching }), a2a.TaskStateWorking, created, ""},
		"running": {with(func(turn *store.Turn) {
			turn.State, turn.StartedAt = store.TurnRunning, &started
		}), a2a.TaskStateWorking, started, ""},
		"completed": {with(func(turn *store.Turn) {
			turn.State, turn.StartedAt, turn.EndedAt = store.TurnCompleted, &started, &ended
		}), a2a.TaskStateCompleted, ended, ""},
		"cancelled": {with(func(turn *store.Turn) {
			turn.State, turn.EndedAt = store.TurnCancelled, &ended
		}), a2a.TaskStateCanceled, ended, ""},
		"expired": {with(func(turn *store.Turn) {
			turn.State, turn.EndedAt = store.TurnExpired, &ended
		}), a2a.TaskStateRejected, ended, "the task waited in the queue for too long"},
		"failed": {with(func(turn *store.Turn) {
			turn.State, turn.EndedAt = store.TurnFailed, &ended
			turn.Failure = &store.Failure{Reason: store.FailureHarness, Message: "the model refused"}
		}), a2a.TaskStateFailed, ended, "the model refused"},
		"failed without a message": {with(func(turn *store.Turn) {
			turn.State, turn.EndedAt = store.TurnFailed, &ended
			turn.Failure = &store.Failure{Reason: store.FailureTimedOut}
		}), a2a.TaskStateFailed, ended, store.FailureTimedOut},
	} {
		task := taskOf(row.turn, sentIn(row.turn, nil, ""), nil, nil)
		if string(task.ID) != turn.ID.String() || task.ContextID != turn.SessionID.String() {
			t.Errorf("%s: task %s in the context %s, want the turn in its session", name, task.ID, task.ContextID)
		}
		status := task.Status
		if status.State != row.state || status.Timestamp == nil || !status.Timestamp.Equal(row.since) {
			t.Errorf("%s: status = %s since %v, want %s since %v", name, status.State, status.Timestamp, row.state, row.since)
		}
		switch {
		case row.why == "" && status.Message != nil:
			t.Errorf("%s: status message = %+v, want none", name, status.Message)
		case row.why != "" && (status.Message == nil || status.Message.Role != a2a.MessageRoleAgent || status.Message.ID == "" ||
			status.Message.TaskID != task.ID || status.Message.ContextID != task.ContextID || status.Message.Parts[0].Text() != row.why):
			t.Errorf("%s: status message = %+v, want %q of the agent", name, status.Message, row.why)
		}
		if len(task.History) != 1 || task.History[0].ID != "m1" || task.History[0].Role != a2a.MessageRoleUser ||
			task.History[0].TaskID != task.ID || task.History[0].ContextID != task.ContextID || task.History[0].Parts[0].Text() != "hello" {
			t.Errorf("%s: history = %+v", name, task.History)
		}
		if len(task.Artifacts) != 0 {
			t.Errorf("%s: artifacts without items = %+v", name, task.Artifacts)
		}
	}

	// What the agent said is the response artifact, a part for each message,
	// with a blank line between them.
	items := []json.RawMessage{
		json.RawMessage(`{"type": "thought", "text": "The file first."}`),
		json.RawMessage(`{"type": "message", "text": "Let me look."}`),
		json.RawMessage(`{"type": "tool_call", "id": "t1", "title": "ls", "status": "completed"}`),
		json.RawMessage(`{"type": "message", "text": "Two files."}`),
	}
	task := taskOf(turn, sentIn(turn, nil, ""), items, nil)
	if len(task.Artifacts) != 1 || task.Artifacts[0].ID != responseArtifact || task.Artifacts[0].Name != responseArtifact {
		t.Fatalf("artifacts = %+v", task.Artifacts)
	}
	var said []string
	for _, part := range task.Artifacts[0].Parts {
		said = append(said, part.Text())
	}
	if !slices.Equal(said, []string{"Let me look.", "\n\nTwo files."}) {
		t.Errorf("response artifact = %q", said)
	}

	// Each surface that the agent drew is a message of the agent, the same
	// however often the task is read.
	drawn := []json.RawMessage{
		json.RawMessage(`{"type": "surface", "id": "mail", "messages": [{"version": "1.0", "createSurface": {"surfaceId": "mail"}}]}`),
		json.RawMessage(`{"type": "surface", "id": "chart", "messages": [{"version": "1.0", "createSurface": {"surfaceId": "chart"}}]}`),
	}
	surfaces, again := taskOf(turn, sentIn(turn, nil, ""), drawn, nil).History, taskOf(turn, sentIn(turn, nil, ""), drawn, nil).History
	if len(surfaces) != 3 || surfaces[1].Role != a2a.MessageRoleAgent || surfaces[1].ID == "" || surfaces[1].ID == surfaces[2].ID ||
		surfaces[1].ID != again[1].ID || surfaces[2].ID != again[2].ID {
		t.Errorf("history of a turn with two surfaces = %+v, and %+v when read again", surfaces, again)
	}
	// A surface that has no messages is no message of the agent.
	if empty := taskOf(turn, sentIn(turn, nil, ""), []json.RawMessage{json.RawMessage(`{"type": "surface", "id": "mail", "messages": []}`)}, nil); len(empty.History) != 1 {
		t.Errorf("history of a turn with a surface without messages = %+v", empty.History)
	}

	// A message that came without an ID is named after its turn, and a turn
	// without text has no message to show.
	if unnamed := taskOf(with(func(turn *store.Turn) { turn.MessageID = "" }), sentIn(turn, nil, ""), nil, nil); unnamed.History[0].ID != turn.ID.String() {
		t.Errorf("message without an ID has the ID %q, want the turn's", unnamed.History[0].ID)
	}
	if silent := taskOf(with(func(turn *store.Turn) { turn.Text = "" }), nil, nil, nil); len(silent.History) != 0 {
		t.Errorf("history of a turn without text = %+v", silent.History)
	}
}
