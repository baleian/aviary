package sandbox

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestRunnerControlHTTP(t *testing.T) {
	cases := examples(t)
	first, next := executions()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(calls.Add(1)) - 1
		if i >= len(cases.Commands) || r.Method != "POST" || r.RequestURI != "/control" || r.Header.Get("ate-target-actor") != "space/sandbox" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected request %d", i)
			w.WriteHeader(400)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var want bytes.Buffer
		if json.Compact(&want, cases.Commands[i]) != nil || !bytes.Equal(want.Bytes(), body) {
			t.Errorf("command %d differs from shared example", i)
		}
		w.Header().Set("Content-Type", "application/json")
		switch i {
		case 0:
			w.Write(cases.Statuses[0])
		case 1, 2:
			json.NewEncoder(w).Encode(map[string]any{"execution": first, "state": Active, "after": 0, "digest": strings.Repeat("0", 64), "through": 0, "generation": Generation{}, "stalled_milliseconds": 0, "waiting": []string{}})
		case 3:
			w.Write(cases.Statuses[1])
		case 4:
			if r.Header.Get("Accept") != "text/event-stream" || r.Header.Get("Last-Event-ID") != "" {
				t.Error("invalid replay headers")
			}
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			fmt.Fprint(w, ": ping\n\nid: 13\nevent: message.delta\ndata: {}\n\n")
		case 5, 6, 8, 9:
			w.WriteHeader(204)
		case 7:
			w.Write(cases.Statuses[2])
		}
	}))
	defer server.Close()
	r := RunnerAt(server.URL)
	r.target = "space/sandbox"
	input := Turn{Prompt: said("hello"), Instructions: "be brief", Surfaces: true}
	if s, err := r.Prepare(ctx, first.Owner, input); err != nil || s.Execution != first {
		t.Fatalf("prepare: %v", err)
	}
	if s, err := r.Activate(ctx, first); err != nil || s.State != Active {
		t.Fatalf("activate: %v", err)
	}
	if s, err := r.Inspect(ctx, first); err != nil || s.Through != 0 {
		t.Fatalf("inspect: %v", err)
	}
	if s, err := r.Adopt(ctx, next); err != nil || s.Through != 21 {
		t.Fatalf("adopt: %v", err)
	}
	var seen []uint64
	if err := r.Replay(ctx, next, 12, func(e Event) error { seen = append(seen, e.Seq); return nil }); err != nil || len(seen) != 1 || seen[0] != 13 {
		t.Fatalf("events: %v %v", seen, err)
	}
	if err := r.AnswerApproval(ctx, next, "2", "once"); err != nil {
		t.Fatal(err)
	}
	if err := r.ReplySurface(ctx, next, "10", json.RawMessage(`{"text":"Send","action":{"name":"send"}}`)); err != nil {
		t.Fatal(err)
	}
	if s, err := r.Stop(ctx, next, 15*time.Second); err != nil || s.State != Stopping {
		t.Fatalf("stop: %v", err)
	}
	if err := r.Confirm(ctx, next, 12); err != nil {
		t.Fatal(err)
	}
	if err := r.StopEarlier(ctx, next.Owner.SessionID, 8, 15*time.Second); err != nil {
		t.Fatal(err)
	}
}

func TestRunnerControlUncertainResponses(t *testing.T) {
	e, _ := executions()
	cases := examples(t)
	for _, test := range []struct {
		name string
		code int
		body string
	}{
		{"router", 404, "not found"},
		{"wrong status", 409, `{"reason":"execution_missing"}`},
		{"wrong owner", 200, string(cases.Statuses[1])},
		{"still prepared", 200, string(cases.Statuses[0])},
		{"no status", 204, ""},
		{"too large", 200, string(cases.Statuses[0]) + strings.Repeat(" ", eventLimit)},
		{"redirect", 307, ""},
		{"busy on activation", 409, string(cases.Rejections[9].Body)},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Location", "/elsewhere")
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(test.code)
				io.WriteString(w, test.body)
			}))
			defer server.Close()
			_, err := RunnerAt(server.URL).Activate(ctx, e)
			if !errors.Is(err, errInvalidControl) || errors.Is(err, ErrControlUnavailable) || calls.Load() != 1 {
				t.Fatalf("activation: %v, requests: %d", err, calls.Load())
			}
		})
	}
}

func TestRunnerControlLostActivationReply(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		calls.Add(1)
		panic(http.ErrAbortHandler)
	}))
	defer server.Close()
	e, _ := executions()
	_, err := RunnerAt(server.URL).Activate(ctx, e)
	var refusal *ControlError
	if !errors.Is(err, ErrControlUnavailable) || errors.As(err, &refusal) || calls.Load() != 1 {
		t.Fatalf("activation: %v, requests: %d", err, calls.Load())
	}
}

func expectRefusal(t *testing.T, err error, reason Rejection) {
	t.Helper()
	var refusal *ControlError
	if !errors.As(err, &refusal) || refusal.Reason != reason || errors.Is(err, ErrControlUnavailable) {
		t.Fatalf("got %v, want %s", err, reason)
	}
}

func TestRunnerControlRefusals(t *testing.T) {
	e, _ := executions()
	cases := examples(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var cmd command
		json.NewDecoder(r.Body).Decode(&cmd)
		w.Header().Set("Content-Type", "application/json")
		if cmd.Prepare != nil {
			w.WriteHeader(409)
			w.Write(cases.Rejections[9].Body)
			return
		}
		if cmd.Events != nil {
			w.WriteHeader(404)
			io.WriteString(w, `{"reason":"execution_missing"}`)
			return
		}
		w.WriteHeader(200)
	}))
	defer server.Close()
	r := RunnerAt(server.URL)
	_, err := r.Prepare(ctx, e.Owner, Turn{Prompt: said("hello")})
	expectRefusal(t, err, Busy)
	foreign := e.Owner
	foreign.SessionID = uuid.New()
	if _, err := r.Prepare(ctx, foreign, Turn{Prompt: said("hello")}); !errors.Is(err, errInvalidControl) {
		t.Fatalf("accepted foreign busy: %v", err)
	}
	expectRefusal(t, r.Replay(ctx, e, 0, nil), ExecutionMissing)
	expectRefusal(t, r.Replay(ctx, e, -1, nil), InvalidRequest)
	expectRefusal(t, r.AnswerApproval(ctx, e, "01", "once"), InvalidRequest)
	if err := r.AnswerApproval(ctx, e, "1", "once"); !errors.Is(err, errInvalidControl) {
		t.Fatal("accepted a 200 answer")
	}
	e.ExecutionID = uuid.Nil
	_, err = r.Inspect(ctx, e)
	expectRefusal(t, err, InvalidRequest)
}

func TestRunnerControlBrokenStreams(t *testing.T) {
	e, _ := executions()
	silent := saying(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	silent.quiet = 50 * time.Millisecond
	if err := silent.Replay(ctx, e, 0, nil); !errors.Is(err, errSilent) {
		t.Errorf("silence: %v", err)
	}
	large := saying(t, func(w http.ResponseWriter, _ *http.Request) {
		for range 9 {
			fmt.Fprintln(w, "data: "+strings.Repeat("a", 1<<20))
		}
	})
	if err := large.Replay(ctx, e, 0, nil); !errors.Is(err, ErrEventTooLarge) {
		t.Errorf("multiline event: %v", err)
	}
	gap := saying(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "id: 4\nevent: started\ndata: {}\n\n") })
	if err := gap.Replay(ctx, e, 2, nil); err == nil {
		t.Error("accepted a gap")
	}
}
