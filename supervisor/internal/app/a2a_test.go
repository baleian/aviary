package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/events/eventstest"
	"aviary/supervisor/internal/store/storetest"
)

// activity is the URI of Aviary's activity extension.
const activity = "https://github.com/baleian/aviary/blob/main/docs/src/content/docs/reference/extensions/activity/v1.md"

// A message without a context begins a session, whose sandbox runs the turn
// of each message. A message waits for its task to end unless it asks not
// to.
func TestTalkingToAnAgent(t *testing.T) {
	t.Parallel()
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			s := install(t).supervisor()
			agent := s.agent(`"instructions": "Be brief."`)
			remote := s.remote(agent, binding)

			hello := saying("", "hello")
			sent := tell(t, remote, hello)
			if sent.Status.State != a2a.TaskStateSubmitted || sent.ContextID == "" {
				t.Errorf("task of the first message = %+v", sent)
			}
			given := s.service.Turn(t)
			if given.ID != string(sent.ID) || given.Text != "hello" || given.Instructions != "Be brief." {
				t.Errorf("runner given turn %s %q with instructions %q", given.ID, given.Text, given.Instructions)
			}
			given.Tell("started", started)
			given.Tell("message.delta", map[string]string{"text": "Hi", "message_id": "m1"})
			given.Tell("message.delta", map[string]string{"text": " there", "message_id": "m1"})
			given.Tell("message.delta", map[string]string{"text": "Bye", "message_id": "m2"})
			given.Tell("finished", finished)
			eventually(t, "the task completes", func() bool {
				return task(t, remote, sent.ID).Status.State == a2a.TaskStateCompleted
			})
			// The task's history is the message, as it was sent, and then
			// what the agent said, a message each.
			done := task(t, remote, sent.ID)
			if said(done) != "Hi there\n\nBye" || len(done.History) != 3 {
				t.Fatalf("completed task says %q, with history %v", said(done), done.History)
			}
			if message := done.History[0]; message.ID != hello.ID || message.Role != a2a.MessageRoleUser ||
				message.TaskID != sent.ID || message.ContextID != sent.ContextID || len(message.Parts) != 1 || message.Parts[0].Text() != "hello" {
				t.Errorf("the task's history begins with %+v, want the message %s", message, hello.ID)
			}
			for i, text := range []string{"Hi there", "Bye"} {
				if message := done.History[i+1]; message.Role != a2a.MessageRoleAgent || message.ID == "" ||
					message.TaskID != sent.ID || len(message.Parts) != 1 || message.Parts[0].Text() != text {
					t.Errorf("the agent's message %d in the history = %+v, want %q", i, message, text)
				}
			}
			if again := task(t, remote, sent.ID); again.History[1].ID != done.History[1].ID {
				t.Error("the agent's message has another ID when the task is read again")
			}
			for _, length := range []int{0, 1} {
				read, err := remote.GetTask(context.Background(), &a2a.GetTaskRequest{ID: sent.ID, HistoryLength: &length})
				if err != nil || len(read.History) != length || length == 1 && read.History[0].Parts[0].Text() != "Bye" {
					t.Errorf("the task with %d messages of history = %+v, %v", length, read.History, err)
				}
			}

			// The next message to the context waits for its task to end.
			answered := make(chan a2a.SendMessageResult, 1)
			failed := make(chan error, 1)
			go func() {
				result, err := remote.SendMessage(context.Background(), &a2a.SendMessageRequest{Message: saying(sent.ContextID, "again")})
				if err != nil {
					failed <- err
					return
				}
				answered <- result
			}()
			next := s.service.Turn(t)
			if next.Text != "again" || next.Sandbox != given.Sandbox {
				t.Errorf("the next turn %q runs in %s, want %s", next.Text, next.Sandbox, given.Sandbox)
			}
			next.Tell("started", started)
			next.Tell("message.delta", map[string]string{"text": "Again?"})
			next.Tell("finished", finished)
			select {
			case result := <-answered:
				done, isTask := result.(*a2a.Task)
				if !isTask || done.Status.State != a2a.TaskStateCompleted || said(done) != "Again?" || done.ContextID != sent.ContextID {
					t.Errorf("answer = %+v", result)
				}
			case err := <-failed:
				t.Fatalf("send the next message: %v", err)
			}
		})
	}
}

// The parts of a message reach the harness as they are, in order: texts,
// files' bytes and files' URLs.
func TestAMessageReachesTheHarnessAsItIs(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	remote := s.remote(s.agent(), a2a.TransportProtocolHTTPJSON)
	picture := a2a.NewRawPart([]byte("a picture"))
	picture.Filename, picture.MediaType = "a.png", "image/png"
	message := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("look at these"), picture,
		a2a.NewFileURLPart("https://files.example.com/b.pdf", "application/pdf"))
	sent := tell(t, remote, message)
	given := s.service.TurnWith(t, string(sent.ID))
	var blocks []string
	for _, block := range given.Prompt {
		var kind struct{ Type, MimeType string }
		_ = json.Unmarshal(block, &kind)
		blocks = append(blocks, kind.Type+":"+kind.MimeType)
	}
	if !slices.Equal(blocks, []string{"text:", "image:image/png", "resource_link:application/pdf"}) || given.Text != "look at these" {
		t.Errorf("the harness was given %s", given.Prompt)
	}
	// The task's history has the message as it was sent.
	if history := task(t, remote, sent.ID).History; len(history) != 1 || len(history[0].Parts) != 3 ||
		history[0].Parts[1].Filename != "a.png" || string(history[0].Parts[1].Raw()) != "a picture" {
		t.Errorf("the task's history = %+v, want the message with its parts", history)
	}
}

// What is said in a turn is in its task after the event log forgets the
// turn: the store has the turn's record once the turn has ended.
func TestAnEndedTaskIsReadFromTheStore(t *testing.T) {
	t.Parallel()
	i := install(t)
	i.retention = 400 * time.Millisecond
	s := i.supervisor()
	remote := s.remote(s.agent(), a2a.TransportProtocolHTTPJSON, activity)
	sent := tell(t, remote, saying("", "hello"))
	given := s.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)
	given.Tell("tool.call", map[string]string{"id": "t1", "title": "ls", "kind": "execute", "status": "pending"})
	given.Tell("message.delta", map[string]string{"text": "Hi there"})
	given.Tell("finished", finished)
	id := uuid.MustParse(string(sent.ID))
	eventually(t, "the turn's record is written", func() bool {
		turn, err := s.store.Turn(context.Background(), id)
		return err == nil && turn.EndedAt != nil
	})
	eventstest.WaitEmpty(t, s.log, id)
	read := task(t, remote, sent.ID)
	record, _ := read.Metadata[activity].(map[string]any)
	items, _ := record["items"].([]any)
	if read.Status.State != a2a.TaskStateCompleted || said(read) != "Hi there" || len(items) != 2 {
		t.Errorf("the task after the event log forgot the turn = %+v, says %q, with items %v", read.Status, said(read), items)
	}
	if history := read.History; len(history) != 2 || history[0].Parts[0].Text() != "hello" || history[1].Parts[0].Text() != "Hi there" {
		t.Errorf("the task's history after the event log forgot the turn = %+v", history)
	}
	listed, err := remote.ListTasks(context.Background(), &a2a.ListTasksRequest{ContextID: sent.ContextID, IncludeArtifacts: true})
	if err != nil || len(listed.Tasks) != 1 || said(listed.Tasks[0]) != "Hi there" {
		t.Errorf("the listed tasks = %+v, %v", listed, err)
	}
}

// A stream tells the task, its status as it changes and what the agent says
// as chunks of the response. A caller of the activity extension also gets
// every event of the turn.
func TestStreamingATurn(t *testing.T) {
	t.Parallel()
	for _, binding := range bindings {
		for _, told := range []bool{false, true} {
			name := string(binding)
			if told {
				name += " with activity"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				s := install(t).supervisor()
				var extensions []string
				if told {
					extensions = append(extensions, activity)
				}
				remote := s.remote(s.agent(), binding, extensions...)
				stream := receiving(t, remote.SendStreamingMessage(context.Background(), &a2a.SendMessageRequest{Message: saying("", "hello")}))
				first := expect[*a2a.Task](stream)
				// The turn may have left the queue by the time that the stream
				// reads it.
				if state := first.Status.State; state != a2a.TaskStateSubmitted && state != a2a.TaskStateWorking ||
					len(first.History) != 1 || first.History[0].Parts[0].Text() != "hello" {
					t.Errorf("first task = %+v, want one that has not ended, with its message", first)
				}
				given := s.service.TurnWith(t, string(first.ID))
				given.Tell("started", started)
				given.Tell("thought.delta", map[string]string{"text": "Let me see."})
				given.Tell("tool.call", map[string]string{"id": "t1", "title": "ls", "kind": "execute", "status": "pending"})
				given.Tell("message.delta", map[string]string{"text": "Done"})
				given.Tell("finished", finished)

				var kinds []string
				var metadata []string
				for {
					event := stream.next()
					switch event := event.(type) {
					case *a2a.TaskStatusUpdateEvent:
						kinds = append(kinds, "status "+string(event.Status.State))
						metadata = append(metadata, toldIn(t, event.Metadata))
					case *a2a.TaskArtifactUpdateEvent:
						kinds = append(kinds, "chunk "+event.Artifact.Parts[0].Text())
						metadata = append(metadata, toldIn(t, event.Metadata))
					default:
						t.Fatalf("the stream sent %T", event)
					}
					if strings.HasSuffix(kinds[len(kinds)-1], string(a2a.TaskStateCompleted)) {
						break
					}
				}
				stream.ended()
				want := []string{"status TASK_STATE_WORKING", "chunk Done", "status TASK_STATE_COMPLETED"}
				wantMetadata := []string{"", "", ""}
				if told {
					working := "status TASK_STATE_WORKING"
					want = []string{working, working, working, "chunk Done", "status TASK_STATE_COMPLETED"}
					wantMetadata = []string{"turn.started", "thought.delta", "tool.call", "message.delta", "turn.completed"}
				}
				if !slices.Equal(kinds, want) || !slices.Equal(metadata, wantMetadata) {
					t.Errorf("stream = %q with events %q, want %q with %q", kinds, metadata, want, wantMetadata)
				}
			})
		}
	}
}

// toldIn returns the type of the turn's event that the metadata of a stream's
// event tells for the activity extension, or "" if it tells none.
func toldIn(t *testing.T, metadata map[string]any) string {
	t.Helper()
	told, _ := metadata[activity].(map[string]any)
	eventType, _ := told["type"].(string)
	return eventType
}

// A client that subscribes to a task again gets the task as it is, with what
// the agent has said, and then what follows.
func TestSubscribingToATask(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	remote := s.remote(s.agent(), a2a.TransportProtocolHTTPJSON)
	sent := tell(t, remote, saying("", "hello"))
	given := s.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)
	given.Tell("message.delta", map[string]string{"text": "One"})
	eventually(t, "the agent says something", func() bool { return said(task(t, remote, sent.ID)) == "One" })

	stream := receiving(t, remote.SubscribeToTask(context.Background(), &a2a.SubscribeToTaskRequest{ID: sent.ID}))
	if first := expect[*a2a.Task](stream); first.Status.State != a2a.TaskStateWorking || said(first) != "One" {
		t.Errorf("first task = %+v, says %q", first, said(first))
	}
	given.Tell("message.delta", map[string]string{"text": "Two", "message_id": "m2"})
	if chunk := expect[*a2a.TaskArtifactUpdateEvent](stream); !chunk.Append || chunk.Artifact.Parts[0].Text() != "\n\nTwo" {
		t.Errorf("chunk = %+v", chunk)
	}
	given.Tell("finished", finished)
	if last := expect[*a2a.TaskStatusUpdateEvent](stream); last.Status.State != a2a.TaskStateCompleted {
		t.Errorf("last status = %+v", last.Status)
	}
	stream.ended()

	for _, err := range remote.SubscribeToTask(context.Background(), &a2a.SubscribeToTaskRequest{ID: sent.ID}) {
		if codeOf(err) != "turn_ended" {
			t.Errorf("subscribe to an ended task: %v", err)
		}
		break
	}
}

// What the agent says that is not text, such as a picture, reaches the
// stream, the response and the history as parts of their own.
func TestWhatTheAgentSaysBesidesText(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	remote := s.remote(s.agent(), a2a.TransportProtocolHTTPJSON)
	sent := tell(t, remote, saying("", "hello"))
	given := s.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)
	given.Tell("message.delta", map[string]string{"text": "Here:"})
	eventually(t, "the agent says something", func() bool { return said(task(t, remote, sent.ID)) == "Here:" })

	stream := receiving(t, remote.SubscribeToTask(context.Background(), &a2a.SubscribeToTaskRequest{ID: sent.ID}))
	expect[*a2a.Task](stream)
	picture := map[string]string{"type": "image", "data": base64.StdEncoding.EncodeToString([]byte("png")), "mimeType": "image/png"}
	link := map[string]string{"type": "resource_link", "uri": "file:///home/workspace/a.csv", "name": "a.csv"}
	given.Tell("message.delta", map[string]any{"content": picture})
	given.Tell("message.delta", map[string]any{"content": link})
	// isPicture and isLink tell the parts of the picture and of the link.
	isPicture := func(part *a2a.Part) bool {
		return bytes.Equal(part.Raw(), []byte("png")) && part.MediaType == "image/png"
	}
	isLink := func(part *a2a.Part) bool {
		return part.URL() == "file:///home/workspace/a.csv" && part.Filename == "a.csv"
	}
	for _, is := range []func(*a2a.Part) bool{isPicture, isLink} {
		if chunk := expect[*a2a.TaskArtifactUpdateEvent](stream); !chunk.Append || !is(chunk.Artifact.Parts[0]) {
			t.Errorf("chunk = %+v", chunk.Artifact.Parts[0])
		}
	}
	given.Tell("finished", finished)
	expect[*a2a.TaskStatusUpdateEvent](stream)
	stream.ended()

	done := task(t, remote, sent.ID)
	if parts := done.Artifacts[0].Parts; len(parts) != 3 || parts[0].Text() != "Here:" || !isPicture(parts[1]) || !isLink(parts[2]) {
		t.Errorf("response = %+v", parts)
	}
	if history := done.History; len(history) != 3 || len(history[2].Parts) != 2 ||
		!isPicture(history[2].Parts[0]) || !isLink(history[2].Parts[1]) {
		t.Errorf("history = %+v", history)
	}
}

func TestCancellingATask(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	remote := s.remote(s.agent(), a2a.TransportProtocolJSONRPC)
	sent := tell(t, remote, saying("", "hello"))
	given := s.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)

	cancelled := make(chan *a2a.Task, 1)
	failed := make(chan error, 1)
	go func() {
		task, err := remote.CancelTask(context.Background(), &a2a.CancelTaskRequest{ID: sent.ID})
		if err != nil {
			failed <- err
			return
		}
		cancelled <- task
	}()
	// The task is cancelled once the harness has stopped.
	given.Stopped(t)
	given.Tell("finished", map[string]string{"stop_reason": "cancelled"})
	select {
	case task := <-cancelled:
		if task.Status.State != a2a.TaskStateCanceled {
			t.Errorf("cancelled task = %+v", task)
		}
	case err := <-failed:
		t.Fatalf("cancel: %v", err)
	}

	// A task that ended otherwise is not cancelled.
	next := tell(t, remote, saying(sent.ContextID, "again"))
	again := s.service.TurnWith(t, string(next.ID))
	again.Tell("started", started)
	again.Tell("finished", finished)
	eventually(t, "the task completes", func() bool { return task(t, remote, next.ID).Status.State == a2a.TaskStateCompleted })
	if _, err := remote.CancelTask(context.Background(), &a2a.CancelTaskRequest{ID: next.ID}); !errors.Is(err, a2a.ErrTaskNotCancelable) {
		t.Errorf("cancel a completed task: %v", err)
	}
}

func TestListingTasks(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent := s.agent()
	remote := s.remote(agent, a2a.TransportProtocolHTTPJSON)
	var ids []a2a.TaskID
	contextID := ""
	for _, text := range []string{"one", "two", "three"} {
		sent := tell(t, remote, saying(contextID, text))
		contextID = sent.ContextID
		given := s.service.TurnWith(t, string(sent.ID))
		given.Tell("started", started)
		given.Tell("message.delta", map[string]string{"text": "re: " + text})
		given.Tell("finished", finished)
		eventually(t, "the task completes", func() bool { return task(t, remote, sent.ID).Status.State == a2a.TaskStateCompleted })
		ids = append(ids, sent.ID)
	}

	page, err := remote.ListTasks(context.Background(), &a2a.ListTasksRequest{ContextID: contextID, PageSize: 2, IncludeArtifacts: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Tasks) != 2 || page.Tasks[0].ID != ids[2] || page.Tasks[1].ID != ids[1] || page.TotalSize != 3 ||
		page.NextPageToken == "" || said(page.Tasks[0]) != "re: three" {
		t.Fatalf("first page = %+v", page)
	}
	if history := page.Tasks[0].History; len(history) != 2 || history[0].Parts[0].Text() != "three" || history[1].Parts[0].Text() != "re: three" {
		t.Errorf("the history of the newest task = %+v, want its message and the answer", history)
	}
	none := 0
	rest, err := remote.ListTasks(context.Background(), &a2a.ListTasksRequest{ContextID: contextID, PageSize: 2, PageToken: page.NextPageToken, HistoryLength: &none})
	if err != nil {
		t.Fatal(err)
	}
	if len(rest.Tasks) != 1 || rest.Tasks[0].ID != ids[0] || rest.NextPageToken != "" || len(rest.Tasks[0].Artifacts) != 0 || len(rest.Tasks[0].History) != 0 {
		t.Errorf("second page, without artifacts and history = %+v", rest)
	}

	// The tasks of another agent's context are not listed.
	other := s.remote(s.agent(), a2a.TransportProtocolHTTPJSON)
	if listed, err := other.ListTasks(context.Background(), &a2a.ListTasksRequest{ContextID: contextID}); err != nil || len(listed.Tasks) != 0 {
		t.Errorf("tasks of another agent's context = %+v, %v", listed, err)
	}
	if _, err := other.GetTask(context.Background(), &a2a.GetTaskRequest{ID: ids[0]}); !errors.Is(err, a2a.ErrTaskNotFound) {
		t.Errorf("get the task of another agent: %v", err)
	}
}

// The older task finishes after the queued task has been cancelled.
func TestListingTasksAfterAQueuedMessage(t *testing.T) {
	t.Parallel()
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			s := install(t).supervisor()
			remote := s.remote(s.agent(), binding)
			first := tell(t, remote, saying("", "one"))
			given := s.service.TurnWith(t, string(first.ID))
			given.Tell("started", started)
			second := tell(t, remote, saying(first.ContextID, "two"))
			if _, err := remote.CancelTask(t.Context(), &a2a.CancelTaskRequest{ID: second.ID}); err != nil {
				t.Fatal(err)
			}
			storetest.Age(t, s.database, time.Second, uuid.MustParse(string(first.ID)), uuid.MustParse(string(second.ID)))
			request := &a2a.ListTasksRequest{ContextID: first.ContextID, PageSize: 1}
			page, err := remote.ListTasks(t.Context(), request)
			if err != nil || len(page.Tasks) != 1 || page.Tasks[0].ID != second.ID || page.NextPageToken == "" {
				t.Fatalf("before the first task finishes: %+v, %v", page, err)
			}
			after := page.Tasks[0].Status.Timestamp
			request.PageToken = page.NextPageToken
			given.Tell("finished", finished)
			eventually(t, "the first task finishes", func() bool {
				return task(t, remote, first.ID).Status.State == a2a.TaskStateCompleted
			})
			// The first task has moved ahead of the cursor.
			if rest, err := remote.ListTasks(t.Context(), request); err != nil || len(rest.Tasks) != 0 || rest.TotalSize != 2 || rest.NextPageToken != "" {
				t.Fatalf("after the first task finishes: %+v, %v", rest, err)
			}
			for _, stamp := range []*time.Time{nil, after} {
				list, err := remote.ListTasks(t.Context(), &a2a.ListTasksRequest{ContextID: first.ContextID, StatusTimestampAfter: stamp})
				if err != nil {
					t.Fatal(err)
				}
				if list.TotalSize != 2 || len(list.Tasks) != 2 || list.Tasks[0].ID != first.ID || list.Tasks[1].ID != second.ID || list.NextPageToken != "" ||
					!list.Tasks[0].Status.Timestamp.After(*after) || !list.Tasks[1].Status.Timestamp.Equal(*after) {
					t.Errorf("since %v: got %+v, want the later completion before the cancellation", stamp, list)
				}
			}
		})
	}
}

func TestTaskCursorAcrossContexts(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent := s.agent()
	first, last := uuid.UUID{15: 2}, uuid.UUID{15: 1}
	storetest.Exec(t, s.database, "insert into sessions (id, agent_id) values ($1, $3), ($2, $3)", first, last, uuid.MustParse(agent))
	// The timestamps tie at the precision clients see. The smaller
	// context ID has the later underlying timestamp.
	storetest.Exec(t, s.database, `
		insert into turns (id, session_id, seq, state, ended_at) values
		(gen_random_uuid(), $1, 1, 'completed', date_trunc('milliseconds', now())),
		(gen_random_uuid(), $2, 1, 'completed', date_trunc('milliseconds', now()) + interval '500 microseconds')`, first, last)
	rest := s.remote(agent, a2a.TransportProtocolHTTPJSON)
	page, err := rest.ListTasks(t.Context(), &a2a.ListTasksRequest{PageSize: 1})
	if err != nil || page.TotalSize != 2 || len(page.Tasks) != 1 || page.Tasks[0].ContextID != first.String() || page.NextPageToken == "" {
		t.Fatalf("first page: %+v, %v", page, err)
	}
	rpc := s.remote(agent, a2a.TransportProtocolJSONRPC)
	for _, req := range []*a2a.ListTasksRequest{
		{PageToken: "2"},
		{PageToken: page.NextPageToken, ContextID: last.String()},
	} {
		if _, err := rpc.ListTasks(t.Context(), req); !errors.Is(err, a2a.ErrInvalidParams) {
			t.Errorf("invalid token for %+v: %v", req, err)
		}
	}
	storetest.Exec(t, s.database, "delete from turns where session_id = $1", first)
	next, err := rpc.ListTasks(t.Context(), &a2a.ListTasksRequest{PageToken: page.NextPageToken})
	if err != nil || next.TotalSize != 1 || len(next.Tasks) != 1 || next.Tasks[0].ContextID != last.String() || next.NextPageToken != "" {
		t.Fatalf("after deletion: %+v, %v", next, err)
	}
}

func TestListingTasksByStatusAcrossPages(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent := s.agent()
	remote := s.remote(agent, a2a.TransportProtocolHTTPJSON)
	session, first, last := uuid.New(), uuid.New(), uuid.New()
	after := time.Now().UTC().Truncate(time.Millisecond).Add(-time.Hour)
	storetest.Exec(t, s.database, "insert into sessions (id, agent_id) values ($1, $2)", session, uuid.MustParse(agent))
	// The cancellations at both ends have the same status time. In
	// between, one task was cancelled within the cutoff millisecond
	// and a full batch expired after it.
	storetest.Exec(t, s.database, `
		insert into turns (id, session_id, seq, state, created_at, ended_at, status_changed_at)
		select case n when 1 then $2::uuid when 103 then $3::uuid else gen_random_uuid() end,
		       $1, n, case when n in (1, 2, 103) then 'cancelled' else 'expired' end,
		       $4::timestamptz - interval '1 second',
		       $4::timestamptz + case when n = 2 then interval '500 microseconds' else interval '1 millisecond' end,
		       $4::timestamptz + case when n = 2 then interval '0' else interval '1 millisecond' end
		from generate_series(1, 103) n`, session, first, last, after)

	cutoff := after.Add(time.Millisecond)
	request := &a2a.ListTasksRequest{ContextID: session.String(), Status: a2a.TaskStateCanceled, StatusTimestampAfter: &cutoff, PageSize: 1}
	for _, want := range []uuid.UUID{last, first} {
		page, err := remote.ListTasks(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		if page.TotalSize != 2 || len(page.Tasks) != 1 || string(page.Tasks[0].ID) != want.String() ||
			(page.NextPageToken == "") != (want == first) {
			t.Fatalf("page at %q = %+v, want task %s of 2", request.PageToken, page, want)
		}
		request.PageToken = page.NextPageToken
	}
	request.StatusTimestampAfter = nil
	if page, err := remote.ListTasks(t.Context(), request); err != nil || page.TotalSize != 3 {
		t.Errorf("all cancelled tasks = %+v, %v, want 3", page, err)
	}

	request.Status = a2a.TaskStateRejected
	for _, size := range []int{0, 1, 100} {
		request.HistoryLength = new(int)
		request.IncludeArtifacts = size == 100
		request.PageSize = size
		seen := map[a2a.TaskID]bool{}
		for {
			page, err := remote.ListTasks(t.Context(), request)
			if err != nil || page.TotalSize != 100 || len(page.Tasks) == 0 || request.IncludeArtifacts && len(page.Tasks) > 32 {
				t.Fatalf("rejected page at %q = %+v, %v", request.PageToken, page, err)
			}
			for _, task := range page.Tasks {
				if seen[task.ID] || task.Status.State != request.Status {
					t.Fatalf("unexpected task %s at %q", task.ID, request.PageToken)
				}
				seen[task.ID] = true
			}
			request.PageToken = page.NextPageToken
			if request.PageToken == "" {
				break
			}
		}
		if len(seen) != 100 {
			t.Errorf("page size %d returned %d tasks", size, len(seen))
		}
	}
}

func TestListingTasksActivityNames(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent := s.agent()
	remote := s.remote(agent, a2a.TransportProtocolHTTPJSON, activity)
	session := uuid.New()
	storetest.Exec(t, s.database, "insert into sessions (id, agent_id) values ($1, $2)", session, uuid.MustParse(agent))
	storetest.Exec(t, s.database, `insert into people (issuer, subject, name) values ('a','1','Ann'), ('b','1','Ben')`)
	storetest.Exec(t, s.database, `
		insert into turns (id, session_id, seq, state, ended_at, sender_issuer, sender_subject, cancelled_by_issuer, cancelled_by_subject)
		values (gen_random_uuid(), $1, 1, 'cancelled', now(), 'a', '1', 'b', '1'),
		       (gen_random_uuid(), $1, 2, 'cancelled', now(), 'b', '1', 'a', '1'),
		       (gen_random_uuid(), $1, 3, 'completed', now(), 'c', '1', null, null)`, session)
	request := &a2a.ListTasksRequest{ContextID: session.String(), HistoryLength: new(int)}
	check := func(name string) {
		t.Helper()
		page, err := remote.ListTasks(t.Context(), request)
		if err != nil || len(page.Tasks) != 3 {
			t.Fatal(page, err)
		}
		for i, want := range []struct{ sender, canceller string }{{"", ""}, {"Ben", name}, {name, "Ben"}} {
			record, _ := page.Tasks[i].Metadata[activity].(map[string]any)
			sender, _ := record["sender"].(map[string]any)
			by, _ := record["cancelled_by"].(map[string]any)
			if sender["subject"] != "1" || i == 0 && (sender["name"] != nil || by != nil) ||
				i > 0 && (sender["name"] != want.sender || by["name"] != want.canceller) {
				t.Fatalf("task %d: sender %v, canceller %v, want %+v", i, sender, by, want)
			}
		}
	}
	check("Ann")
	storetest.Exec(t, s.database, "update people set name = 'Anne' where issuer = 'a' and subject = '1'")
	check("Anne")
}

func TestListingTasksFailureDetails(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent := s.agent()
	remote := s.remote(agent, a2a.TransportProtocolHTTPJSON)
	sent := tell(t, remote, saying("", "hello"))
	given := s.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)
	given.Tell("failed", map[string]any{"reason": "harness_error", "message": "bad input", "data": map[string]string{"info": "detail"}})
	eventually(t, "the task fails", func() bool { return task(t, remote, sent.ID).Status.State == a2a.TaskStateFailed })

	req := &a2a.ListTasksRequest{ContextID: sent.ContextID, Status: a2a.TaskStateFailed, HistoryLength: new(int)}
	for _, extended := range []bool{false, true} {
		if extended {
			remote = s.remote(agent, a2a.TransportProtocolHTTPJSON, activity)
		}
		page, err := remote.ListTasks(t.Context(), req)
		if err != nil || page.TotalSize != 1 || len(page.Tasks) != 1 {
			t.Fatal(page, err)
		}
		task := page.Tasks[0]
		if task.ID != sent.ID || task.Status.Message == nil || !strings.Contains(task.Status.Message.Parts[0].Text(), "bad input") ||
			len(task.History) != 0 || len(task.Artifacts) != 0 {
			t.Fatalf("listed failure = %+v", task)
		}
		record, _ := task.Metadata[activity].(map[string]any)
		failure, _ := record["failure"].(map[string]any)
		data, _ := failure["data"].(map[string]any)
		if extended && data["info"] != "detail" || !extended && record != nil {
			t.Fatalf("activity %t: %+v", extended, task.Metadata)
		}
	}
}

func TestListingTasksAfterAnInputRequest(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	remote := s.remote(s.agent(), a2a.TransportProtocolHTTPJSON)
	first := tell(t, remote, saying("", "one"))
	given := s.service.TurnWith(t, string(first.ID))
	given.Tell("started", started)
	second := tell(t, remote, saying(first.ContextID, "two"))
	storetest.Age(t, s.database, time.Second, uuid.MustParse(string(first.ID)), uuid.MustParse(string(second.ID)))
	after := task(t, remote, second.ID).Status.Timestamp
	given.Tell("approval.requested", asks)
	eventually(t, "the first task waits for input", func() bool {
		status := task(t, remote, first.ID).Status
		return status.State == a2a.TaskStateInputRequired && status.Timestamp.After(*after)
	})

	request := &a2a.ListTasksRequest{ContextID: first.ContextID, StatusTimestampAfter: after, Status: a2a.TaskStateInputRequired}
	list, err := remote.ListTasks(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if list.TotalSize != 1 || len(list.Tasks) != 1 || list.Tasks[0].ID != first.ID ||
		list.Tasks[0].Status.State != request.Status || list.Tasks[0].Status.Message == nil {
		t.Fatalf("tasks requiring input = %+v, want the first task and its request", list)
	}
	request.StatusTimestampAfter = list.Tasks[0].Status.Timestamp
	if list, err := remote.ListTasks(t.Context(), request); err != nil || list.TotalSize != 1 || len(list.Tasks) != 1 || list.Tasks[0].ID != first.ID {
		t.Errorf("missing task at the request timestamp: %+v, %v", list, err)
	}
}

func TestListingTasksAfterAnswer(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"approval", "surface"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			s := install(t).supervisor()
			agent := s.agent(`"a2ui":true`)
			remote := s.remote(agent, a2a.TransportProtocolHTTPJSON)
			first := tell(t, remote, showing("", "draft"))
			given := s.service.TurnWith(t, string(first.ID))
			given.Tell("started", started)
			id := uuid.MustParse(string(first.ID))
			eventually(t, "the runner started", func() bool {
				turn, err := s.store.Turn(t.Context(), id)
				return err == nil && turn.StartedAt != nil
			})
			// Put two queued tasks between the start and the question.
			storetest.Age(t, s.database, 2*time.Second, id)
			second := tell(t, remote, saying(first.ContextID, "two"))
			third := tell(t, remote, saying(first.ContextID, "three"))
			storetest.Age(t, s.database, time.Second, uuid.MustParse(string(second.ID)), uuid.MustParse(string(third.ID)))
			var answer *a2a.Message
			if kind == "surface" {
				given.Tell("surface.update", map[string]any{"id": "mail", "message": created})
				given.Tell("surface.waiting", map[string]string{"id": "mail", "request": "1"})
				answer = a2a.NewMessageForTask(a2a.MessageRoleUser, first, a2a.NewTextPart("send"))
			} else {
				given.Tell("approval.requested", asks)
				answer = answering(t, first, "1", "once")
			}
			eventually(t, "the first task needs input", func() bool {
				return task(t, remote, first.ID).Status.State == a2a.TaskStateInputRequired
			})
			storetest.Age(t, s.database, 250*time.Millisecond, id)
			req := &a2a.ListTasksRequest{ContextID: first.ContextID, PageSize: 2}
			page, err := remote.ListTasks(t.Context(), req)
			if err != nil || len(page.Tasks) != 2 || page.Tasks[0].ID != first.ID || page.Tasks[1].ID != third.ID || page.NextPageToken == "" {
				t.Fatalf("first page: %+v, %v", page, err)
			}
			since := page.Tasks[0].Status.Timestamp
			resumed := tell(t, remote, answer)
			if resumed.Status.State != a2a.TaskStateWorking || !resumed.Status.Timestamp.After(*since) {
				t.Errorf("waiting at %v, resumed as %v at %v", since, resumed.Status.State, resumed.Status.Timestamp)
			}
			req.PageToken = page.NextPageToken
			cutoff := since.Add(time.Millisecond)
			for _, binding := range bindings {
				client := s.remote(agent, binding)
				current := task(t, client, first.ID)
				if !current.Status.Timestamp.Equal(*resumed.Status.Timestamp) {
					t.Errorf("%s: GetTask time %v, want %v", binding, current.Status.Timestamp, resumed.Status.Timestamp)
				}
				list, err := client.ListTasks(t.Context(), &a2a.ListTasksRequest{StatusTimestampAfter: &cutoff, Status: a2a.TaskStateWorking, HistoryLength: new(int)})
				if err != nil || list.TotalSize != 1 || len(list.Tasks) != 1 || list.Tasks[0].ID != first.ID || !list.Tasks[0].Status.Timestamp.Equal(*current.Status.Timestamp) {
					t.Errorf("%s: tasks since the question: %+v, %v", binding, list, err)
				}
				rest, err := client.ListTasks(t.Context(), req)
				if err != nil || rest.TotalSize != 3 || len(rest.Tasks) != 1 || rest.Tasks[0].ID != second.ID || rest.NextPageToken != "" {
					t.Errorf("%s: page after answer: %+v, %v", binding, rest, err)
				}
			}
		})
	}
}

// The Go client writes timestamps to milliseconds. Send the finer
// cutoff on the wire so neither binding can silently round it down.
func TestListTasksWire(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent := s.agent()
	session := uuid.New()
	stamp := time.Date(2026, 1, 1, 0, 0, 0, 123000000, time.UTC)
	storetest.Exec(t, s.database, "insert into sessions (id, agent_id) values ($1, $2)", session, uuid.MustParse(agent))
	storetest.Exec(t, s.database, `
		insert into turns (id, session_id, seq, state, ended_at, status_changed_at)
		values (gen_random_uuid(), $1, 1, 'completed', $2::timestamptz + interval '999 microseconds', $2)`, session, stamp)
	for _, binding := range bindings {
		for _, delta := range []time.Duration{0, time.Nanosecond} {
			after := stamp.Add(delta).Format(time.RFC3339Nano)
			path := s.api + "/a2a/agents/" + agent
			method, body := http.MethodGet, ""
			if binding == a2a.TransportProtocolJSONRPC {
				method = http.MethodPost
				body = `{"jsonrpc":"2.0","id":1,"method":"ListTasks","params":{"historyLength":0,"statusTimestampAfter":"` + after + `"}}`
			} else {
				path += "/tasks?historyLength=0&statusTimestampAfter=" + after
			}
			req, err := http.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("A2A-Version", "1.0")
			req.Header.Set("Content-Type", "application/json")
			resp, err := httpClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			var page map[string]any
			err = json.NewDecoder(resp.Body).Decode(&page)
			resp.Body.Close()
			if err != nil || resp.StatusCode != http.StatusOK {
				t.Fatalf("%s: status %d: %v", binding, resp.StatusCode, err)
			}
			if binding == a2a.TransportProtocolJSONRPC {
				page, _ = page["result"].(map[string]any)
			}
			tasks, ok := page["tasks"].([]any)
			want := 1
			if delta > 0 {
				want = 0
			}
			if !ok || len(tasks) != want || page["totalSize"] != float64(want) || page["pageSize"] != float64(50) || page["nextPageToken"] != "" {
				t.Fatalf("%s at %s: %+v", binding, after, page)
			}
			for _, value := range tasks {
				item := value.(map[string]any)
				_, history := item["history"]
				_, artifacts := item["artifacts"]
				if history || artifacts || item["status"].(map[string]any)["timestamp"] != after {
					t.Fatalf("%s: unexpected task fields: %+v", binding, item)
				}
			}
		}
	}
}

func TestListingTasksAcrossContexts(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent := s.agent()
	remote := s.remote(agent, a2a.TransportProtocolHTTPJSON)
	for range 2 {
		sent := tell(t, remote, saying("", "hello"))
		r := s.service.TurnWith(t, string(sent.ID))
		r.Tell("started", started)
		r.Tell("message.delta", map[string]string{"text": sent.ContextID})
		r.Tell("approval.requested", asks)
		eventually(t, "the task waits for input", func() bool {
			return task(t, remote, sent.ID).Status.State == a2a.TaskStateInputRequired
		})
	}
	other := s.remote(s.agent(), a2a.TransportProtocolHTTPJSON)
	tell(t, other, saying("", "another agent"))
	for _, binding := range bindings {
		client := s.remote(agent, binding)
		for _, history := range []*int{nil, new(int)} {
			page, err := client.ListTasks(t.Context(), &a2a.ListTasksRequest{HistoryLength: history})
			if err != nil || page.TotalSize != 2 || len(page.Tasks) != 2 || page.Tasks[0].ContextID == page.Tasks[1].ContextID {
				t.Fatalf("%s: tasks across contexts: %+v, %v", binding, page, err)
			}
			for _, item := range page.Tasks {
				if item.Status.State != a2a.TaskStateInputRequired || item.Status.Message == nil {
					t.Fatalf("missing question for %s: %+v", item.ID, item.Status)
				}
				if history == nil && (len(item.History) < 2 || item.History[1].Parts[0].Text() != item.ContextID) {
					t.Fatalf("wrong history for %s: %+v", item.ID, item.History)
				}
			}
		}
	}
}

// Messages that an agent does not take are refused with the protocol's
// errors.
func TestRefusedMessages(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent := s.agent()
	remote := s.remote(agent, a2a.TransportProtocolJSONRPC)
	send := func(message *a2a.Message) error {
		_, err := remote.SendMessage(context.Background(), &a2a.SendMessageRequest{
			Message: message, Config: &a2a.SendMessageConfig{ReturnImmediately: true},
		})
		return err
	}

	if err := send(saying("", "")); !errors.Is(err, a2a.ErrInvalidParams) {
		t.Errorf("send no content: %v", err)
	}
	other := tell(t, s.remote(s.agent(), a2a.TransportProtocolJSONRPC), saying("", "hello"))
	for _, contextID := range []string{other.ContextID, uuid.NewString(), "not an ID"} {
		if err := send(saying(contextID, "hello")); !errors.Is(err, a2a.ErrInvalidParams) {
			t.Errorf("send to context %s: %v", contextID, err)
		}
	}

	sent := tell(t, remote, saying("", "hello"))
	given := s.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)
	// A message while a task runs waits for it.
	behind := tell(t, remote, saying(sent.ContextID, "and then"))
	if behind.Status.State != a2a.TaskStateSubmitted {
		t.Errorf("the task of a message while another runs = %+v, want submitted", behind.Status)
	}
	given.Tell("finished", finished)
	given = s.service.TurnWith(t, string(behind.ID))
	given.Tell("started", started)
	given.Tell("finished", finished)
	eventually(t, "the task completes", func() bool { return task(t, remote, behind.ID).Status.State == a2a.TaskStateCompleted })
	if status := s.request("DELETE", "/v1/sessions/"+sent.ContextID, "", nil); status != http.StatusOK {
		t.Fatalf("end the session: status %d", status)
	}
	if err := send(saying(sent.ContextID, "hello?")); codeOf(err) != "session_ended" {
		t.Errorf("send to an ended session: %v", err)
	}

	if status := s.request("DELETE", "/v1/agents/"+agent, "", nil); status != http.StatusNoContent {
		t.Fatalf("delete the agent: status %d", status)
	}
	if err := send(saying("", "hello")); codeOf(err) != "agent_deleted" {
		t.Errorf("send to a deleted agent: %v", err)
	}
}

func TestTheCardOfAnAgent(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent := s.agent(`"name": "Reviewer", "description": "Reviews changes", "examples": ["Review this"]`)
	path := "/a2a/agents/" + agent + "/.well-known/agent-card.json"
	var card a2a.AgentCard
	if status := s.request("GET", path, "", &card); status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	address := s.api + "/a2a/agents/" + agent
	if card.Name != "Reviewer" || card.Description != "Reviews changes" || len(card.Skills) != 1 || card.Skills[0].ID != agent ||
		!slices.Equal(card.Skills[0].Examples, []string{"Review this"}) ||
		len(card.SupportedInterfaces) != 2 || card.SupportedInterfaces[0].URL != address || !card.Capabilities.Streaming {
		encoded, _ := json.Marshal(card)
		t.Errorf("card = %s", encoded)
	}

	request, err := http.NewRequest("GET", s.api+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := httpClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	request.Header.Set("If-None-Match", response.Header.Get("ETag"))
	if response, err = httpClient.Do(request); err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNotModified {
		t.Errorf("status of a request with the card's ETag = %d", response.StatusCode)
	}

	s.request("DELETE", "/v1/agents/"+agent, "", nil)
	s.refused(http.StatusNotFound, "GET", path, "")
	s.refused(http.StatusNotFound, "GET", "/a2a/agents/"+uuid.NewString()+"/.well-known/agent-card.json", "")
}

// A request to an agent must be JSON and say so, as under /v1.
func TestAgentRequestsMustBeJSON(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	body := `{"jsonrpc": "2.0", "id": 1, "method": "SendMessage", "params": {"message": {"messageId": "m1", "role": "ROLE_USER",
		"parts": [{"text": "hello"}]}}}`
	request, err := http.NewRequest("POST", s.api+"/a2a/agents/"+s.agent(), strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "text/plain")
	response, err := httpClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("status %d", response.StatusCode)
	}
}

func TestTaskSources(t *testing.T) {
	t.Parallel()
	i := install(t)
	s := i.supervisor()
	agent := s.agent()
	message := saying("", "ask")
	first := tell(t, s.remote(agent, bindings[0]), message)
	runner := i.service.Turn(t)
	runner.Tell("started", started)
	runner.Tell("thought.delta", map[string]string{"text": "thought"})
	prefix := strings.Repeat("가", 256)
	suffix := "😀\n<\x00>&"
	runner.Tell("message.delta", map[string]string{"text": prefix, "message_id": "a"})
	runner.Tell("message.delta", map[string]string{"text": suffix, "message_id": "a"})
	runner.Tell("message.delta", map[string]string{"text": "다음", "message_id": "b"})
	runner.Tell("finished", finished)
	read := s.remote(agent, bindings[0])
	eventually(t, "saved output", func() bool { return task(t, read, first.ID).Status.State == a2a.TaskStateCompleted })
	var page v1.Turns
	if s.request("GET", "/v1/sessions/"+first.ContextID+"/turns", "", &page) != 200 || len(page.Turns) != 1 {
		t.Fatal(page)
	}
	record, err := storetest.ReadRecord(t.Context(), i.store, uuid.MustParse(string(first.ID)))
	if err != nil || len(record.Items) != 3 {
		t.Fatal(err)
	}
	sources := page.Turns[0].Sources
	if len(sources) != 3 {
		t.Fatal(sources)
	}
	for j, body := range []string{"thought", prefix + suffix, "다음"} {
		want := v1.Excerpt{TurnID: string(first.ID), Item: j + 1, Body: v1.Body{At: "/text", ID: []string{"2.said", "3.said", "5.said"}[j], End: int64(len(body))}}
		var item struct{ Text string }
		if sources[j] != want || json.Unmarshal(record.Items[j].Item, &item) != nil || item.Text != body || json.Unmarshal(page.Turns[0].Items[j], &item) != nil || item.Text != body {
			t.Fatal(j, sources[j], item)
		}
	}
	sourceOf := func(value any) v1.Excerpt {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		var ref v1.Excerpt
		if err := json.Unmarshal(data, &ref); err != nil {
			t.Fatal(err)
		}
		return ref
	}
	for _, binding := range bindings {
		plain := task(t, s.remote(agent, binding), first.ID)
		if len(plain.Artifacts) != 1 || len(plain.Artifacts[0].Parts) != 2 || len(plain.History) != 3 || plain.Metadata[activity] != nil {
			t.Fatal(plain)
		}
		for j, part := range plain.Artifacts[0].Parts {
			if sourceOf(part.Metadata["aviarySource"]) != sources[j+1] || sourceOf(plain.History[j+1].Parts[0].Metadata["aviarySource"]) != sources[j+1] {
				t.Fatal(part)
			}
		}
		remote := s.remote(agent, binding, activity)
		for _, n := range []int{0, 1, 3} {
			got, err := remote.GetTask(t.Context(), &a2a.GetTaskRequest{ID: first.ID, HistoryLength: &n})
			if err != nil {
				t.Fatal(err)
			}
			meta := got.Metadata[activity].(map[string]any)
			initial, _ := meta["initial_message_id"].(string)
			if (n == 3 && initial != message.ID) || (n != 3 && initial != "") {
				t.Fatal(meta)
			}
			refs := meta["sources"].([]any)
			if len(refs) != len(sources) {
				t.Fatal(refs)
			}
			for j, ref := range refs {
				if sourceOf(ref) != sources[j] {
					t.Fatal(ref)
				}
			}
		}
	}
}
