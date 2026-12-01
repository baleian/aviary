package app

import (
	"context"
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"aviary/supervisor/store"
)

// activity is the URI of the extension with which an agent tells a turn as
// Aviary records it.
const activity = "https://github.com/baleian/aviary/blob/main/docs/src/content/docs/reference/extensions/activity/v1.md"

// recordOf returns the turn's record that the task has for a caller of the
// activity extension, or nil if it has none.
func recordOf(task *a2a.Task) map[string]any {
	record, _ := task.Metadata[activity].(map[string]any)
	return record
}

// A caller that asks for the activity extension gets, with each task, the
// turn as the API returns it. The turn of a task that has not ended has what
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

			// The task of the turn that has ended has the turn as the API
			// returns it.
			runner.report(answered("1", "cancelled", ""))
			runner.report(finished("end_turn", &store.Usage{TotalTokens: 18, InputTokens: 11, OutputTokens: 7}))
			var record map[string]any
			if status, _ := s.request(http.MethodGet, "/v1/turns/"+string(accepted.ID), "", &record); status != http.StatusOK {
				t.Fatalf("GET the turn: status %d", status)
			}
			if read := recordOf(task(t, caller, accepted.ID)); !reflect.DeepEqual(read, record) || len(types(record)) != 4 || record["usage"] == nil {
				t.Errorf("the task has the record %+v, want the turn %+v", read, record)
			}
			for what, read := range map[string]*a2a.Task{"read": task(t, plain, accepted.ID), "sent": tell(t, plain, saying("", "hello"))} {
				if len(read.Metadata) != 0 {
					t.Errorf("the task that a caller that does not ask has %s has the metadata %+v", what, read.Metadata)
				}
			}
		})
	}
}
