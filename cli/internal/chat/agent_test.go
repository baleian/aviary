package chat

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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

func TestAnswerStream(t *testing.T) {
	const question = `data: {"task":{"id":"t","contextId":"s","status":{"state":"TASK_STATE_INPUT_REQUIRED","message":{"role":"ROLE_AGENT","messageId":"q","parts":[{"text":"Proceed?"}]}}}}` + "\n\n"
	const accepted = `data: {"task":{"id":"t","contextId":"s","status":{"state":"TASK_STATE_WORKING"}}}` + "\n\n"
	const keepalive = ": keep-alive\n\n"
	refusal := fmt.Sprintf(`{"error":{"message":"closed request","details":[{"@type":%q,"domain":%q,"reason":"UNSUPPORTED_OPERATION"}]}}`,
		errordetails.ErrorInfoType, a2a.ProtocolDomain)
	busy := func(task string) string {
		return fmt.Sprintf(`{"error":{"message":"busy","details":[{"@type":%q,"domain":%q,"reason":"SERVER_ERROR","metadata":{"code":"task_response_busy","taskId":%q}}]}}`,
			errordetails.ErrorInfoType, a2a.ProtocolDomain, task)
	}
	for _, test := range []struct {
		name   string
		status int
		reply  string
		want   string
	}{
		{"HTTP refusal", 400, refusal, "closed request"},
		{"SSE refusal", 200, keepalive + "data: " + refusal + "\n\n", "closed request"},
		{"forbidden", 403, "", "403 Forbidden"},
		{"snapshot busy", 500, busy("t"), ""},
		{"different task", 500, busy("other"), "busy"},
		{"lost connection", 0, "", ""},
		{"empty stream", 200, keepalive, ""},
		{"lost stream", 200, accepted + "data: " + refusal + "\n\n", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			var sends, gets atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/message:stream":
					if sends.Add(1) == 1 {
						w.Header().Set("Content-Type", "text/event-stream")
						io.WriteString(w, question)
						return
					}
					switch test.status {
					case 0:
						panic(http.ErrAbortHandler)
					case http.StatusOK:
						w.Header().Set("Content-Type", "text/event-stream")
					default:
						w.Header().Set("Content-Type", "application/json")
					}
					w.WriteHeader(test.status)
					io.WriteString(w, test.reply)
				case "/tasks/t":
					gets.Add(1)
					w.Header().Set("Content-Type", "application/json")
					io.WriteString(w, `{"id":"t","contextId":"s","status":{"state":"TASK_STATE_COMPLETED"}}`)
				default:
					t.Errorf("unexpected request: %s", r.URL)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			remote, err := NewAgent(t.Context(), server.URL, server.Client().Transport)
			if err != nil {
				t.Fatal(err)
			}
			defer remote.Destroy()
			c := Conversation{Remote: remote, Out: io.Discard, Notes: io.Discard}
			c.Listen(strings.NewReader("yes\n"))
			err = c.Say(t.Context(), "start")
			if sends.Load() != 2 {
				t.Fatalf("sent %d messages, want one message and one answer", sends.Load())
			}
			if test.want == "" {
				if err != nil || gets.Load() != 1 {
					t.Fatalf("recovery: err = %v, reads = %d", err, gets.Load())
				}
			} else if err == nil || err.Error() != test.want || gets.Load() != 0 {
				t.Fatalf("refusal: err = %v, reads = %d", err, gets.Load())
			} else if test.want == "closed request" && !errors.Is(err, a2a.ErrUnsupportedOperation) {
				t.Fatalf("lost the refusal reason: %v", err)
			}
		})
	}
}

func TestInitialSend(t *testing.T) {
	failure := func(code, id string) string {
		return fmt.Sprintf(`{"error":{"code":500,"message":"busy","details":[{"@type":%q,"domain":%q,"reason":"SERVER_ERROR","metadata":{"code":%q,"taskId":%q}}]}}`, errordetails.ErrorInfoType, a2a.ProtocolDomain, code, id)
	}
	for _, tt := range []struct {
		name   string
		status int
		body   string
		want   string
		read   bool
	}{
		{"busy", 500, failure("task_response_busy", "t"), "", true},
		{"busy after keepalive", 200, ": keepalive\n\ndata: " + failure("task_response_busy", "t") + "\n\n", "", true},
		{"queue full", 500, failure("queue_full", "other"), "busy", false},
		{"limited", 429, "", "429 Too Many Requests", false},
		{"no task", 500, failure("task_response_busy", ""), "check", false},
		{"empty", 200, ": keepalive\n\n", "check", false},
		{"disconnected", 0, "", "check", false},
		{"read failed", 500, failure("task_response_busy", "t"), "task t", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var sends, gets, subscriptions atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/message:stream":
					sends.Add(1)
					if tt.status == 0 {
						panic(http.ErrAbortHandler)
					}
					if tt.status == 200 {
						w.Header().Set("Content-Type", "text/event-stream")
					}
					w.WriteHeader(tt.status)
					io.WriteString(w, tt.body)
				case "/tasks/t":
					gets.Add(1)
					if tt.want != "" {
						w.WriteHeader(500)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					io.WriteString(w, `{"id":"t","contextId":"s","status":{"state":"TASK_STATE_WORKING"}}`)
				case "/tasks/t:subscribe":
					subscriptions.Add(1)
					w.Header().Set("Content-Type", "text/event-stream")
					io.WriteString(w, `data: {"task":{"id":"t","contextId":"s","status":{"state":"TASK_STATE_COMPLETED"}}}`+"\n\n")
				default:
					t.Errorf("unexpected %s", r.URL)
				}
			}))
			defer server.Close()
			remote, err := NewAgent(t.Context(), server.URL, server.Client().Transport)
			if err != nil {
				t.Fatal(err)
			}
			defer remote.Destroy()
			c := Conversation{Remote: remote, Out: io.Discard, Notes: io.Discard}
			err = c.Say(t.Context(), "hello")
			if sends.Load() != 1 || gets.Load() > 1 || (gets.Load() == 1) != tt.read {
				t.Fatal(sends.Load(), gets.Load(), err)
			}
			if tt.want == "" {
				if err != nil || subscriptions.Load() != 1 || c.Session != "s" {
					t.Fatal(err, subscriptions.Load(), c.Session)
				}
			} else if err == nil || !strings.Contains(err.Error(), tt.want) || subscriptions.Load() != 0 || tt.want == "busy" && err.Error() != tt.want {
				t.Fatal(err)
			}
		})
	}
}
