package api

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/google/uuid"

	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/events/memory"
	"aviary/supervisor/internal/metrics"
	"aviary/supervisor/internal/store"
)

func TestSubmissionBusy(t *testing.T) {
	ctx, st, _, _ := newRecordedTurn(t)
	ctx = fromPerson(ctx, store.Person{Issuer: "test", Subject: "alice"})
	h := answerHandler(st, memory.New())
	q := newTaskResponses(t.Context())
	free, err := q.pages.Acquire(ctx, store.Person{}, 2*historyBytes, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer free()
	params := `{"message":{"role":"ROLE_USER","messageId":"first","parts":[{"text":"` + strings.Repeat("x", 4<<20) + `"}]},"configuration":{"returnImmediately":true}}`
	rest := q.wrap(a2asrv.NewRESTHandler(h))
	rpc := q.wrap(a2asrv.NewJSONRPCHandler(h))
	w := httptest.NewRecorder()
	rest.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "POST", "/message:stream", strings.NewReader(params)))
	t.Logf("rest %d %.500s", w.Code, w.Body.String())
	first, err := st.NextTurns(ctx, 10, 0)
	if err != nil || len(first) != 1 || !strings.Contains(w.Body.String(), "task_response_busy") || !strings.Contains(w.Body.String(), first[0].TurnID.String()) {
		t.Fatal(err, first)
	}
	w = httptest.NewRecorder()
	rpc.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "POST", "/", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"SendStreamingMessage","params":`+params+`}`)))
	t.Logf("rpc %d %.500s", w.Code, w.Body.String())
	turns, err := st.NextTurns(ctx, 10, 0)
	if err != nil || len(turns) != 1 || !strings.Contains(w.Body.String(), "task_response_busy") || !strings.Contains(w.Body.String(), first[0].TurnID.String()) {
		t.Fatal(err, turns)
	}
}

func TestTitleOf(t *testing.T) {
	file := &a2a.Part{Content: a2a.URL("https://example.com/plan.pdf"), Filename: "plan.pdf"}
	long := strings.Repeat("가", maxTitle)
	for _, test := range []struct {
		parts []*a2a.Part
		want  string
	}{
		{[]*a2a.Part{a2a.NewTextPart(" \n\t\r\n  배포가 실패했어. \r\nWhy?")}, "배포가 실패했어."},
		{[]*a2a.Part{file, a2a.NewTextPart(" \n"), a2a.NewTextPart("Read this\nand that")}, "Read this"},
		// The app derives the same titles.
		{[]*a2a.Part{a2a.NewTextPart("\x1b\n\x1b[31mError:\tno disk\x1b[0m")}, "[31mError: no disk[0m"},
		{[]*a2a.Part{a2a.NewTextPart("Total\u00a0cost\t42")}, "Total cost 42"},
		{[]*a2a.Part{a2a.NewTextPart(long)}, long},
		{[]*a2a.Part{a2a.NewTextPart(long + "나")}, long},
		{[]*a2a.Part{a2a.NewDataPart(map[string]any{"text": "no"}), a2a.NewTextPart(" "), file}, "plan.pdf"},
		{[]*a2a.Part{a2a.NewDataPart(map[string]any{"order": 7}), a2a.NewTextPart(" ")}, `{"data":{"order":7}}`},
		{[]*a2a.Part{{Content: a2a.URL("https://example.com/plan.pdf")}}, `{"url":"https://example.com/plan.pdf"}`},
		{[]*a2a.Part{a2a.NewTextPart(" \n")}, `{"text":" \n"}`},
	} {
		if got := titleOf(a2a.NewMessage(a2a.MessageRoleUser, test.parts...)); got != test.want {
			t.Errorf("the title = %q, want %q", got, test.want)
		}
	}
}

func TestSubmissionFiles(t *testing.T) {
	ctx, st, _, _ := newRecordedTurn(t)
	h := answerHandler(st, memory.New())
	agent := agentOf(ctx)
	file := store.File{ID: uuid.New(), AgentID: agent.ID, SpaceID: agent.Space, Name: "test", MediaType: "text/plain"}
	if err := st.CreateFile(ctx, file); err != nil {
		t.Fatal(err)
	}
	submit := func(id string) (store.Turn, error) {
		msg := a2a.NewMessage(a2a.MessageRoleUser, &a2a.Part{Content: a2a.URL("https://example.com" + store.FilePath + file.ID.String())})
		msg.ID = id
		turn, _, err := h.accept(ctx, &a2a.SendMessageRequest{Message: msg}, false)
		return turn, err
	}
	first, err := submit("upload")
	if err != nil {
		t.Fatal(err)
	}
	if other, err := submit("another"); !errors.Is(err, errNoFile) {
		t.Fatal(other, err)
	}
	again, err := submit("upload")
	if err != nil || again.ID != first.ID {
		t.Fatal(again, err)
	}
	kept, err := st.File(ctx, file.ID)
	if err != nil || kept.TurnID == nil || *kept.TurnID != first.ID {
		t.Fatal(kept, err)
	}
}

func TestSubmissionLifetime(t *testing.T) {
	ctx, st, _, _ := newRecordedTurn(t)
	h := answerHandler(st, memory.New())
	submit := func(session string) store.Turn {
		t.Helper()
		msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("hello"))
		msg.ContextID, msg.ID = session, "first"
		turn, _, err := h.accept(ctx, &a2a.SendMessageRequest{Message: msg}, false)
		if err != nil {
			t.Fatal(err)
		}
		return turn
	}
	first := submit("")
	second := submit(first.SessionID.String())
	for _, turn := range []store.Turn{first, second} {
		if _, ok, err := st.CancelTurn(ctx, turn.ID, store.Person{}, ""); !ok || err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.EndSession(ctx, first.SessionID, ""); err != nil {
		t.Fatal(err)
	}
	if again := submit(first.SessionID.String()); again.ID != second.ID || again.State != store.TurnCancelled {
		t.Fatal(again)
	}
	if again := submit(""); again.ID != first.ID {
		t.Fatal(again)
	}
	if err := st.DeleteSession(ctx, first.SessionID); err != nil {
		t.Fatal(err)
	}
	if again := submit(""); again.ID == first.ID || again.SessionID == first.SessionID {
		t.Fatal(again)
	}
}

func TestSubmissionRefused(t *testing.T) {
	ctx, st, _, _ := newRecordedTurn(t)
	h := answerHandler(st, memory.New())
	h.driver = driver.New(driver.Config{MaxQueuedTurns: 1}, nil, st, h.events, metrics.New(nil))
	send := func(id string) (store.Turn, error) {
		msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("next"))
		msg.ID = id
		turn, _, err := h.accept(ctx, &a2a.SendMessageRequest{Message: msg}, false)
		return turn, err
	}
	first, err := send("one")
	if err != nil {
		t.Fatal(err)
	}
	if retry, err := send("one"); err != nil || retry.ID != first.ID {
		t.Fatal(retry, err)
	}
	if _, err := send("two"); !errors.Is(err, a2a.ErrServerError) || !strings.Contains(err.Error(), "queued") {
		t.Fatal(err)
	}
	if _, ok, err := st.CancelTurn(ctx, first.ID, store.Person{}, ""); !ok || err != nil {
		t.Fatal(err)
	}
	second, err := send("two")
	if err != nil || second.ID == first.ID {
		t.Fatal(second, err)
	}
	if retry, err := send("two"); err != nil || retry.ID != second.ID {
		t.Fatal(retry, err)
	}
}

func TestSubmissionAtStorageLimit(t *testing.T) {
	ctx, st, _, _ := newRecordedTurn(t)
	ctx = fromPerson(ctx, store.Person{Issuer: "example", Subject: "alice"})
	h := answerHandler(st, memory.New())
	h.driver = driver.New(driver.Config{Storage: store.StorageLimits{ActionsPerMinute: 1}}, nil, st, h.events, metrics.New(nil))
	req := &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("once"))}
	turn, _, err := h.accept(ctx, req, false)
	if err != nil {
		t.Fatal(err)
	}
	if again, _, err := h.accept(ctx, req, false); err != nil || again.ID != turn.ID {
		t.Fatal(err, again)
	}
	req.Message.ID = "different"
	if _, _, err := h.accept(ctx, req, false); !errors.Is(err, a2a.ErrServerError) {
		t.Fatal(err)
	}
}
