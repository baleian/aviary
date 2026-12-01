package app

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"aviary/supervisor/store"
)

// activity is the URI of the extension with which an agent tells a turn as
// Aviary records it.
const activity = "https://github.com/baleian/aviary/blob/main/docs/src/content/docs/reference/extensions/activity/v1.md"

// toldBy returns the turn's event that the event of a stream tells a caller
// of the activity extension, with its data as JSON, or an event without a
// type if it tells none.
func toldBy(t *testing.T, sent a2a.Event) event {
	t.Helper()
	var metadata map[string]any
	switch sent := sent.(type) {
	case *a2a.TaskStatusUpdateEvent:
		metadata = sent.Metadata
	case *a2a.TaskArtifactUpdateEvent:
		metadata = sent.Metadata
	}
	told, _ := metadata[activity].(map[string]any)
	data, err := json.Marshal(told["data"])
	if err != nil {
		t.Fatal(err)
	}
	kind, _ := told["type"].(string)
	return event{Type: kind, Data: string(data)}
}

// recordOf returns the turn's record that the task has for a caller of the
// activity extension, or nil if it has none.
func recordOf(task *a2a.Task) map[string]any {
	record, _ := task.Metadata[activity].(map[string]any)
	return record
}

// A caller that asks for the activity extension gets each event of a turn
// with the event of the stream that tells it, as the Supervisor recorded
// them, and the turn's record with its task. A caller that does not ask gets
// neither.
func TestActivityOverA2A(t *testing.T) {
	t.Parallel()
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			aviary := install(t)
			s := aviary.supervisor()
			agent := s.agent(s.project(), `{"harness": "opencode"}`)
			plain, caller := s.remote(agent, binding), s.remote(agent, binding, activity)
			ctx := context.Background()

			stream := receiving(t, caller.SendStreamingMessage(ctx, &a2a.SendMessageRequest{Message: saying("", "clean up")}))
			accepted := stream.task()
			if queued := recordOf(accepted); queued["id"] != string(accepted.ID) || queued["session_id"] != accepted.ContextID ||
				queued["seq"] != 1.0 || queued["text"] != "clean up" || !reflect.DeepEqual(queued["items"], []any{}) {
				t.Fatalf("the task of the stream has the record %+v, want the turn that was queued", queued)
			}
			quiet := receiving(t, plain.SubscribeToTask(ctx, &a2a.SubscribeToTaskRequest{ID: accepted.ID}))
			quiet.task()
			runner := aviary.given(string(accepted.ID))
			thought, total := int64(5), int64(18)
			for _, reported := range []message{
				started("harness-session"),
				{"thought.delta", map[string]string{"text": "The build first."}},
				{"tool.call", map[string]string{"id": "t1", "title": "rm -r build", "kind": "execute", "status": "pending"}},
				said("Clean"),
				said("ing."),
				{"tool.update", map[string]string{"id": "t1", "status": "completed", "output": "removed"}},
				{"plan.update", map[string]any{"entries": []map[string]string{{"content": "Clean", "priority": "high", "status": "completed"}}}},
				{"session.update", map[string]string{"title": "Cleaning"}},
				said("Done."),
				finished("end_turn", &store.Usage{TotalTokens: total, InputTokens: 11, OutputTokens: 7, ThoughtTokens: &thought}),
			} {
				runner.report(reported)
			}

			// The stream tells every event of the turn, in order. A piece of
			// text that begins an item says so.
			var told []event
			var states []a2a.TaskState
			var text strings.Builder
			begins := map[string][]bool{}
			for _, sent := range stream.rest() {
				of := toldBy(t, sent)
				if of.Type == "turn.queued" {
					continue
				}
				var data map[string]any
				if err := json.Unmarshal([]byte(of.Data), &data); err != nil {
					t.Fatalf("the event %T of the stream tells %+v: %v", sent, of, err)
				}
				if strings.HasSuffix(of.Type, ".delta") {
					began, _ := data["begins"].(bool)
					begins[of.Type] = append(begins[of.Type], began)
					delete(data, "begins")
				}
				encoded, _ := json.Marshal(data)
				told = append(told, event{Type: of.Type, Data: string(encoded)})
				switch sent := sent.(type) {
				case *a2a.TaskStatusUpdateEvent:
					states = append(states, sent.Status.State)
				case *a2a.TaskArtifactUpdateEvent:
					states = append(states, a2a.TaskStateUnspecified)
					text.WriteString(sent.Artifact.Parts[0].Text())
				}
			}
			var listened []event
			for _, heard := range s.follow(string(accepted.ID)) {
				if heard.Type != "turn.queued" {
					listened = append(listened, event{Type: heard.Type, Data: heard.Data})
				}
			}
			if len(told) != len(listened) {
				t.Fatalf("the stream told the events %+v, want those of the turn: %+v", told, listened)
			}
			for i, heard := range listened {
				if told[i].Type != heard.Type || !sameJSON(t, told[i].Data, heard.Data) {
					t.Errorf("event %d of the stream tells %+v, want %+v", i, told[i], heard)
				}
			}
			working, chunk := a2a.TaskStateWorking, a2a.TaskStateUnspecified
			if want := []a2a.TaskState{working, working, working, chunk, chunk, working, working, working, chunk, a2a.TaskStateCompleted}; !slices.Equal(states, want) {
				t.Errorf("the events of the stream are of the states %v, want %v, with a chunk for what the agent says", states, want)
			}
			if text.String() != "Cleaning.\n\nDone." || !slices.Equal(begins["message.delta"], []bool{true, false, true}) ||
				!slices.Equal(begins["thought.delta"], []bool{true}) {
				t.Errorf("the stream says %q, and its pieces begin items as %v", text.String(), begins)
			}

			// The task has the turn as it ended, with what the agent said
			// and did.
			read := recordOf(task(t, caller, accepted.ID))
			usage := map[string]any{"total_tokens": 18.0, "input_tokens": 11.0, "output_tokens": 7.0, "thought_tokens": 5.0}
			if items, _ := read["items"].([]any); len(items) != 5 || read["id"] != string(accepted.ID) || read["session_id"] != accepted.ContextID ||
				read["seq"] != 1.0 || read["state"] != "completed" || read["text"] != "clean up" || read["stop_reason"] != "end_turn" ||
				read["created_at"] == nil || read["started_at"] == nil || read["ended_at"] == nil || !reflect.DeepEqual(read["usage"], usage) {
				t.Errorf("the task has the record %+v, want the turn as it ended", read)
			}

			// A caller that does not ask for the extension gets the task's
			// statuses and what the agent says, and nothing else.
			silent := quiet.rest()
			if len(silent) != 5 {
				t.Errorf("the stream of a caller that does not ask sent %d events, want two statuses and three chunks: %+v", len(silent), silent)
			}
			for _, sent := range silent {
				if of := toldBy(t, sent); of.Type != "" {
					t.Errorf("the stream of a caller that does not ask tells %+v", of)
				}
			}
			if read := task(t, plain, accepted.ID); len(read.Metadata) != 0 {
				t.Errorf("the task of a caller that does not ask has the metadata %+v", read.Metadata)
			}

			// A stream that begins in the middle of a turn goes on from its
			// task: the next piece continues the task's last item, and a
			// thought begins an item of its own.
			second := tell(t, caller, saying(accepted.ContextID, "go on"))
			runner = aviary.given(string(second.ID))
			runner.report(started("harness-session"))
			runner.report(said("Hel"))
			joined := receiving(t, caller.SubscribeToTask(ctx, &a2a.SubscribeToTaskRequest{ID: second.ID}))
			if items, _ := recordOf(joined.task())["items"].([]any); len(items) != 1 || items[0].(map[string]any)["text"] != "Hel" {
				t.Fatalf("the stream began with the items %+v, want what the agent has said", items)
			}
			runner.report(said("lo"))
			if of := toldBy(t, joined.chunk()); of.Type != "message.delta" || !sameJSON(t, of.Data, `{"text": "lo"}`) {
				t.Errorf("the piece that continues the task's last item is told as %+v", of)
			}
			runner.report(message{"thought.delta", map[string]string{"text": "hm"}})
			if of := toldBy(t, expect[*a2a.TaskStatusUpdateEvent](joined)); of.Type != "thought.delta" || !sameJSON(t, of.Data, `{"text": "hm", "begins": true}`) {
				t.Errorf("the piece that begins an item is told as %+v", of)
			}

			// The stream ends where the task waits, with the event of the
			// request.
			runner.report(asks("1", "rm -r build"))
			asked := expect[*a2a.TaskStatusUpdateEvent](joined)
			if of := toldBy(t, asked); asked.Status.State != a2a.TaskStateInputRequired || of.Type != "approval.requested" {
				t.Errorf("the stream ended with %+v, which tells %+v", asked.Status, of)
			}
			if err := joined.over(); err != nil {
				t.Errorf("the stream of the task that waits ended with %v", err)
			}
		})
	}
}

// A caller that asks for the activity extension gets, with each task, the
// turn as Aviary records it. The turn of a task that has not ended has what
// its events amount to so far and the requests that wait, and a list of
// tasks has the turns' items only with their artifacts. A caller that does
// not ask gets no turn.
func TestTurnOfATaskOverA2A(t *testing.T) {
	t.Parallel()
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			attachments, _ := attaching(t)
			aviary := install(t, attachments)
			s := aviary.supervisor()
			agent := s.agent(s.project(), `{"harness": "opencode"}`)
			plain, caller := s.remote(agent, binding), s.remote(agent, binding, activity)
			ctx := context.Background()
			const agents = "urn:aviary:a2ui:v1"
			types := func(record map[string]any) []string {
				var types []string
				items, _ := record["items"].([]any)
				for _, item := range items {
					types = append(types, item.(map[string]any)["type"].(string))
				}
				return types
			}

			notes := a2a.NewRawPart([]byte("to do"))
			notes.Filename = "notes.txt"
			first := showing(saying("", "clean up"), "1.0", agents)
			first.Parts = append(first.Parts, notes)
			accepted := tell(t, caller, first)
			if queued := recordOf(accepted); queued["id"] != string(accepted.ID) || queued["session_id"] != accepted.ContextID ||
				queued["seq"] != 1.0 || queued["text"] != "clean up" || !reflect.DeepEqual(queued["items"], []any{}) {
				t.Fatalf("the task has the record %+v, want the turn that was queued", queued)
			}
			runner := aviary.given(string(accepted.ID))
			runner.report(started("harness-session"))
			runner.report(message{"tool.call", map[string]string{"id": "t1", "title": "ls"}})
			runner.report(said("Hel"))
			running := recordOf(task(t, caller, accepted.ID))
			if items, _ := running["items"].([]any); !slices.Equal(types(running), []string{"tool_call", "message"}) ||
				items[1].(map[string]any)["text"] != "Hel" || running["state"] != "running" || running["started_at"] == nil {
				t.Fatalf("the task of the turn that runs has the record %+v, want its tool call and what the agent has said", running)
			}
			runner.report(asks("1", "rm -r build"))
			runner.report(drew("mail", map[string]any{"version": "1.0", "createSurface": map[string]any{"surfaceId": "mail", "catalogId": agents}}))
			runner.report(waitsOn("mail", "2"))
			// The turn's files are its own, whatever of the task's history
			// the caller reads.
			none := 0
			read, err := caller.GetTask(ctx, &a2a.GetTaskRequest{ID: accepted.ID, HistoryLength: &none})
			if err != nil || len(read.History) != 0 {
				t.Fatalf("read the task without its history: %+v, %v", read, err)
			}
			waiting := recordOf(read)
			if requests, _ := waiting["approvals"].([]any); len(requests) != 1 || requests[0].(map[string]any)["id"] != "1" ||
				!reflect.DeepEqual(waiting["surfaces"], []any{"mail"}) || !slices.Equal(types(waiting), []string{"tool_call", "message", "approval", "surface"}) {
				t.Errorf("the task that waits has the record %+v, want its requests and its items", waiting)
			}
			if files, _ := waiting["attachments"].([]any); len(files) != 1 || files[0].(map[string]any)["name"] != "notes.txt" {
				t.Errorf("the task has the record %+v, want the file of its message", waiting)
			}

			// A list has the turns' records, with their items only if it has
			// the tasks' artifacts.
			for _, with := range []bool{false, true} {
				listed, err := caller.ListTasks(ctx, &a2a.ListTasksRequest{ContextID: accepted.ContextID, IncludeArtifacts: with})
				if err != nil || len(listed.Tasks) != 1 {
					t.Fatalf("list the tasks: %+v, %v", listed, err)
				}
				record := recordOf(listed.Tasks[0])
				if _, has := record["items"]; record["id"] != string(accepted.ID) || has != with || (with && len(types(record)) != 4) {
					t.Errorf("the list with artifacts %v has the record %+v", with, record)
				}
			}

			// The task of the turn that has ended has the turn as it ended,
			// without the requests that waited.
			runner.report(answered("1", "cancelled", ""))
			runner.report(finished("end_turn", &store.Usage{TotalTokens: 18, InputTokens: 11, OutputTokens: 7}))
			ended := recordOf(task(t, caller, accepted.ID))
			if _, waits := ended["approvals"]; waits || ended["surfaces"] != nil || len(types(ended)) != 4 || ended["state"] != "completed" ||
				ended["ended_at"] == nil || ended["usage"] == nil {
				t.Errorf("the task has the record %+v, want the turn as it ended", ended)
			}
			for what, read := range map[string]*a2a.Task{"read": task(t, plain, accepted.ID), "sent": tell(t, plain, saying("", "hello"))} {
				if len(read.Metadata) != 0 {
					t.Errorf("the task that a caller that does not ask has %s has the metadata %+v", what, read.Metadata)
				}
			}
		})
	}
}

// A caller that asks for the activity extension is told the place of a turn
// that waits in the queue with the turn's record, which the API reports with
// the turn's events alone: by the task, by a list, and by a stream that
// begins while the turn waits.
func TestPlaceInTheQueueOverA2A(t *testing.T) {
	t.Parallel()
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			aviary := install(t)
			aviary.service.Room(1)
			s := aviary.supervisor()
			remote := s.remote(s.agent(s.project(), `{"harness": "opencode"}`), binding, activity)
			ctx := context.Background()

			running := tell(t, remote, saying("", "one"))
			runner := aviary.given(string(running.ID))
			// With no room for its sandbox, the second turn waits in the
			// queue, and the third behind it.
			next, last := tell(t, remote, saying("", "two")), tell(t, remote, saying("", "three"))
			for id, want := range map[a2a.TaskID]any{running.ID: nil, next.ID: 1.0, last.ID: 2.0} {
				if record := recordOf(task(t, remote, id)); record["position"] != want {
					t.Errorf("the task has the turn %+v, want the position %v", record, want)
				}
			}
			if record := recordOf(last); record["state"] != "queued" || record["position"] != 2.0 {
				t.Errorf("the task of the accepted message has the turn %+v, want it queued at 2", record)
			}
			listed, err := remote.ListTasks(ctx, &a2a.ListTasksRequest{ContextID: last.ContextID})
			if err != nil || len(listed.Tasks) != 1 || recordOf(listed.Tasks[0])["position"] != 2.0 {
				t.Errorf("the list has %+v, want the turn at 2: %v", listed, err)
			}
			stream := receiving(t, remote.SubscribeToTask(ctx, &a2a.SubscribeToTaskRequest{ID: last.ID}))
			if record := recordOf(stream.task()); record["position"] != 2.0 {
				t.Errorf("the stream begins with the turn %+v, want it at 2", record)
			}

			// The queue moves once the first turn has ended.
			runner.report(started("harness-session"))
			runner.report(finished("end_turn", nil))
			if moved := toldBy(t, stream.next()); moved.Type != "turn.queued" || moved.Data != `{"position":1}` {
				t.Errorf("the stream told %+v, want the turn's new place", moved)
			}
			aviary.given(string(next.ID))
			eventually(t, patience, "the turn that left the queue still has a place there", func() bool {
				record := recordOf(task(t, remote, next.ID))
				return record["state"] == "running" && record["position"] == nil
			})
			if record := recordOf(task(t, remote, last.ID)); record["position"] != 1.0 {
				t.Errorf("the task has the turn %+v, want the position 1", record)
			}
		})
	}
}
