package chat

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/errordetails"
)

func TestLargeTaskStream(t *testing.T) {
	text := strings.Repeat("x", 4<<20)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(a2a.SvcParamExtensions) != Activity || r.Header.Get(a2a.SvcParamVersion) != string(a2a.Version) {
			t.Errorf("missing service parameters: %v", r.Header)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, ": keep-alive\r\n\r\nid: first\r\n")
		fmt.Fprintf(w, "data: "+`{"task":{"id":"turn","contextId":"session","status":{"state":"TASK_STATE_WORKING"},"history":[{"role":"ROLE_AGENT","messageId":"m","parts":[{"text":%q}]}],"artifacts":[{"artifactId":"response","parts":[{"text":%q}]}],"metadata":{%q:{"items":[{"type":"message","text":%q}]}}}}`+"\n\n", text, text, Activity, text)
		fmt.Fprint(w, "data: {\"statusUpdate\":\n"+"data: {\"taskId\":\"turn\",\"status\":{\"state\":\"TASK_STATE_COMPLETED\"}}}\n\n")
	}))
	defer server.Close()
	ctx := t.Context()
	remote, err := NewAgent(ctx, server.URL, server.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Destroy()
	for _, send := range []bool{false, true} {
		stream := remote.SubscribeToTask(ctx, &a2a.SubscribeToTaskRequest{ID: "turn"})
		if send {
			stream = remote.SendStreamingMessage(ctx, &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("hi"))})
		}
		var seen int
		for event, err := range stream {
			if err != nil {
				t.Fatal(err)
			}
			switch e := event.(type) {
			case *a2a.Task:
				if seen != 0 || e.History[0].Parts[0].Text() != text || e.Artifacts[0].Parts[0].Text() != text || e.Metadata[Activity].(map[string]any)["items"].([]any)[0].(map[string]any)["text"] != text {
					t.Fatal("incomplete snapshot")
				}
			case *a2a.TaskStatusUpdateEvent:
				if seen != 1 || e.Status.State != a2a.TaskStateCompleted {
					t.Fatal("lost final status")
				}
			default:
				t.Fatalf("unexpected event %T", event)
			}
			seen++
		}
		if seen != 2 {
			t.Fatal(seen)
		}
	}
}

func TestTaskEventBudget(t *testing.T) {
	const limit = 100
	for _, frame := range []string{
		"data: " + strings.Repeat("x", limit+1),
		"data: " + strings.Repeat("x", limit/2) + "\ndata: " + strings.Repeat("y", limit/2),
	} {
		r := bufio.NewReaderSize(strings.NewReader(frame+"\n\n"), 16)
		if _, err := readTaskEvent(r, limit); err == nil || !strings.Contains(err.Error(), "exceeds") {
			t.Fatal(err)
		}
	}

	// Each event gets a fresh budget even on the same connection.
	data := `{"task":{"id":"a","status":{"state":"TASK_STATE_WORKING"}}}`
	r := bufio.NewReaderSize(strings.NewReader(strings.Repeat("data:"+data+"\r\n\r\n", 2)), 16)
	for range 2 {
		if _, err := readTaskEvent(r, len(data)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := readTaskEvent(r, len(data)); err != io.EOF {
		t.Fatal(err)
	}
}

func TestTaskStreamRefusal(t *testing.T) {
	for _, opened := range []bool{false, true} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if opened {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, ": keep-alive\n\ndata: ")
			} else {
				w.WriteHeader(http.StatusBadRequest)
			}
			fmt.Fprintf(w, `{"error":{"message":"refused","details":[{"@type":%q,"domain":%q,"reason":"SERVER_ERROR","metadata":{"taskId":"a"}}]}}`+"\n\n",
				errordetails.ErrorInfoType, a2a.ProtocolDomain)
		}))
		defer server.Close()
		c := Agent{address: server.URL, http: server.Client()}
		n := 0
		for event, err := range c.SubscribeToTask(t.Context(), &a2a.SubscribeToTaskRequest{ID: "a"}) {
			n++
			refusal, ok := errors.AsType[*a2a.Error](err)
			if event != nil || !ok || !errors.Is(err, a2a.ErrServerError) || err.Error() != "refused" ||
				refusal.ErrorInfo().Value["metadata"].(map[string]any)["taskId"] != "a" {
				t.Fatal(event, err)
			}
		}
		if n != 1 {
			t.Fatal(n)
		}
	}
}
