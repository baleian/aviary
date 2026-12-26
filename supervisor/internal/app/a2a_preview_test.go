package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aevent"
	"github.com/a2aproject/a2a-go/v2/a2aext/structuredinput"
	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/events"
)

func sourceURL(t *testing.T, parts []*a2a.Part, kind string) string {
	t.Helper()
	for _, part := range parts {
		if link, ok := part.Content.(a2a.URL); ok && part.MediaType == kind {
			return string(link)
		}
	}
	t.Fatalf("no %q link in %d parts", kind, len(parts))
	return ""
}

func checkSource(t *testing.T, link, want string, status int) {
	t.Helper()
	res, err := httpClient.Get(link)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	got, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != status || want != "" && string(got) != want {
		t.Fatalf("%s: HTTP %d got %d bytes want %d, %v", link, res.StatusCode, len(got), len(want), err)
	}
}

// Use the public SDK without negotiating any extensions. The first send,
// a second subscriber and a late reader must agree on the same result.
func TestLinkedResponse(t *testing.T) {
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			s := install(t).supervisor()
			agent := s.agent()
			client := s.remote(agent, binding)
			ctx, cancel := context.WithTimeout(t.Context(), patience)
			defer cancel()
			large := strings.Repeat("한글", 3000)
			stream := receiving(t, client.SendStreamingMessage(ctx, &a2a.SendMessageRequest{Message: saying("", large)}))
			first := expect[*a2a.Task](stream)
			if len(first.History) != 1 || first.Metadata[activity] != nil || len(first.History[0].Parts[0].Text()) > 2048 {
				t.Fatal("unbounded input")
			}
			input := sourceURL(t, first.History[0].Parts, "application/json")
			res, err := httpClient.Get(input)
			if err != nil {
				t.Fatal(err)
			}
			var msg a2a.Message
			err = json.NewDecoder(res.Body).Decode(&msg)
			res.Body.Close()
			if err != nil || len(msg.Parts) != 1 || msg.Parts[0].Text() != large {
				t.Fatal("input", res.StatusCode, err)
			}
			runner := s.service.TurnWith(t, string(first.ID))
			runner.Tell("started", started)
			runner.Tell("message.delta", map[string]string{"text": "start"})
			for {
				if delta, ok := stream.next().(*a2a.TaskArtifactUpdateEvent); ok {
					if delta.Artifact.Parts[0].Text() != "start" {
						t.Fatal("first chunk")
					}
					break
				}
			}
			runner.Tell("message.delta", map[string]string{"text": large})
			prefix := "start" + large
			eventually(t, "linked committed prefix", func() bool {
				got := task(t, client, first.ID)
				return len(got.Artifacts) > 0 && len(got.Artifacts[0].Parts) >= 3
			})
			sub := receiving(t, client.SubscribeToTask(ctx, &a2a.SubscribeToTaskRequest{ID: first.ID}))
			active := expect[*a2a.Task](sub)
			pinned := sourceURL(t, active.Artifacts[0].Parts, "text/plain")
			checkSource(t, pinned, prefix, 200)
			activityStream := receiving(t, s.remote(agent, binding, activity).SubscribeToTask(ctx, &a2a.SubscribeToTaskRequest{ID: first.ID}))
			initial := expect[*a2a.Task](activityStream)
			if initial.Metadata[activity] == nil {
				t.Fatal("no activity on subscription")
			}
			runner.Tell("message.delta", map[string]string{"text": " end"})
			runner.Tell("finished", finished)
			for _, u := range []*updates{stream, sub} {
				var last string
			reading:
				for {
					switch event := u.next().(type) {
					case *a2a.TaskArtifactUpdateEvent:
						if event.Append || event.Artifact.ID != "response" || last != "" {
							t.Fatal("invalid replacement")
						}
						if event.LastChunk {
							last = sourceURL(t, event.Artifact.Parts, "text/plain")
						}
					case *a2a.TaskStatusUpdateEvent:
						if event.Status.State == a2a.TaskStateCompleted {
							break reading
						}
					}
				}
				u.ended()
				checkSource(t, last, prefix+" end", 200)
			}
			for {
				event, ok := activityStream.next().(*a2a.TaskStatusUpdateEvent)
				if !ok || event.Status.State != a2a.TaskStateCompleted {
					continue
				}
				update := event.Metadata[activity].(map[string]any)
				data := update["data"].(map[string]any)
				if update["type"] != "turn.snapshot" || data["id"] != string(first.ID) || data["state"] != "completed" || len(data["excerpts"].([]any)) != 1 || data["initial_message_id"] != nil {
					t.Fatal("invalid replacement", update)
				}
				break
			}
			activityStream.ended()
			latest := task(t, client, first.ID)
			parts := latest.Artifacts[0].Parts
			if !strings.Contains(said(latest), "Preview") || len(said(latest)) > 2048 {
				t.Fatal("missing preview label")
			}
			link := sourceURL(t, parts, "text/plain")
			checkSource(t, link, prefix+" end", 200)
			checkSource(t, pinned, prefix, 200)
			checkSource(t, strings.Replace(link, agent, s.agent(), 1), "", 404)
			with := task(t, s.remote(agent, binding, activity), first.ID)
			record := with.Metadata[activity].(map[string]any)
			if len(record["excerpts"].([]any)) != 2 {
				t.Fatal("missing input or response source")
			}
		})
	}
}

func TestLinkedApproval(t *testing.T) {
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			s := install(t).supervisor()
			remote := s.remote(s.agent(), binding, activity)
			// The runner takes long texts out of a call. A call of many short
			// values is a body as a whole.
			for _, long := range []string{"", "text", "call"} {
				sent := tell(t, remote, saying("", "go"))
				runner := s.service.TurnWith(t, string(sent.ID))
				runner.Tell("started", started)
				other := "q"
				if long != "" {
					other = strings.Repeat("q", 9000)
				}
				input := map[string]any{"target": int64(9007199254740993), "other": other}
				call := map[string]any{"id": "approve", "input": input}
				raw, _ := json.Marshal(call)
				request := map[string]any{"id": "1", "tool_call": call, "options": asks["options"]}
				kind, whole := "text/plain", other
				var body v1.Body
				switch long {
				case "text":
					body = runner.Body("/tool_call/input/other", other)
					input["other"] = other[:1024]
				case "call":
					kind, whole = "application/json", string(raw)
					body = runner.Body("/tool_call", whole)
					body.JSON, request["tool_call"] = true, nil
				}
				if long != "" {
					request["bodies"] = []v1.Body{body}
				}
				runner.Tell("approval.requested", request)
				var got *a2a.Task
				eventually(t, "approval", func() bool { got = task(t, remote, sent.ID); return got.Status.State == a2a.TaskStateInputRequired })
				data, _ := json.Marshal(got)
				if long == "" {
					if strings.Contains(string(data), "9007199254740992") || strings.Count(string(data), "9007199254740993") < 3 {
						t.Fatal(string(data))
					}
				} else {
					if len(data) > 16<<10 {
						t.Fatal(len(data))
					}
					link := sourceURL(t, got.Status.Message.Parts, kind)
					checkSource(t, link, whole, 200)
					list, err := remote.ListTasks(t.Context(), &a2a.ListTasksRequest{ContextID: sent.ContextID, HistoryLength: new(int)})
					if err != nil || len(list.Tasks) != 1 || len(list.Tasks[0].Artifacts) > 0 || sourceURL(t, list.Tasks[0].Status.Message.Parts, kind) != link {
						t.Fatal(err)
					}
					wrong := a2a.NewMessageForTask(a2a.MessageRoleUser, got, a2a.NewTextPart("maybe"))
					again := tell(t, remote, wrong)
					if again.Status.State != a2a.TaskStateInputRequired || !strings.Contains(again.Status.Message.Parts[0].Text(), "not taken") || sourceURL(t, again.Status.Message.Parts, kind) != link {
						t.Fatal("lost retry or source", again.Status)
					}
				}
				answer := answering(t, got, "1", "once")
				answer.ID = strings.Repeat("x", 257)
				if _, err := remote.SendMessage(t.Context(), &a2a.SendMessageRequest{Message: answer, Config: &a2a.SendMessageConfig{ReturnImmediately: true}}); !errors.Is(err, a2a.ErrInvalidParams) {
					t.Fatalf("overlong answer ID: %v", err)
				}
				if current := task(t, remote, sent.ID); current.Status.State != a2a.TaskStateInputRequired {
					t.Fatal("rejected answer cleared approval")
				}
				answer.ID = strings.Repeat("x", 256)
				resumed := tell(t, remote, answer)
				if resumed.Status.State != a2a.TaskStateWorking {
					t.Fatal("not resumed", resumed.Status.State)
				}
				if id, option := runner.Answered(t); id != "1" || option != "once" {
					t.Fatal(id, option)
				}
				runner.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
				runner.Tell("finished", finished)
			}
		})
	}
}

// More public messages than fit on the card. Only the missing messages
// belong in the list, in order and without intervening private records.
func TestLinkedMessageList(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent := s.agent()
	remote := s.remote(agent, bindings[0])
	sent := tell(t, remote, saying("", "say"))
	runner := s.service.TurnWith(t, string(sent.ID))
	runner.Tell("started", started)
	for i := 1; i <= 52; i++ {
		runner.Tell("thought.delta", map[string]string{"text": "private"})
		runner.Tell("message.delta", map[string]string{"text": fmt.Sprint(i)})
	}
	runner.Tell("finished", finished)
	eventually(t, "all messages", func() bool { return task(t, remote, sent.ID).Status.State == a2a.TaskStateCompleted })
	for _, binding := range bindings {
		client := s.remote(agent, binding)
		one := 1
		saved, err := client.GetTask(t.Context(), &a2a.GetTaskRequest{ID: sent.ID, HistoryLength: &one})
		if err != nil || len(saved.History) != 1 || saved.History[0].Parts[0].Text() != "52" {
			t.Fatal(err, saved)
		}
		parts := saved.Artifacts[0].Parts
		if parts[0].Text() != "1" || parts[len(parts)-1].Text() != "\n\n52" || strings.Contains(said(saved), "private") {
			t.Fatal(said(saved))
		}
		with := task(t, s.remote(agent, binding, activity), sent.ID)
		if with.Metadata[activity].(map[string]any)["more_messages"] != true {
			t.Fatal("missing intermediate messages")
		}
		link := sourceURL(t, parts, "application/json")
		res, err := httpClient.Get(link)
		if err != nil {
			t.Fatal(err)
		}
		var files [][]*a2a.Part
		err = json.NewDecoder(res.Body).Decode(&files)
		res.Body.Close()
		if err != nil || len(files) != 35 {
			t.Fatal(link, res.StatusCode, len(files), err)
		}
		for i, group := range files {
			if len(group) != 1 || group[0].Text() != fmt.Sprint(i+17) {
				t.Fatal(i, group)
			}
		}
	}
}

func TestLinkedImage(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent := s.agent()
	remote := s.remote(agent, bindings[0])
	sent := tell(t, remote, saying("", "draw"))
	runner := s.service.TurnWith(t, string(sent.ID))
	runner.Tell("started", started)
	body := strings.Repeat("image", 4096)
	data := runner.Body("/content/data", base64.StdEncoding.EncodeToString([]byte(body)))
	runner.Tell("message.delta", map[string]any{"content": map[string]string{"type": "image", "mimeType": "image/png", "data": ""}, "bodies": []v1.Body{data}})
	runner.Tell("finished", finished)
	eventually(t, "image ready", func() bool { return task(t, remote, sent.ID).Status.State == a2a.TaskStateCompleted })
	for _, binding := range bindings {
		reply := task(t, s.remote(agent, binding), sent.ID)
		checkSource(t, sourceURL(t, reply.Artifacts[0].Parts, "image/png"), body, 200)
	}
}

func TestPreviewIdentity(t *testing.T) {
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			s := install(t).supervisor()
			client := s.remote(s.agent(), binding, activity)
			invalid := saying("", "never accepted")
			invalid.ID = strings.Repeat("x", 254) + "한"
			if _, err := client.SendMessage(t.Context(), &a2a.SendMessageRequest{Message: invalid, Config: &a2a.SendMessageConfig{ReturnImmediately: true}}); !errors.Is(err, a2a.ErrInvalidParams) {
				t.Fatalf("overlong message ID: %v", err)
			}
			if page, err := client.ListTasks(t.Context(), &a2a.ListTasksRequest{}); err != nil || page.TotalSize != 0 {
				t.Fatal("rejected message started a task", err)
			}
			for _, input := range []struct{ id, text string }{
				{uuid.NewString(), "hello"},
				{"customer/한글", strings.Repeat("x", 9000)},
				{strings.Repeat("x", 253) + "한", strings.Repeat("y", 9000)},
			} {
				message := saying("", input.text)
				message.ID = input.id
				first := tell(t, client, message)
				check := func(label string, got *a2a.Task) {
					t.Helper()
					record := got.Metadata[activity].(map[string]any)
					if len(got.History) == 0 {
						t.Fatal("no input", label)
					}
					if h := got.History[0].ID; h != message.ID || record["initial_message_id"] != message.ID {
						t.Errorf("%s: history or activity lost the original %d-byte ID", label, len(input.id))
					}
				}
				check("first", first)
				retry := tell(t, client, message)
				if retry.ID != first.ID || retry.ContextID != first.ContextID {
					t.Fatal("duplicated task")
				}
				check("retry", retry)
				if len(input.text)+len(input.id) > 8192 {
					res, err := httpClient.Get(sourceURL(t, first.History[0].Parts, "application/json"))
					if err != nil {
						t.Fatal(err)
					}
					var full a2a.Message
					err = json.NewDecoder(res.Body).Decode(&full)
					res.Body.Close()
					if err != nil || full.ID != message.ID || full.Parts[0].Text() != message.Parts[0].Text() {
						t.Fatal("original input changed", err)
					}
				}
				runner := s.service.TurnWith(t, string(first.ID))
				runner.Tell("started", started)
				runner.Tell("message.delta", map[string]string{"text": "ok"})
				runner.Tell("finished", finished)
				eventually(t, "finished", func() bool { return task(t, client, first.ID).Status.State == a2a.TaskStateCompleted })
				check("get", task(t, client, first.ID))
				if len(input.text) > 8192 {
					var page json.RawMessage
					if status := s.request("GET", "/v1/sessions/"+first.ContextID+"/turns?limit=1", "", &page); status != 200 || len(page) > 8192 {
						t.Fatalf("session preview returned HTTP %d, %d bytes for a short turn", status, len(page))
					}
				}
				length := 2
				page, err := client.ListTasks(t.Context(), &a2a.ListTasksRequest{ContextID: first.ContextID, HistoryLength: &length})
				if err != nil || len(page.Tasks) != 1 {
					t.Fatal(err)
				}
				check("list", page.Tasks[0])
				length = 1
				last, err := client.GetTask(t.Context(), &a2a.GetTaskRequest{ID: first.ID, HistoryLength: &length})
				if err != nil || len(last.History) != 1 || last.History[0].Role != a2a.MessageRoleAgent || last.Metadata[activity].(map[string]any)["initial_message_id"] != nil {
					t.Fatal("truncated history", err)
				}
			}
		})
	}
}

func TestSnapshotSurfaces(t *testing.T) {
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			s := install(t).supervisor()
			agent := s.agent(`"a2ui":true`)
			remote := s.remote(agent, binding)
			for _, text := range []string{"", "done"} {
				stream := receiving(t, remote.SendStreamingMessage(t.Context(), &a2a.SendMessageRequest{Message: showing("", "draw")}))
				first := expect[*a2a.Task](stream)
				given := s.service.TurnWith(t, string(first.ID))
				given.Tell("started", started)
				given.Tell("tool.call", map[string]string{"id": "big", "title": strings.Repeat("x", 6000), "status": "completed"})
				given.Tell("tool.call", map[string]string{"id": "nul\x00id", "status": "completed"})
				for i := 1; i <= 32; i++ {
					given.Tell("tool.call", map[string]string{"id": fmt.Sprint(i), "status": "completed"})
				}
				given.Tell("surface.update", map[string]any{"id": "mail", "message": created})
				if text != "" {
					given.Tell("message.delta", map[string]string{"text": text})
				}
				// Wait for the stored surface, independently of its A2A projection.
				eventually(t, "stored surface", func() bool {
					asked, err := s.store.SurfaceAsked(t.Context(), uuid.MustParse(string(first.ID)), "mail")
					return err == nil && !asked
				})
				sub := receiving(t, remote.SubscribeToTask(t.Context(), &a2a.SubscribeToTaskRequest{ID: first.ID}))
				active := expect[*a2a.Task](sub)
				given.Tell("finished", finished)
				check := func(label string, artifacts []*a2a.Artifact) {
					t.Helper()
					for _, a := range artifacts {
						if a.ID == "surfaces" && drawsIn(&a2a.Message{Parts: a.Parts}, created) {
							return
						}
					}
					t.Errorf("%s: missing A2UI result (text %q)", label, text)
				}
				for name, u := range map[string]*updates{"first send": stream, "subscription": sub} {
					var final []*a2a.Artifact
					for {
						e := u.next()
						if a, ok := e.(*a2a.TaskArtifactUpdateEvent); ok && a.LastChunk && !a.Append {
							final = append(final, a.Artifact)
						}
						if status, ok := e.(*a2a.TaskStatusUpdateEvent); ok && status.Status.State == a2a.TaskStateCompleted {
							break
						}
					}
					u.ended()
					check(name, final)
				}
				latest := task(t, remote, first.ID)
				check("rejoin", active.Artifacts)
				check("get", latest.Artifacts)
				if said(latest) != text {
					t.Fatal("changed response", said(latest))
				}
				press := showing(first.ContextID, "follow up")
				press.ReferenceTasks = []a2a.TaskID{first.ID}
				press.Parts = append(press.Parts, acting("mail", "send", nil))
				next := tell(t, remote, press)
				follow := s.service.TurnWith(t, string(next.ID))
				if !strings.Contains(string(follow.Action), `"surface":"mail"`) {
					t.Fatal(string(follow.Action))
				}
				follow.Tell("started", started)
				follow.Tell("finished", finished)
			}
		})
	}
}

func TestSurfaceIndex(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent := s.agent(`"a2ui":true`)
	client := s.remote(agent, bindings[0])
	sent := tell(t, client, showing("", "draw"))
	given := s.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)
	for i := range 32 {
		given.Tell("tool.call", map[string]string{"id": fmt.Sprint(i), "status": "completed"})
	}
	surface := func(i int) string {
		title := "short"
		if i == 0 {
			title = strings.Repeat("long", 2000)
		}
		return fmt.Sprintf(`{"createSurface":{"surfaceId":"%d","title":"%s"}}`, i, title)
	}
	for i := range 33 {
		given.Tell("surface.update", map[string]any{"id": fmt.Sprint(i), "message": json.RawMessage(surface(i))})
	}
	given.Tell("surface.update", map[string]any{"id": "mail", "message": created})
	given.Tell("surface.waiting", map[string]string{"id": "mail", "request": "1"})
	eventually(t, "waiting", func() bool { return task(t, client, sent.ID).Status.State == a2a.TaskStateInputRequired })
	snapshot := task(t, client, sent.ID)
	if len(snapshot.Artifacts) != 1 || len(snapshot.Status.Message.Parts) < 3 || !drawsIn(&a2a.Message{Parts: snapshot.Status.Message.Parts[2:]}, created) {
		t.Fatal("missing question")
	}
	link := sourceURL(t, snapshot.Artifacts[0].Parts, "application/json")
	res, err := httpClient.Get(link)
	if err != nil {
		t.Fatal(err)
	}
	var groups [][]*a2a.Part
	err = json.NewDecoder(res.Body).Decode(&groups)
	res.Body.Close()
	if err != nil || len(groups) != 33 {
		t.Fatalf("got %d surfaces, %v", len(groups), err)
	}
	checkSource(t, sourceURL(t, groups[0], "application/a2ui+json"), "["+surface(0)+"]", 200)
	var last any
	if err := json.Unmarshal([]byte(surface(32)), &last); err != nil || !drawsIn(&a2a.Message{Parts: groups[32]}, last) {
		t.Fatal(groups[32], err)
	}
	checkSource(t, strings.Replace(link, agent, s.agent(), 1), "", 404)
	given.Tell("surface.cancelled", map[string]string{"id": "mail", "request": "1"})
	given.Tell("surface.update", map[string]any{"id": "0", "message": map[string]any{"version": "1.0"}})
	given.Tell("finished", finished)
	eventually(t, "finished", func() bool { return task(t, client, sent.ID).Status.State == a2a.TaskStateCompleted })
	checkSource(t, link, "", 412)
	checkSource(t, sourceURL(t, groups[0], "application/a2ui+json"), "", 410)
}

func TestApprovalStatusTarget(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	remote := s.remote(s.agent(), a2a.TransportProtocolHTTPJSON, activity)
	sent := tell(t, remote, saying("", "review"))
	given := s.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)
	for _, id := range []string{"1", "2"} {
		if id == "2" {
			for n := range 32 {
				given.Tell("tool.call", map[string]string{"id": fmt.Sprint(n), "status": "completed"})
			}
		}
		given.Tell("approval.requested", map[string]any{"id": id, "tool_call": map[string]any{"title": "edit", "input": map[string]string{"path": id + ".go"}}, "options": asks["options"]})
	}
	eventually(t, "two approvals", func() bool {
		open, err := s.store.OpenTurnRequests(t.Context(), uuid.MustParse(string(sent.ID)))
		return err == nil && len(open) == 2
	})
	for _, id := range []string{"1", "2"} {
		stream := receiving(t, remote.SubscribeToTask(t.Context(), &a2a.SubscribeToTaskRequest{ID: sent.ID}))
		current := expect[*a2a.Task](stream)
		stream.ended()
		req, err := structuredinput.ParseRequest(current.Status.Message)
		data, _ := json.Marshal(current.Status.Message)
		if err != nil || req == nil || req.ID != id || !strings.Contains(string(data), id+".go") {
			t.Fatal(id, string(data), err)
		}
		tell(t, remote, answering(t, current, id, "once"))
		// Hold the first confirmation until the second question has been shown.
		if id == "2" {
			given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
		}
		for {
			got, option := given.Answered(t)
			if option != "once" {
				t.Fatal(got, option)
			}
			if got == id {
				break
			}
			if got != "1" || id != "2" {
				t.Fatal(got, id)
			}
		}
	}
	given.Tell("approval.resolved", map[string]string{"id": "2", "outcome": "selected", "option_id": "once"})
	given.Tell("finished", finished)
}

type surfaceSequence struct {
	name               string
	tools              int
	textFirst, waiting bool
}

func TestSurfaceHistoryWindow(t *testing.T) {
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			s := install(t).supervisor()
			remote := s.remote(s.agent(`"a2ui":true`), binding)
			for _, tc := range []surfaceSequence{
				{"short", 0, false, false},
				{"waiting", 0, false, true},
				{"surface before text", 32, false, false},
				{"surface after text", 32, true, false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					sent := tell(t, remote, showing("", "draw"))
					given := s.service.TurnWith(t, string(sent.ID))
					given.Tell("started", started)
					for i := range tc.tools {
						given.Tell("tool.call", map[string]string{"id": fmt.Sprint(i), "status": "completed"})
					}
					draw := func() { given.Tell("surface.update", map[string]any{"id": "mail", "message": created}) }
					if !tc.textFirst {
						draw()
					}
					given.Tell("message.delta", map[string]string{"text": "done"})
					if tc.textFirst {
						draw()
					}
					state := a2a.TaskStateCompleted
					if tc.waiting {
						given.Tell("surface.waiting", map[string]string{"id": "mail", "request": "1"})
						state = a2a.TaskStateInputRequired
					} else {
						given.Tell("finished", finished)
					}
					eventually(t, "answer ready", func() bool { return task(t, remote, sent.ID).Status.State == state })
					for n := -1; n <= 2; n++ {
						var limit *int
						if n >= 0 {
							limit = &n
						}
						read, err := remote.GetTask(t.Context(), &a2a.GetTaskRequest{ID: sent.ID, HistoryLength: limit})
						if err != nil {
							t.Fatal(err)
						}
						tc.check(t, "get", read, n, true)
						for _, include := range []bool{false, true} {
							list, err := remote.ListTasks(t.Context(), &a2a.ListTasksRequest{ContextID: sent.ContextID, HistoryLength: limit, IncludeArtifacts: include})
							if err != nil || len(list.Tasks) != 1 {
								t.Fatal(err)
							}
							tc.check(t, "list", list.Tasks[0], n, include)
						}
					}
					if tc.waiting {
						wrong := a2a.NewMessageForTask(a2a.MessageRoleUser, sent, acting("other", "send", nil))
						one := 1
						reply, err := remote.SendMessage(t.Context(), &a2a.SendMessageRequest{
							Message: wrong, Config: &a2a.SendMessageConfig{HistoryLength: &one, ReturnImmediately: true},
						})
						if err != nil {
							t.Fatal(err)
						}
						retry := reply.(*a2a.Task)
						if retry.Status.State != a2a.TaskStateInputRequired || !strings.Contains(retry.Status.Message.Parts[0].Text(), "not taken") {
							t.Fatal("missing retry diagnostic")
						}
						tc.check(t, "retry", retry, one, true)
						given.Tell("surface.cancelled", map[string]string{"id": "mail", "request": "1"})
						given.Tell("finished", finished)
					}
				})
			}
		})
	}
}

func (tc surfaceSequence) check(t *testing.T, label string, got *a2a.Task, limit int, artifacts bool) {
	t.Helper()
	var order []string
	copies := 0
	for _, m := range got.History {
		switch {
		case drawsIn(m, created):
			order = append(order, "surface")
			copies++
		case len(m.Parts) == 1:
			order = append(order, m.Parts[0].Text())
		default:
			t.Fatal("unexpected history entry")
		}
	}
	want := []string{"draw", "surface", "done"}
	if tc.textFirst {
		want[1], want[2] = want[2], want[1]
	}
	if tc.tools > 0 && artifacts {
		want = []string{"draw", "done"}
	}
	if limit >= 0 && limit < len(want) {
		want = want[len(want)-limit:]
	}
	if !slices.Equal(order, want) || !artifacts && len(got.Artifacts) != 0 || artifacts && said(got) != "done" {
		t.Errorf("%s artifacts=%t limit=%d: history %q want %q, artifacts %d", label, artifacts, limit, order, want, len(got.Artifacts))
	}
	for _, a := range got.Artifacts {
		if a.ID == "surfaces" && drawsIn(&a2a.Message{Parts: a.Parts}, created) {
			copies++
		}
	}
	if m := got.Status.Message; m != nil {
		for _, part := range m.Parts {
			if drawsIn(&a2a.Message{Parts: a2a.ContentParts{part}}, created) {
				copies++
			}
		}
	}
	if (artifacts || tc.waiting) && copies != 1 {
		t.Errorf("%s artifacts=%t limit=%d: got %d copies of the surface", label, artifacts, limit, copies)
	}
}

func TestSurfaceBecomesQuestion(t *testing.T) {
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			s := install(t).supervisor()
			remote := s.remote(s.agent(`"a2ui":true`), binding)
			stream := receiving(t, remote.SendStreamingMessage(t.Context(), &a2a.SendMessageRequest{Message: showing("", "draw")}))
			first := expect[*a2a.Task](stream)
			given := s.service.TurnWith(t, string(first.ID))
			given.Tell("started", started)
			given.Tell("tool.call", map[string]string{"id": "nul\x00id", "status": "completed"})
			for i := range 32 {
				given.Tell("tool.call", map[string]string{"id": fmt.Sprint(i), "status": "completed"})
			}
			given.Tell("surface.update", map[string]any{"id": "mail", "message": created})
			for {
				if e, ok := stream.next().(*a2a.TaskStatusUpdateEvent); ok && drawsIn(e.Status.Message, created) {
					break
				}
			}
			// Force snapshot delivery without changing the visible result.
			given.Tell("thought.delta", map[string]string{"text": strings.Repeat("x", 6000)})
			for {
				if e, ok := stream.next().(*a2a.TaskArtifactUpdateEvent); ok && e.Artifact.ID == "surfaces" {
					if e.Append || !drawsIn(&a2a.Message{Parts: e.Artifact.Parts}, created) {
						t.Fatal("invalid result")
					}
					first.Artifacts = []*a2a.Artifact{e.Artifact}
					break
				}
			}
			sub := receiving(t, remote.SubscribeToTask(t.Context(), &a2a.SubscribeToTaskRequest{ID: first.ID}))
			current := expect[*a2a.Task](sub)
			if len(current.Artifacts) != 1 || current.Artifacts[0].ID != "surfaces" {
				t.Fatal("missing initial surface")
			}
			given.Tell("surface.waiting", map[string]string{"id": "mail", "request": "1"})
			for updates, view := range map[*updates]*a2a.Task{stream: first, sub: current} {
				for {
					event := updates.next()
					if e, ok := event.(*a2a.TaskStatusUpdateEvent); ok && e.Status.State == a2a.TaskStateInputRequired {
						if len(e.Status.Message.Parts) < 3 || !drawsIn(&a2a.Message{Parts: e.Status.Message.Parts[2:]}, created) {
							t.Fatal("missing question")
						}
						break
					}
					if e, ok := event.(*a2a.TaskArtifactUpdateEvent); ok {
						var err error
						view, err = a2aevent.ApplyArtifactUpdate(view, e)
						if err != nil {
							t.Fatal(err)
						}
					}
				}
				updates.ended()
				for _, a := range view.Artifacts {
					if a.ID == "surfaces" {
						if len(a.Parts) != 1 || a.Parts[0].MediaType != "application/a2ui+json" {
							t.Fatal("invalid replacement")
						}
						if data, ok := a.Parts[0].Data().([]any); !ok || len(data) != 0 {
							t.Error("the stream kept a stale result")
						}
					}
				}
			}
			if len(task(t, remote, first.ID).Artifacts) != 0 {
				t.Error("the question is still a result")
			}
			if asked, err := s.store.SurfaceAsked(t.Context(), uuid.MustParse(string(first.ID)), "mail"); err != nil || !asked {
				t.Fatal("waiting surface not recognized", err)
			}
			given.Tell("surface.cancelled", map[string]string{"id": "mail", "request": "1"})
			given.Tell("finished", finished)
		})
	}
}

func TestLiveSurfaceResult(t *testing.T) {
	edit := map[string]any{"version": "1.0", "updateDataModel": map[string]any{"surfaceId": "mail", "path": "/body", "value": "hello"}}
	remove := map[string]any{"version": "1.0", "deleteSurface": map[string]any{"surfaceId": "mail"}}
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			s := install(t).supervisor()
			client := s.remote(s.agent(`"a2ui":true`), binding)
			for _, tc := range []struct {
				name     string
				changes  []any
				approval bool
			}{
				{"unchanged", nil, false},
				{"edit", []any{edit}, false},
				{"delete", []any{edit, remove}, false},
				{"edit before approval", []any{edit}, true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					message := showing("", "draw")
					sent := tell(t, client, message)
					given := s.service.TurnWith(t, string(sent.ID))
					given.Tell("started", started)
					draw := func(m any) { given.Tell("surface.update", map[string]any{"id": "mail", "message": m}) }
					draw(created)
					query := &a2a.GetTaskRequest{ID: sent.ID, HistoryLength: new(int)}
					shows := func(task *a2a.Task, messages ...any) bool {
						return len(task.Artifacts) == 1 && task.Artifacts[0].ID == "surfaces" && drawsIn(&a2a.Message{Parts: task.Artifacts[0].Parts}, messages...)
					}
					eventually(t, "first drawing", func() bool {
						view, err := client.GetTask(t.Context(), query)
						return err == nil && shows(view, created)
					})
					stream := receiving(t, client.SendStreamingMessage(t.Context(), &a2a.SendMessageRequest{
						Message: message, Config: &a2a.SendMessageConfig{HistoryLength: new(int)},
					}))
					view := expect[*a2a.Task](stream)
					if view.ID != sent.ID || len(view.History) != 0 || !shows(view, created) {
						t.Fatal("retry did not start from the existing drawing")
					}
					apply := func(e a2a.Event) {
						var err error
						view, err = a2aevent.ApplyUpdate(view, e)
						if err != nil {
							t.Fatal(err)
						}
					}
					// The live renderer sees each change before the turn ends.
					for _, change := range tc.changes {
						draw(change)
						update := expect[*a2a.TaskStatusUpdateEvent](stream)
						if !drawsIn(update.Status.Message, change) {
							t.Fatal("lost live drawing")
						}
						apply(update)
					}
					if tc.approval {
						given.Tell("approval.requested", asks)
					} else {
						given.Tell("finished", finished)
					}
					last := stream.next()
					if update, ok := last.(*a2a.TaskArtifactUpdateEvent); ok {
						if len(tc.changes) == 0 || update.Append || update.LastChunk == tc.approval {
							t.Fatal("unexpected result update")
						}
						apply(update)
						last = stream.next()
					}
					apply(last)
					stream.ended()
					final, err := client.GetTask(t.Context(), query)
					want := append([]any{created}, tc.changes...)
					if err != nil || !shows(final, want...) {
						t.Fatal("wrong final task", err)
					}
					if view.Status.State != final.Status.State || !shows(view, want...) {
						t.Error("live status updates arrived but the SDK result differs from GetTask")
					}
					if tc.approval {
						given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "cancelled"})
						given.Tell("finished", finished)
					}
				})
			}
		})
	}
}

// A large tool response and a long thought must not cut off the answer.
// Wait for each part while the runner is still active.
func TestContinuousActivity(t *testing.T) {
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			s := install(t).supervisor()
			remote := s.remote(s.agent(), binding, activity)
			ctx, cancel := context.WithTimeout(t.Context(), patience)
			defer cancel()
			stream := receiving(t, remote.SendStreamingMessage(ctx, &a2a.SendMessageRequest{Message: saying("", "work")}))
			first := expect[*a2a.Task](stream)
			runner := s.service.TurnWith(t, string(first.ID))
			runner.Tell("started", started)
			for i := range 100 {
				runner.Tell("tool.call", map[string]string{"id": fmt.Sprint(i), "status": "completed", "title": "read", "output": strings.Repeat("x", 740)})
			}
			output := runner.Body("/output", strings.Repeat("log", 3000))
			runner.Tell("tool.update", map[string]any{"id": "3", "output": "log", "bodies": []v1.Body{output}})
			for range 10 {
				runner.Tell("thought.delta", map[string]string{"text": strings.Repeat("t", 7200)})
			}
			calls, thoughts := 0, 0
			for i := range 12 {
				text := strings.Repeat("한", 2100) + fmt.Sprint(i)
				runner.Tell("message.delta", map[string]string{"text": text, "message_id": fmt.Sprint(i / 6)})
				for {
					switch event := stream.next().(type) {
					case *a2a.TaskStatusUpdateEvent:
						switch toldIn(t, event.Metadata) {
						case "tool.call":
							calls++
						case "thought.delta":
							thoughts++
						case "turn.snapshot":
							t.Fatal("lost the live stream while producing an answer")
						}
					case *a2a.TaskArtifactUpdateEvent:
						if i == 6 {
							text = "\n\n" + text
						}
						if event.Artifact.Parts[0].Text() != text || event.Append != (i != 0) {
							t.Fatalf("wrong delta %d", i)
						}
						data := event.Metadata[activity].(map[string]any)["data"].(map[string]any)
						if (data["begins"] == true) != (i%6 == 0) {
							t.Fatalf("wrong boundary at %d", i)
						}
						goto next
					}
				}
			next:
			}
			if calls != 100 || thoughts != 10 {
				t.Fatalf("got %d calls and %d thoughts", calls, thoughts)
			}
			runner.Tell("finished", finished)
			for {
				if last, ok := stream.next().(*a2a.TaskStatusUpdateEvent); ok && last.Status.State == a2a.TaskStateCompleted {
					break
				}
			}
			stream.ended()
		})
	}
}

func TestActivityAfterOversizedImage(t *testing.T) {
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			s := install(t).supervisor()
			agent := s.agent()
			client := s.remote(agent, binding, activity)
			ctx, cancel := context.WithTimeout(t.Context(), patience)
			defer cancel()
			stream := receiving(t, client.SendStreamingMessage(ctx, &a2a.SendMessageRequest{Message: saying("", "draw")}))
			first := expect[*a2a.Task](stream)
			standard := s.remote(agent, binding)
			plain := receiving(t, standard.SubscribeToTask(ctx, &a2a.SubscribeToTaskRequest{ID: first.ID}))
			expect[*a2a.Task](plain)
			runner := s.service.TurnWith(t, string(first.ID))
			runner.Tell("started", started)
			next := func(kind string) map[string]any {
				t.Helper()
				for {
					update := expect[*a2a.TaskStatusUpdateEvent](stream)
					name := toldIn(t, update.Metadata)
					if name == "turn.started" || name == "turn.status" {
						continue
					}
					if name != kind {
						t.Fatalf("got %s, want %s", name, kind)
					}
					return update.Metadata[activity].(map[string]any)
				}
			}
			picture := func(pattern string) v1.Body {
				return runner.Body("/content/0/data", strings.Repeat(pattern, 20000))
			}
			image := func(kind string, body v1.Body) string {
				t.Helper()
				runner.Tell(kind, map[string]any{"id": "draw", "content": []any{map[string]string{"type": "image", "mimeType": "image/png", "data": ""}}, "bodies": []v1.Body{body}})
				raw, _ := json.Marshal(next(kind)["data"])
				var update struct{ Bodies []v1.Body }
				if len(raw) > 2048 || json.Unmarshal(raw, &update) != nil || len(update.Bodies) != 1 || update.Bodies[0] != body {
					t.Fatalf("the event does not say where the picture is: %.2000s", raw)
				}
				return fmt.Sprintf("%s/v1/sessions/%s/turns/%s/bodies/%s?end=%d&decode=base64", s.api, first.ContextID, first.ID, body.ID, body.End)
			}
			// Empty pieces advance the log but cannot occupy a source position.
			runner.Tell("message.delta", map[string]any{"text": "", "content": nil})
			runner.Tell("thought.delta", map[string]string{"text": ""})
			blue := picture("AQID")
			old := image("tool.call", blue)
			checkSource(t, old, strings.Repeat("\x01\x02\x03", 20000), 200)
			runner.Tell("thought.delta", map[string]string{"text": " "})
			if data := next("thought.delta")["data"].(map[string]any); data["begins"] != true || data["text"] != " " {
				t.Fatal(data)
			}
			runner.Tell("thought.delta", map[string]any{"text": "", "content": map[string]string{"type": "image", "mimeType": "image/png", "data": "AQID"}})
			if data := next("thought.delta")["data"].(map[string]any); data["begins"] != true || data["content"] == nil {
				t.Fatal(data)
			}
			runner.Tell("tool.call", map[string]string{"id": "next", "title": "read"})
			if next("tool.call")["data"].(map[string]any)["id"] != "next" {
				t.Fatal("lost next tool")
			}
			for _, text := range []string{"still", " working"} {
				runner.Tell("message.delta", map[string]string{"text": text})
				for _, subscriber := range []*updates{stream, plain} {
					for {
						switch event := subscriber.next().(type) {
						case *a2a.TaskStatusUpdateEvent:
							if subscriber == stream {
								t.Fatalf("unexpected %s", toldIn(t, event.Metadata))
							}
						case *a2a.TaskArtifactUpdateEvent:
							if event.Artifact.Parts[0].Text() != text || (subscriber == stream && toldIn(t, event.Metadata) != "message.delta") {
								t.Fatal("lost live piece")
							}
							goto received
						}
					}
				received:
				}
			}
			if image("tool.update", blue) != old {
				t.Fatal("the same picture has another place")
			}
			checkSource(t, old, "", 200)
			latest := image("tool.update", picture("BAUG"))
			checkSource(t, old, "", 410)
			checkSource(t, latest, strings.Repeat("\x04\x05\x06", 20000), 200)
			runner.Tell("tool.update", map[string]any{"id": "draw", "status": "completed", "content": []any{map[string]string{"type": "text", "text": "done"}}})
			next("tool.update")
			checkSource(t, latest, "", 410)
			runner.Tell("finished", finished)
			for _, subscriber := range []*updates{stream, plain} {
				for {
					if e, ok := subscriber.next().(*a2a.TaskStatusUpdateEvent); ok && e.Status.State == a2a.TaskStateCompleted {
						if subscriber == stream && toldIn(t, e.Metadata) != "turn.completed" {
							t.Fatal("a turn of short events ends with", toldIn(t, e.Metadata))
						}
						break
					}
				}
				subscriber.ended()
			}
		})
	}
}

func TestActivityAfterOversizedMessage(t *testing.T) {
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			s := install(t).supervisor()
			client := s.remote(s.agent(), binding, activity)
			ctx, cancel := context.WithTimeout(t.Context(), patience)
			defer cancel()
			stream := receiving(t, client.SendStreamingMessage(ctx, &a2a.SendMessageRequest{Message: saying("", "draw")}))
			first := expect[*a2a.Task](stream)
			runner := s.service.TurnWith(t, string(first.ID))
			runner.Tell("started", started)
			for i := 1; i <= 3; i++ {
				runner.Tell("thought.delta", map[string]string{"message_id": fmt.Sprint(i), "text": strings.Repeat("x", 80000)})
				for {
					update, ok := stream.next().(*a2a.TaskStatusUpdateEvent)
					if !ok || toldIn(t, update.Metadata) != "turn.snapshot" {
						continue
					}
					record := update.Metadata[activity].(map[string]any)["data"].(map[string]any)
					if len(record["items"].([]any)) == i {
						break
					}
				}
			}
			runner.Tell("message.delta", map[string]string{"text": "still working"})
			for {
				if e, ok := stream.next().(*a2a.TaskArtifactUpdateEvent); ok && e.Artifact.Parts[0].Text() == "still working" {
					break
				}
			}
			runner.Tell("finished", finished)
			for {
				if e, ok := stream.next().(*a2a.TaskStatusUpdateEvent); ok && e.Status.State == a2a.TaskStateCompleted {
					break
				}
			}
			stream.ended()
		})
	}
}

// Hold the reader after turn.started so the question and tools belong to
// the same committed prefix, even if a database notification wakes it.
type heldActivity struct {
	events.Log
	reading, resume chan struct{}
}

func (l heldActivity) Read(ctx context.Context, id uuid.UUID, after string, wait time.Duration) ([]events.Event, error) {
	if after == events.OutputID(1) && wait > 0 {
		select {
		case l.reading <- struct{}{}:
		default:
		}
		select {
		case <-l.resume:
		case <-time.After(patience):
			return nil, context.DeadlineExceeded
		}
	}
	return l.Log.Read(ctx, id, after, wait)
}

func TestActivityApprovalBeforeTool(t *testing.T) {
	for _, binding := range bindings {
		for _, imageAt := range []string{"tool.call", "tool.update"} {
			t.Run(string(binding)+"/"+imageAt, func(t *testing.T) {
				t.Parallel()
				i := install(t)
				held := heldActivity{i.log, make(chan struct{}, 1), make(chan struct{})}
				i.log = held
				s := i.supervisor()
				client := s.remote(s.agent(), binding, activity)
				ctx, cancel := context.WithTimeout(t.Context(), patience)
				defer cancel()
				stream := receiving(t, client.SendStreamingMessage(ctx, &a2a.SendMessageRequest{Message: saying("", "draw")}))
				first := expect[*a2a.Task](stream)
				runner := s.service.TurnWith(t, string(first.ID))
				runner.Tell("started", started)
				select {
				case <-held.reading:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				runner.Tell("approval.requested", asks)
				picture := runner.Body("/content/0/data", strings.Repeat("AQID", 20000))
				draw := map[string]any{"id": "draw", "content": []any{map[string]string{"type": "image", "mimeType": "image/png", "data": ""}}, "bodies": []v1.Body{picture}}
				if imageAt == "tool.call" {
					runner.Tell("tool.call", draw)
				} else {
					runner.Tell("tool.call", map[string]string{"id": "draw", "title": "draw"})
				}
				runner.Tell("tool.call", map[string]any{"id": "other", "content": []any{map[string]string{"type": "text", "text": "separate"}}})
				last := uint64(5)
				if imageAt == "tool.update" {
					runner.Tell("tool.update", draw)
					last++
				}
				eventually(t, "both tools are published", func() bool {
					tail, _ := held.Tail(ctx, uuid.MustParse(string(first.ID)))
					return tail == events.OutputID(last)
				})
				close(held.resume)
				for {
					update := expect[*a2a.TaskStatusUpdateEvent](stream)
					switch kind := toldIn(t, update.Metadata); kind {
					case "turn.started", "turn.status":
						continue
					case "turn.snapshot":
						raw, _ := json.Marshal(update.Metadata[activity].(map[string]any)["data"])
						var record struct {
							Items    []struct{ Type, ID string }
							Excerpts []v1.Excerpt
						}
						if err := json.Unmarshal(raw, &record); err != nil {
							t.Fatal(err)
						}
						if update.Status.State != a2a.TaskStateInputRequired || len(record.Items) != 3 || record.Items[0].Type != "approval" || record.Items[0].ID != "1" || record.Items[1].ID != "draw" || record.Items[2].ID != "other" || len(record.Excerpts) != 1 {
							t.Fatalf("status %v, items %v, excerpts %v", update.Status.State, record.Items, record.Excerpts)
						}
						if ref := record.Excerpts[0]; ref != (v1.Excerpt{TurnID: string(first.ID), Item: 2, Body: picture}) {
							t.Fatal(record.Excerpts)
						}
						link := fmt.Sprintf("%s/v1/sessions/%s/turns/%s/bodies/%s?end=%d&decode=base64", s.api, first.ContextID, first.ID, picture.ID, picture.End)
						checkSource(t, link, strings.Repeat("\x01\x02\x03", 20000), 200)
						stream.ended()
						return
					default:
						t.Fatalf("%s arrived before the approval", kind)
					}
				}
			})
		}
	}
}
